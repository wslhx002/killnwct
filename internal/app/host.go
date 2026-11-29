package app

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/wslhx002/killnwct/internal/mc"
	"github.com/wslhx002/killnwct/internal/p2p"
	"github.com/wslhx002/killnwct/internal/ticket"
)

// HostConfig 是创建房间（房主端）的配置。
type HostConfig struct {
	// MCDir 是 .minecraft 目录或包含 logs/latest.log 的目录。
	MCDir string
	// MCPort 是 Minecraft 监听端口；0 表示自动检测。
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
	MCPort        int      `json:"mcPort"`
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
	tk            *ticket.Ticket

	mcPort int32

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
	return &HostSession{cfg: cfg, log: log, state: "初始化"}
}

// Start 收集候选地址并生成 Offer 邀请码。
func (h *HostSession) Start(parent context.Context) error {
	h.mu.Lock()
	h.ctx, h.cancel = context.WithCancel(parent)
	ctx := h.ctx
	mcPort := h.cfg.MCPort
	mcDir := h.cfg.MCDir
	autoLAN := h.cfg.AutoLAN
	h.mu.Unlock()

	if autoLAN && mcDir != "" {
		logPath := logPathOf(mcDir)
		if p := mc.FindLANPortInLog(logPath); p > 0 {
			mcPort = p
			h.log.Printf("从日志中检测到 Minecraft 端口: %d", p)
		} else {
			h.log.Printf("暂未检测到「对局域网开放」的端口，将在你开放局域网后自动识别")
		}
		go mc.WatchLANPort(ctx, logPath, func(p int) {
			h.setMCPort(p)
			h.log.Printf("检测到 Minecraft 局域网端口: %d", p)
		})
	}
	h.setMCPort(mcPort)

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
		UseSTUN:         h.cfg.UseSTUN,
		STUNServers:     h.cfg.STUNServers,
		Extra:           h.cfg.Advertise,
		IncludeLoopback: false,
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
	if mcPort > 0 {
		if w, ok := findLANWorld(ctx, mcPort); ok {
			motd = w
		}
	}
	if motd == "" {
		motd = "Minecraft World"
	}

	tk, err := ticket.New(ticket.KindOffer, h.cfg.TTL)
	if err != nil {
		h.fail(err)
		return err
	}
	tk.MCPort = uint16(mcPort)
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

		for {
			st, err := conn.AcceptStream(h.ctx)
			if err != nil {
				break
			}
			go h.serveStream(st)
		}

		h.mu.Lock()
		h.connected = false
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
	port := int(atomic.LoadInt32(&h.mcPort))
	if port == 0 {
		h.log.Printf("收到连接，但尚未检测到 Minecraft 端口，请先「对局域网开放」或填写端口")
		_ = st.Close()
		return
	}
	target := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	conn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		h.log.Printf("连接本地 Minecraft %s 失败：%v", target, err)
		_ = st.Close()
		return
	}
	h.log.Printf("接入一个玩家连接 → 127.0.0.1:%d", port)
	p2p.Splice(st, conn)
}

// Stop 停止房主会话。
func (h *HostSession) Stop() {
	h.mu.Lock()
	cancel := h.cancel
	conn := h.conn
	host := h.host
	sock := h.sock
	h.connected = false
	h.state = "已停止"
	h.mu.Unlock()

	if cancel != nil {
		cancel()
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
	return HostStatus{
		Mode:          "host",
		State:         h.state,
		Error:         h.errMsg,
		Offer:         h.offer,
		AnswerApplied: h.answerApplied,
		Connected:     h.connected,
		Peer:          h.peer,
		MCPort:        int(atomic.LoadInt32(&h.mcPort)),
		MOTD:          h.motd,
		Public:        h.public,
		UDPPort:       h.udpPort,
		Candidates:    append([]string(nil), h.candidates...),
		STUNError:     h.stunErr,
	}
}

func (h *HostSession) setMCPort(p int) {
	atomic.StoreInt32(&h.mcPort, int32(p))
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
		s = "Minecraft World"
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
