package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/wslhx002/killnwct/internal/mc"
	"github.com/wslhx002/killnwct/internal/p2p"
	"github.com/wslhx002/killnwct/internal/ticket"
)

// JoinConfig 是加入房间（玩家端）的配置。
type JoinConfig struct {
	// Offer 是房主发来的邀请码。
	Offer string
	// LocalPort 是本地监听端口；0 表示从 25565 开始自动寻找。
	LocalPort int
	// Bind 是本地监听地址；局域网共享时使用 0.0.0.0。
	Bind string
	// LANBridge 为 true 时在同局域网广播该房间。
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

// JoinStatus 是加入端的可序列化状态。
type JoinStatus struct {
	Mode           string   `json:"mode"`
	State          string   `json:"state"`
	Error          string   `json:"error,omitempty"`
	Answer         string   `json:"answer,omitempty"`
	Connected      bool     `json:"connected"`
	Peer           string   `json:"peer,omitempty"`
	LocalAddr      string   `json:"localAddr,omitempty"`
	MCPort         int      `json:"mcPort"`
	MOTD           string   `json:"motd,omitempty"`
	Public         string   `json:"public,omitempty"`
	UDPPort        int      `json:"udpPort"`
	Candidates     []string `json:"candidates,omitempty"`
	STUNError      string   `json:"stunError,omitempty"`
	LanBridge      bool     `json:"lanBridge"`
	LanBridgeError string   `json:"lanBridgeError,omitempty"`
}

// JoinSession 表示一次「加入房间」会话。
type JoinSession struct {
	cfg JoinConfig
	log *RingLog

	mu         sync.Mutex
	state      string
	errMsg     string
	answer     string
	connected  bool
	peer       string
	motd       string
	public     string
	stunErr    string
	lanErr     string
	localAddr  string
	localPort  int
	udpPort    int
	candidates []string
	lanOn      bool
	offer      *ticket.Ticket

	ctx    context.Context
	cancel context.CancelFunc
	sock   *p2p.Socket
	client *p2p.Client
	conn   *quic.Conn
	ln     net.Listener
	bridge io.Closer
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
	j.motd = offer.MOTD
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
		UseSTUN:         j.cfg.UseSTUN,
		STUNServers:     j.cfg.STUNServers,
		Extra:           j.cfg.Advertise,
		IncludeLoopback: false,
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
	ln, port, err := listenLocal(bind, j.cfg.LocalPort)
	if err != nil {
		j.fail(err)
		return err
	}
	j.mu.Lock()
	j.ln = ln
	j.localPort = port
	j.localAddr = net.JoinHostPort(bind, strconv.Itoa(port))
	if bind == "0.0.0.0" || bind == "::" {
		j.localAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	}
	j.mu.Unlock()
	j.log.Printf("本地入口已就绪：%s", j.LocalAddr())

	answer := &ticket.Ticket{
		Kind:       ticket.KindAnswer,
		Session:    offer.Session,
		Secret:     offer.Secret,
		Expiry:     time.Now().Add(10 * time.Minute),
		MCPort:     uint16(port),
		MOTD:       offer.MOTD,
		Candidates: gathered.Candidates,
	}
	j.mu.Lock()
	j.answer = answer.Encode()
	j.public = gathered.Public
	j.stunErr = gathered.STUNError
	j.state = "等待房主粘贴应答码并开始打洞"
	for _, c := range gathered.Candidates {
		j.candidates = append(j.candidates, c.String())
	}
	j.mu.Unlock()

	if j.cfg.LANBridge {
		bridge, err := mc.StartLANBridge(ctx, port, offer.MOTD)
		if err != nil {
			j.mu.Lock()
			j.lanErr = err.Error()
			j.lanOn = false
			j.mu.Unlock()
			j.log.Printf("局域网广播桥启动失败：%v（本地 127.0.0.1 仍可用）", err)
		} else {
			j.mu.Lock()
			j.bridge = bridge
			j.lanOn = true
			j.mu.Unlock()
			j.log.Printf("已开启局域网广播桥：同一 WiFi 的玩家可在「多人游戏」中直接看到房间")
		}
	}

	j.client = p2p.NewClient(sock, offer.Secret, offer.Session)
	go j.dialLoop()
	go j.acceptLoop(ln)
	return nil
}

func listenLocal(bind string, want int) (net.Listener, int, error) {
	startPort := want
	auto := want <= 0
	if auto {
		startPort = 25565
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
		if !auto {
			break
		}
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

		j.mu.Lock()
		j.conn = conn
		j.connected = true
		j.peer = conn.RemoteAddr().String()
		j.state = "已连接"
		j.mu.Unlock()
		j.log.Printf("P2P 连接已建立：%s", conn.RemoteAddr())
		j.log.Printf("现在打开 Minecraft，添加服务器 %s 即可进入", j.LocalAddr())

		<-conn.Context().Done()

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

func (j *JoinSession) acceptLoop(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go j.handleLocal(c)
	}
}

func (j *JoinSession) handleLocal(c net.Conn) {
	conn := j.waitConn(20 * time.Second)
	if conn == nil {
		j.log.Printf("有玩家连接到达，但 P2P 通道尚未建立，已断开")
		_ = c.Close()
		return
	}
	st, err := conn.OpenStreamSync(j.ctx)
	if err != nil {
		j.log.Printf("创建隧道流失败：%v", err)
		_ = c.Close()
		return
	}
	j.log.Printf("正在把玩家转发到房主…")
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

// LocalAddr 返回本地 Minecraft 应填写的地址。
func (j *JoinSession) LocalAddr() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.localAddr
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
	ln := j.ln
	bridge := j.bridge
	j.connected = false
	j.state = "已停止"
	j.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	if bridge != nil {
		_ = bridge.Close()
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
	return JoinStatus{
		Mode:           "join",
		State:          j.state,
		Error:          j.errMsg,
		Answer:         j.answer,
		Connected:      j.connected,
		Peer:           j.peer,
		LocalAddr:      j.localAddr,
		MCPort:         j.localPort,
		MOTD:           j.motd,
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
