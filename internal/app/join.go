package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/wslhx002/killnwct/internal/p2p"
	"github.com/wslhx002/killnwct/internal/rules"
	"github.com/wslhx002/killnwct/internal/ticket"
)

// JoinConfig 是加入房间（玩家端）的配置。
type JoinConfig struct {
	// Offer 是房主发来的邀请码。
	Offer string
	// Bind 是本地 TCP 监听地址；局域网共享时使用 0.0.0.0。
	Bind string
	// LANBridge 为 true 时启用局域网发现广播桥。
	LANBridge bool
	// UDPPort 是打洞使用的本地 UDP 端口，0 表示随机。
	UDPPort int
	// Advertise 是手动追加的公网候选地址。
	Advertise []ticket.Candidate
	// UseSTUN 控制是否通过公共 STUN 探测公网地址。
	UseSTUN bool
	// STUNServers 为空时使用默认服务器。
	STUNServers []string
	// ConnectTimeout 是每轮连接尝试的时长。
	ConnectTimeout time.Duration
}

// ForwardStatus 描述一条本地映射。
type ForwardStatus struct {
	Proto     string `json:"proto"`
	HostPort  int    `json:"hostPort"`
	LocalAddr string `json:"localAddr"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
}

// JoinStatus 是加入端的可序列化状态。
type JoinStatus struct {
	Mode           string          `json:"mode"`
	State          string          `json:"state"`
	Error          string          `json:"error,omitempty"`
	Answer         string          `json:"answer,omitempty"`
	Connected      bool            `json:"connected"`
	Peer           string          `json:"peer,omitempty"`
	App            string          `json:"app"`
	MOTD           string          `json:"motd,omitempty"`
	PrimaryAddr    string          `json:"primaryAddr,omitempty"`
	Rules          []string        `json:"rules"`
	Discovery      []uint16        `json:"discovery,omitempty"`
	Forwards       []ForwardStatus `json:"forwards"`
	Public         string          `json:"public,omitempty"`
	UDPPort        int             `json:"udpPort"`
	Candidates     []string        `json:"candidates,omitempty"`
	STUNError      string          `json:"stunError,omitempty"`
	LanBridge      bool            `json:"lanBridge"`
	LanBridgeError string          `json:"lanBridgeError,omitempty"`
}

// JoinSession 表示一次「加入房间」会话。
type JoinSession struct {
	cfg JoinConfig
	log *RingLog

	mu          sync.Mutex
	state       string
	errMsg      string
	answer      string
	connected   bool
	peer        string
	app         string
	motd        string
	public      string
	stunErr     string
	lanErr      string
	primaryAddr string
	udpPort     int
	candidates  []string
	rules       []rules.Rule
	discovery   []uint16
	forwards    []ForwardStatus
	lanOn       bool
	offer       *ticket.Ticket

	ctx    context.Context
	cancel context.CancelFunc
	sock   *p2p.Socket
	client *p2p.Client
	conn   *quic.Conn
	lns    []net.Listener
	udp    *udpJoin
}

// NewJoinSession 创建加入会话。
func NewJoinSession(cfg JoinConfig, log *RingLog) *JoinSession {
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = 90 * time.Second
	}
	return &JoinSession{cfg: cfg, log: log, state: "初始化"}
}

// Start 解析邀请码、准备本地端口并开始打洞。
func (j *JoinSession) Start(parent context.Context) error {
	offer, err := ticket.Decode(j.cfg.Offer)
	if err != nil {
		return err
	}
	if offer.Kind != ticket.KindOffer {
		return errors.New("这是 Answer 应答码，请粘贴房主发来的 Offer 邀请码")
	}

	j.mu.Lock()
	j.ctx, j.cancel = context.WithCancel(parent)
	ctx := j.ctx
	j.offer = offer
	j.app = offer.App
	j.motd = offer.MOTD
	j.rules = offer.Rules
	j.discovery = offer.Discovery
	j.mu.Unlock()

	sock, err := p2p.OpenSocket(j.cfg.UDPPort)
	if err != nil {
		j.fail(err)
		return err
	}
	j.mu.Lock()
	j.sock = sock
	j.udpPort = sock.Port()
	j.mu.Unlock()

	j.log.Printf("正在收集候选地址（本地 UDP 端口 %d）…", sock.Port())
	gathered := p2p.Gather(ctx, sock, p2p.GatherOptions{
		UseSTUN:     j.cfg.UseSTUN,
		STUNServers: j.cfg.STUNServers,
		Extra:       j.cfg.Advertise,
	})
	if gathered.STUNError != "" {
		j.log.Printf("STUN 探测失败：%s（仍会尝试局域网 / IPv6 直连）", gathered.STUNError)
	}
	if gathered.Public != "" {
		j.log.Printf("公网地址：%s", gathered.Public)
	}
	if len(gathered.Candidates) == 0 {
		err := errors.New("没有收集到任何可用地址，请检查网络")
		j.fail(err)
		return err
	}

	bind := j.cfg.Bind
	if bind == "" {
		if j.cfg.LANBridge {
			bind = "0.0.0.0"
		} else {
			bind = "127.0.0.1"
		}
	}
	displayHost := bind
	if bind == "0.0.0.0" || bind == "::" {
		displayHost = "127.0.0.1"
	}

	uj := newUDPJoin(ctx, j.log)
	j.udp = uj
	udpBound := map[uint16]bool{}
	var forwards []ForwardStatus

	for _, r := range offer.Rules {
		switch r.Proto {
		case rules.TCP:
			ln, port, err := listenLocal(bind, int(r.Port))
			if err != nil {
				forwards = append(forwards, ForwardStatus{
					Proto: "tcp", HostPort: int(r.Port), OK: false, Error: err.Error(),
				})
				j.log.Printf("TCP 端口 %d 映射失败：%v", r.Port, err)
				continue
			}
			addr := net.JoinHostPort(displayHost, strconv.Itoa(port))
			forwards = append(forwards, ForwardStatus{
				Proto: "tcp", HostPort: int(r.Port), LocalAddr: addr, OK: true,
			})
			j.mu.Lock()
			j.lns = append(j.lns, ln)
			j.mu.Unlock()
			go j.acceptTCP(ln, r.Port)
		case rules.UDP:
			port, err := uj.addSocket(r.Port, int(r.Port), false, false)
			if err != nil {
				forwards = append(forwards, ForwardStatus{
					Proto: "udp", HostPort: int(r.Port), OK: false, Error: err.Error(),
				})
				j.log.Printf("UDP 端口 %d 映射失败：%v", r.Port, err)
				continue
			}
			udpBound[r.Port] = true
			addr := net.JoinHostPort(displayHost, strconv.Itoa(port))
			forwards = append(forwards, ForwardStatus{
				Proto: "udp", HostPort: int(r.Port), LocalAddr: addr, OK: true,
			})
		}
	}

	lanOn := false
	if j.cfg.LANBridge && len(offer.Discovery) > 0 {
		for _, dp := range offer.Discovery {
			if udpBound[dp] {
				uj.markDiscovery(dp)
				lanOn = true
				forwards = append(forwards, ForwardStatus{
					Proto: "discovery", HostPort: int(dp),
					LocalAddr: net.JoinHostPort(displayHost, strconv.Itoa(int(dp))), OK: true,
				})
				continue
			}
			port, err := uj.addSocket(dp, int(dp), true, true)
			if err != nil {
				j.mu.Lock()
				j.lanErr = err.Error()
				j.mu.Unlock()
				j.log.Printf("局域网发现端口 %d 启用失败：%v", dp, err)
				forwards = append(forwards, ForwardStatus{
					Proto: "discovery", HostPort: int(dp), OK: false, Error: err.Error(),
				})
				continue
			}
			lanOn = true
			forwards = append(forwards, ForwardStatus{
				Proto: "discovery", HostPort: int(dp),
				LocalAddr: net.JoinHostPort(displayHost, strconv.Itoa(port)), OK: true,
			})
		}
		if lanOn {
			j.log.Printf("已开启局域网发现广播桥，同一 WiFi 的玩家可在游戏局域网列表中看到房间")
		}
	}
	go uj.receive()

	primary := ""
	for _, f := range forwards {
		if f.OK && f.Proto == "tcp" {
			primary = f.LocalAddr
			break
		}
	}
	if primary == "" {
		for _, f := range forwards {
			if f.OK && f.Proto == "udp" {
				primary = f.LocalAddr
				break
			}
		}
	}

	answer := &ticket.Ticket{
		Kind:       ticket.KindAnswer,
		Session:    offer.Session,
		Secret:     offer.Secret,
		Expiry:     time.Now().Add(10 * time.Minute),
		App:        offer.App,
		Rules:      offer.Rules,
		Discovery:  offer.Discovery,
		MOTD:       offer.MOTD,
		Candidates: gathered.Candidates,
	}
	j.mu.Lock()
	j.answer = answer.Encode()
	j.public = gathered.Public
	j.stunErr = gathered.STUNError
	j.state = "等待房主粘贴应答码并开始打洞"
	j.forwards = forwards
	j.primaryAddr = primary
	j.lanOn = lanOn
	for _, c := range gathered.Candidates {
		j.candidates = append(j.candidates, c.String())
	}
	j.mu.Unlock()

	for _, f := range forwards {
		if f.OK {
			j.log.Printf("本地映射 %s:%d → %s", f.Proto, f.HostPort, f.LocalAddr)
		}
	}

	j.client = p2p.NewClient(sock, offer.Secret, offer.Session)
	go j.dialLoop()
	return nil
}

func listenLocal(bind string, want int) (net.Listener, int, error) {
	startPort := want
	if startPort <= 0 {
		startPort = 20000
	}
	var lastErr error
	for p := startPort; p <= startPort+50; p++ {
		if p <= 0 || p > 65535 {
			break
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(bind, strconv.Itoa(p)))
		if err == nil {
			return ln, p, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用端口")
	}
	return nil, 0, fmt.Errorf("监听本地端口失败: %w", lastErr)
}

func (j *JoinSession) dialLoop() {
	offer := j.offer
	client := j.client
	for {
		if j.ctx.Err() != nil {
			return
		}
		conn, err := client.Connect(j.ctx, offer.Candidates, j.cfg.ConnectTimeout)
		if err != nil {
			if j.ctx.Err() != nil {
				return
			}
			j.mu.Lock()
			j.state = "尚未穿透成功，正在重试…"
			j.mu.Unlock()
			j.log.Printf("本轮打洞未成功：%v，稍后重试", err)
			select {
			case <-j.ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}

		j.udp.setConn(conn)
		j.mu.Lock()
		j.conn = conn
		j.connected = true
		j.peer = conn.RemoteAddr().String()
		j.state = "已连接"
		primary := j.primaryAddr
		j.mu.Unlock()
		j.log.Printf("P2P 连接已建立：%s", conn.RemoteAddr())
		if primary != "" {
			j.log.Printf("现在打开游戏，连接地址 %s 即可加入", primary)
		}

		<-conn.Context().Done()

		j.udp.setConn(nil)
		j.mu.Lock()
		j.connected = false
		j.conn = nil
		if j.ctx.Err() == nil {
			j.state = "连接断开，正在重连…"
		}
		j.mu.Unlock()
		if j.ctx.Err() != nil {
			return
		}
		j.log.Printf("与房主的连接断开，正在重连…")
		select {
		case <-j.ctx.Done():
			return
		case <-time.After(800 * time.Millisecond):
		}
	}
}

func (j *JoinSession) acceptTCP(ln net.Listener, hostPort uint16) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go j.handleTCP(c, hostPort)
	}
}

func (j *JoinSession) handleTCP(c net.Conn, hostPort uint16) {
	conn := j.waitConn(20 * time.Second)
	if conn == nil {
		j.log.Printf("有连接到达（tcp:%d），但 P2P 通道尚未建立，已断开", hostPort)
		_ = c.Close()
		return
	}
	st, err := conn.OpenStreamSync(j.ctx)
	if err != nil {
		j.log.Printf("创建隧道流失败：%v", err)
		_ = c.Close()
		return
	}
	if _, err := st.Write(tcpHeader(hostPort)); err != nil {
		_ = st.Close()
		_ = c.Close()
		return
	}
	j.log.Printf("正在把 TCP 玩家转发到房主（端口 %d）…", hostPort)
	p2p.Splice(c, st)
}

func (j *JoinSession) waitConn(timeout time.Duration) *quic.Conn {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		j.mu.Lock()
		conn := j.conn
		j.mu.Unlock()
		if conn != nil {
			return conn
		}
		select {
		case <-j.ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// LocalAddr 返回主入口地址。
func (j *JoinSession) LocalAddr() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.primaryAddr
}

// Answer 返回应答码。
func (j *JoinSession) Answer() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.answer
}

// Stop 停止加入会话。
func (j *JoinSession) Stop() {
	j.mu.Lock()
	cancel := j.cancel
	conn := j.conn
	client := j.client
	sock := j.sock
	lns := append([]net.Listener(nil), j.lns...)
	udp := j.udp
	j.connected = false
	j.state = "已停止"
	j.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, ln := range lns {
		_ = ln.Close()
	}
	if udp != nil {
		udp.close()
	}
	if conn != nil {
		_ = conn.CloseWithError(0, "session stopped")
	}
	if client != nil {
		_ = client.Close()
	}
	if sock != nil {
		_ = sock.Close()
	}
}

// Status 返回当前状态快照。
func (j *JoinSession) Status() JoinStatus {
	j.mu.Lock()
	defer j.mu.Unlock()
	ruleStrs := make([]string, 0, len(j.rules))
	for _, r := range j.rules {
		ruleStrs = append(ruleStrs, r.String())
	}
	forwards := append([]ForwardStatus(nil), j.forwards...)
	return JoinStatus{
		Mode:           "join",
		State:          j.state,
		Error:          j.errMsg,
		Answer:         j.answer,
		Connected:      j.connected,
		Peer:           j.peer,
		App:            j.app,
		MOTD:           j.motd,
		PrimaryAddr:    j.primaryAddr,
		Rules:          ruleStrs,
		Discovery:      append([]uint16(nil), j.discovery...),
		Forwards:       forwards,
		Public:         j.public,
		UDPPort:        j.udpPort,
		Candidates:     append([]string(nil), j.candidates...),
		STUNError:      j.stunErr,
		LanBridge:      j.lanOn,
		LanBridgeError: j.lanErr,
	}
}

func (j *JoinSession) fail(err error) {
	j.mu.Lock()
	j.state = "出错"
	j.errMsg = err.Error()
	j.mu.Unlock()
	j.log.Printf("错误：%v", err)
}
