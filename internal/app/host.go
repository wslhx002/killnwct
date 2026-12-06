package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/wslhx002/killnwct/internal/mc"
	"github.com/wslhx002/killnwct/internal/p2p"
	"github.com/wslhx002/killnwct/internal/rules"
	"github.com/wslhx002/killnwct/internal/ticket"
)

// HostConfig 是创建房间（房主端）的配置。
type HostConfig struct {
	// App 是展示用的应用/游戏名称。
	App string
	// Rules 是房主希望开放的 TCP / UDP 端口。
	Rules []rules.Rule
	// Discovery 是需要做局域网发现广播桥的 UDP 端口。
	Discovery []uint16
	// MulticastTargets 是发现端口额外的组播目标（来自预设）。
	MulticastTargets map[uint16][]string
	// MCDir 是 .minecraft 目录或包含 logs/latest.log 的目录（Minecraft 自动检测用）。
	MCDir string
	// MCPort 是 Minecraft 端口覆盖值；0 表示使用规则端口。
	MCPort int
	// AutoLAN 为 true 时监听日志自动获取「对局域网开放」的端口。
	AutoLAN bool
	// UDPPort 是打洞使用的本地 UDP 端口，0 表示随机。
	UDPPort int
	// Advertise 是手动追加的公网候选地址。
	Advertise []ticket.Candidate
	// UseSTUN 控制是否通过公共 STUN 探测公网地址。
	UseSTUN bool
	// STUNServers 为空时使用默认服务器。
	STUNServers []string
	// TTL 是邀请码有效期。
	TTL time.Duration
}

// HostStatus 是房主端的可序列化状态。
type HostStatus struct {
	Mode          string   `json:"mode"`
	State         string   `json:"state"`
	Error         string   `json:"error,omitempty"`
	Offer         string   `json:"offer,omitempty"`
	AnswerApplied bool     `json:"answerApplied"`
	Connected     bool     `json:"connected"`
	Peer          string   `json:"peer,omitempty"`
	App           string   `json:"app"`
	Rules         []string `json:"rules"`
	Discovery     []uint16 `json:"discovery,omitempty"`
	PrimaryPort   int      `json:"primaryPort"`
	MOTD          string   `json:"motd,omitempty"`
	Public        string   `json:"public,omitempty"`
	UDPPort       int      `json:"udpPort"`
	Candidates    []string `json:"candidates,omitempty"`
	STUNError     string   `json:"stunError,omitempty"`
}

// HostSession 表示一次「创建房间」会话。
type HostSession struct {
	cfg HostConfig
	log *RingLog

	mu            sync.Mutex
	state         string
	errMsg        string
	offer         string
	answerApplied bool
	connected     bool
	peer          string
	motd          string
	public        string
	udpPort       int
	stunErr       string
	candidates    []string
	app           string
	rules         []rules.Rule
	discovery     []uint16
	tk            *ticket.Ticket
	portMap       map[uint16]uint16
	relay         *udpRelay

	ctx    context.Context
	cancel context.CancelFunc
	sock   *p2p.Socket
	host   *p2p.Host
	conn   *quic.Conn
}

// NewHostSession 创建房主会话。
func NewHostSession(cfg HostConfig, log *RingLog) *HostSession {
	if cfg.TTL <= 0 {
		cfg.TTL = ticket.DefaultTTL
	}
	return &HostSession{cfg: cfg, log: log, state: "初始化", portMap: map[uint16]uint16{}}
}

// Start 收集候选地址并生成 Offer 邀请码。
func (h *HostSession) Start(parent context.Context) error {
	rs := rules.Dedup(h.cfg.Rules)
	if len(rs) == 0 {
		return errors.New("没有配置任何转发端口")
	}
	if len(rs) > rules.MaxRules {
		return fmt.Errorf("转发端口过多（最多 %d 条）", rules.MaxRules)
	}
	appName := strings.TrimSpace(h.cfg.App)
	if appName == "" {
		appName = "LanLink"
	}

	h.mu.Lock()
	h.ctx, h.cancel = context.WithCancel(parent)
	ctx := h.ctx
	h.rules = rs
	h.app = appName
	h.discovery = append([]uint16(nil), h.cfg.Discovery...)
	h.mu.Unlock()

	basePort := rules.PrimaryPort(rs)
	if h.cfg.AutoLAN && h.cfg.MCDir != "" {
		logPath := logPathOf(h.cfg.MCDir)
		if p := mc.FindLANPortInLog(logPath); p > 0 {
			h.setOverride(basePort, uint16(p))
			h.log.Printf("从日志中检测到 Minecraft 端口：%d", p)
		} else {
			h.log.Printf("暂未检测到「对局域网开放」的端口，将在你开放局域网后自动识别")
		}
		go mc.WatchLANPort(ctx, logPath, func(p int) {
			h.setOverride(basePort, uint16(p))
			h.log.Printf("检测到 Minecraft 局域网端口：%d", p)
			h.refreshMOTD(p)
		})
	}

	sock, err := p2p.OpenSocket(h.cfg.UDPPort)
	if err != nil {
		h.fail(err)
		return err
	}
	h.mu.Lock()
	h.sock = sock
	h.udpPort = sock.Port()
	h.mu.Unlock()

	h.log.Printf("正在收集候选地址（本地 UDP 端口 %d）…", sock.Port())
	gathered := p2p.Gather(ctx, sock, p2p.GatherOptions{
		UseSTUN:     h.cfg.UseSTUN,
		STUNServers: h.cfg.STUNServers,
		Extra:       h.cfg.Advertise,
	})
	if gathered.STUNError != "" {
		h.log.Printf("STUN 探测失败：%s（仍会尝试局域网 / IPv6 直连）", gathered.STUNError)
	}
	if gathered.Public != "" {
		h.log.Printf("公网地址：%s", gathered.Public)
	}
	if len(gathered.Candidates) == 0 {
		err := errors.New("没有收集到任何可用地址，请检查网络")
		h.fail(err)
		return err
	}
	for _, c := range gathered.Candidates {
		h.log.Printf("候选地址：%s", c.String())
	}

	motd := ""
	actualPrimary := int(h.resolvePort(basePort))
	if actualPrimary > 0 {
		if w, ok := findLANWorld(ctx, actualPrimary); ok {
			motd = w
		}
	}
	if motd == "" {
		motd = appName
	}

	tk, err := ticket.New(ticket.KindOffer, h.cfg.TTL)
	if err != nil {
		h.fail(err)
		return err
	}
	tk.App = appName
	tk.Rules = rs
	tk.Discovery = h.cfg.Discovery
	tk.MOTD = sanitizeMOTD(motd)
	tk.Candidates = gathered.Candidates

	h.mu.Lock()
	h.tk = tk
	h.offer = tk.Encode()
	h.motd = tk.MOTD
	h.public = gathered.Public
	h.stunErr = gathered.STUNError
	h.state = "等待对方粘贴应答码"
	for _, c := range gathered.Candidates {
		h.candidates = append(h.candidates, c.String())
	}
	h.mu.Unlock()

	h.log.Printf("已创建房间：%s，端口 %s", appName, rules.Summary(rs))
	return nil
}

// Offer 返回房主的邀请码。
func (h *HostSession) Offer() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.offer
}

// ApplyAnswer 应用加入者回传的应答码并开始打洞。
func (h *HostSession) ApplyAnswer(code string) error {
	a, err := ticket.Decode(code)
	if err != nil {
		return err
	}
	if a.Kind != ticket.KindAnswer {
		return errors.New("这是 Offer 邀请码，请粘贴对方回传的 Answer 应答码")
	}

	h.mu.Lock()
	tk := h.tk
	sock := h.sock
	if tk == nil || sock == nil {
		h.mu.Unlock()
		return errors.New("会话尚未就绪")
	}
	if a.Session != tk.Session || a.Secret != tk.Secret {
		h.mu.Unlock()
		return errors.New("应答码与当前房间不匹配")
	}
	h.answerApplied = true
	h.state = "正在打洞…"
	h.mu.Unlock()

	host := p2p.NewHost(sock, tk.Secret, tk.Session)
	if err := host.Listen(); err != nil {
		h.fail(err)
		return err
	}
	h.mu.Lock()
	h.host = host
	h.mu.Unlock()

	h.log.Printf("已应用应答码，向对方 %d 个候选地址发起打洞…", len(a.Candidates))
	go h.acceptLoop(host, a.Candidates)
	return nil
}

func (h *HostSession) acceptLoop(host *p2p.Host, peers []ticket.Candidate) {
	for {
		conn, err := host.Accept(h.ctx, peers)
		if err != nil {
			if h.ctx.Err() != nil {
				return
			}
			h.fail(err)
			return
		}
		h.mu.Lock()
		h.conn = conn
		h.connected = true
		h.state = "已连接"
		h.peer = conn.RemoteAddr().String()
		h.mu.Unlock()
		h.log.Printf("P2P 连接已建立：%s", conn.RemoteAddr())

		relay := newUDPRelay(conn, h.ctx, h.log, h.discoveryTargets)
		h.mu.Lock()
		h.relay = relay
		h.mu.Unlock()
		go relay.run()

		for {
			st, err := conn.AcceptStream(h.ctx)
			if err != nil {
				break
			}
			go h.serveStream(st)
		}

		relay.close()
		h.mu.Lock()
		h.connected = false
		h.relay = nil
		if h.ctx.Err() == nil {
			h.state = "连接已断开，等待重连…"
		}
		h.mu.Unlock()
		if h.ctx.Err() != nil {
			return
		}
		h.log.Printf("P2P 连接断开，继续等待对方重连…")
	}
}

func (h *HostSession) serveStream(st *quic.Stream) {
	_ = st.SetReadDeadline(time.Now().Add(6 * time.Second))
	hdr := make([]byte, tcpHeaderLen)
	if _, err := io.ReadFull(st, hdr); err != nil {
		_ = st.Close()
		return
	}
	port, ok := parseTCPHeader(hdr)
	if !ok {
		_ = st.Close()
		return
	}
	_ = st.SetReadDeadline(time.Time{})

	target := h.resolvePort(port)
	targetAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(target)))
	conn, err := net.DialTimeout("tcp", targetAddr, 5*time.Second)
	if err != nil {
		h.log.Printf("连接本地 TCP %s 失败：%v", targetAddr, err)
		_ = st.Close()
		return
	}
	h.log.Printf("接入一个 TCP 连接 → 127.0.0.1:%d", target)
	p2p.Splice(st, conn)
}

// resolvePort 把邀请码里的端口映射为实际的本地端口。
func (h *HostSession) resolvePort(port uint16) uint16 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if v, ok := h.portMap[port]; ok {
		return v
	}
	return port
}

func (h *HostSession) setOverride(base, actual uint16) {
	if base == 0 || actual == 0 {
		return
	}
	h.mu.Lock()
	h.portMap[base] = actual
	h.mu.Unlock()
}

func (h *HostSession) refreshMOTD(port int) {
	if w, ok := findLANWorld(h.ctx, port); ok {
		h.mu.Lock()
		h.motd = sanitizeMOTD(w)
		h.mu.Unlock()
	}
}

func (h *HostSession) discoveryTargets(port uint16) []string {
	h.mu.Lock()
	custom, ok := h.cfg.MulticastTargets[port]
	h.mu.Unlock()
	if ok && len(custom) > 0 {
		out := []string{fmt.Sprintf("255.255.255.255:%d", port)}
		for _, m := range custom {
			if !strings.Contains(m, ":") {
				m = m + ":" + strconv.Itoa(int(port))
			}
			out = append(out, m)
		}
		return out
	}
	return rules.TargetsFor(port)
}

// Stop 停止房主会话。
func (h *HostSession) Stop() {
	h.mu.Lock()
	cancel := h.cancel
	conn := h.conn
	host := h.host
	sock := h.sock
	relay := h.relay
	h.connected = false
	h.state = "已停止"
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if relay != nil {
		relay.close()
	}
	if conn != nil {
		_ = conn.CloseWithError(0, "session stopped")
	}
	if host != nil {
		_ = host.Close()
	}
	if sock != nil {
		_ = sock.Close()
	}
}

// Status 返回当前状态快照。
func (h *HostSession) Status() HostStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	ruleStrs := make([]string, 0, len(h.rules))
	for _, r := range h.rules {
		ruleStrs = append(ruleStrs, r.String())
	}
	primary := int(rules.PrimaryPort(h.rules))
	if v, ok := h.portMap[uint16(primary)]; ok && primary > 0 {
		primary = int(v)
	}
	return HostStatus{
		Mode:          "host",
		State:         h.state,
		Error:         h.errMsg,
		Offer:         h.offer,
		AnswerApplied: h.answerApplied,
		Connected:     h.connected,
		Peer:          h.peer,
		App:           h.app,
		Rules:         ruleStrs,
		Discovery:     append([]uint16(nil), h.discovery...),
		PrimaryPort:   primary,
		MOTD:          h.motd,
		Public:        h.public,
		UDPPort:       h.udpPort,
		Candidates:    append([]string(nil), h.candidates...),
		STUNError:     h.stunErr,
	}
}

func (h *HostSession) fail(err error) {
	h.mu.Lock()
	h.state = "出错"
	h.errMsg = err.Error()
	h.mu.Unlock()
	h.log.Printf("错误：%v", err)
}

func logPathOf(dir string) string {
	if strings.HasSuffix(dir, "latest.log") {
		return dir
	}
	return filepath.Join(dir, "logs", "latest.log")
}

func sanitizeMOTD(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if s == "" {
		s = "LanLink"
	}
	return s
}

func findLANWorld(ctx context.Context, port int) (string, bool) {
	worlds := mc.QueryLAN(ctx, 700*time.Millisecond)
	for _, w := range worlds {
		if w.Port == port {
			return w.MOTD, true
		}
	}
	if len(worlds) > 0 {
		return worlds[0].MOTD, true
	}
	return "", false
}
