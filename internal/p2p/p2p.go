// Package p2p 实现基于 UDP + QUIC 的 P2P 打洞与 TCP 隧道。
//
// 工作方式：
//  1. 双方先在同一个 UDP 套接字上用 STUN 探测各自的公网地址；
//  2. 通过邀请码交换候选地址（公网 / 局域网 IPv4 / 全局 IPv6）；
//  3. 房主在套接字上监听，同时向对方候选地址发探测包以打洞；
//     加入者持续向房主候选地址发起 QUIC 握手；
//  4. 握手完成后在 QUIC 上做一次 HMAC 身份校验；
//  5. 之后每个本地 TCP 连接对应一条 QUIC 双向流。
package p2p

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"sync"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/wslhx002/killnwct/internal/stun"
	"github.com/wslhx002/killnwct/internal/ticket"
)

const alpn = "lanlink/1"

var errAuth = errors.New("对端身份校验失败（邀请码不匹配或已过期）")

// Socket 是打洞专用的 UDP 套接字。
type Socket struct {
	conn *net.UDPConn
	port int
}

// OpenSocket 创建用于打洞的 UDP 套接字。port 为 0 时由系统分配。
func OpenSocket(port int) (*Socket, error) {
	if port < 0 || port > 65535 {
		return nil, fmt.Errorf("非法 UDP 端口: %d", port)
	}
	addr := &net.UDPAddr{Port: port}
	conn, err := net.ListenUDP("udp", addr)
	if err != nil {
		conn, err = net.ListenUDP("udp4", addr)
		if err != nil {
			return nil, fmt.Errorf("监听 UDP 端口失败: %w", err)
		}
	}
	_ = conn.SetReadBuffer(4 << 20)
	_ = conn.SetWriteBuffer(4 << 20)
	la, _ := conn.LocalAddr().(*net.UDPAddr)
	p := port
	if la != nil {
		p = la.Port
	}
	return &Socket{conn: conn, port: p}, nil
}

// Port 返回本地 UDP 端口。
func (s *Socket) Port() int { return s.port }

// SupportsIPv6 表示该套接字是否能收发 IPv6 报文（双栈监听时为 true）。
func (s *Socket) SupportsIPv6() bool {
	la, ok := s.conn.LocalAddr().(*net.UDPAddr)
	return ok && la.IP.To4() == nil
}

// Discover 在同一个套接字上探测公网地址。
func (s *Socket) Discover(ctx context.Context, servers []string) (stun.Result, error) {
	return stun.Discover(ctx, s.conn, servers)
}

// Close 关闭套接字。
func (s *Socket) Close() error { return s.conn.Close() }

func tlsConfig() *tls.Config {
	return &tls.Config{
		// 连接本身由 QUIC/TLS 1.3 加密；身份由邀请码派生的 HMAC 校验，
		// 因此这里不做证书链校验。
		InsecureSkipVerify: true,
		ServerName:         "lanlink",
		NextProtos:         []string{alpn},
		MinVersion:         tls.VersionTLS13,
	}
}

// serverTLSConfig 生成一次性的自签证书。证书只用于加密通道，
// 对端身份由邀请码派生的 HMAC 保证，因此证书本身无需可信。
func serverTLSConfig() (*tls.Config, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "lanlink"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"lanlink"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{alpn},
		MinVersion:   tls.VersionTLS13,
	}, nil
}

func quicConfig() *quic.Config {
	return &quic.Config{
		KeepAlivePeriod:       15 * time.Second,
		MaxIdleTimeout:        90 * time.Second,
		HandshakeIdleTimeout:  8 * time.Second,
		MaxIncomingStreams:    256,
		MaxIncomingUniStreams: 16,
		EnableDatagrams:       true,
	}
}

func authMAC(secret [16]byte, session [8]byte) []byte {
	m := hmac.New(sha256.New, secret[:])
	m.Write([]byte("lanlink-auth-v1"))
	m.Write(session[:])
	return m.Sum(nil)
}

// Host 是主动监听的一方（运行着游戏服务端 / 已开放局域网的那台机器）。
type Host struct {
	sock    *Socket
	tr      *quic.Transport
	ln      *quic.Listener
	secret  [16]byte
	session [8]byte

	mu     sync.Mutex
	closed bool
}

// NewHost 在给定套接字上创建房主端。
func NewHost(sock *Socket, secret [16]byte, session [8]byte) *Host {
	return &Host{
		sock:    sock,
		tr:      &quic.Transport{Conn: sock.conn, ConnectionIDLength: 8},
		secret:  secret,
		session: session,
	}
}

// Listen 开始监听 QUIC 连接。
func (h *Host) Listen() error {
	tlsConf, err := serverTLSConfig()
	if err != nil {
		return fmt.Errorf("生成 TLS 证书失败: %w", err)
	}
	ln, err := h.tr.Listen(tlsConf, quicConfig())
	if err != nil {
		return fmt.Errorf("QUIC 监听失败: %w", err)
	}
	h.ln = ln
	return nil
}

// Accept 等待加入者连接。peers 用于同时向对方候选地址发包打洞。
func (h *Host) Accept(ctx context.Context, peers []ticket.Candidate) (*quic.Conn, error) {
	if h.ln == nil {
		if err := h.Listen(); err != nil {
			return nil, err
		}
	}
	punchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go h.punch(punchCtx, peers)

	for {
		conn, err := h.ln.Accept(ctx)
		if err != nil {
			return nil, err
		}
		if err := h.authenticate(conn); err != nil {
			_ = conn.CloseWithError(1, "auth failed")
			continue
		}
		return conn, nil
	}
}

func (h *Host) punch(ctx context.Context, peers []ticket.Candidate) {
	if len(peers) == 0 {
		return
	}
	ticker := time.NewTicker(600 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, p := range peers {
				go func(p ticket.Candidate) {
					dctx, cancel := context.WithTimeout(ctx, 900*time.Millisecond)
					defer cancel()
					conn, err := h.tr.Dial(dctx, p.UDPAddr(), tlsConfig(), quicConfig())
					if err == nil {
						// 仅用于打洞，真正的数据连接由对方发起。
						_ = conn.CloseWithError(0, "punch")
					}
				}(p)
			}
		}
	}
}

func (h *Host) authenticate(conn *quic.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := conn.AcceptStream(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	want := authMAC(h.secret, h.session)
	got := make([]byte, len(want))
	if _, err := io.ReadFull(st, got); err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return errAuth
	}
	_, err = st.Write([]byte("OK"))
	return err
}

// Close 关闭房主端。
func (h *Host) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	if h.ln != nil {
		_ = h.ln.Close()
	}
	return h.tr.Close()
}

// Client 是主动连接的一方（需要加入游戏的玩家）。
type Client struct {
	sock    *Socket
	tr      *quic.Transport
	secret  [16]byte
	session [8]byte

	mu     sync.Mutex
	closed bool
}

// NewClient 在给定套接字上创建加入端。
func NewClient(sock *Socket, secret [16]byte, session [8]byte) *Client {
	return &Client{
		sock:    sock,
		tr:      &quic.Transport{Conn: sock.conn, ConnectionIDLength: 8},
		secret:  secret,
		session: session,
	}
}

// Connect 持续向房主候选地址发起连接，直到成功或超时。
func (c *Client) Connect(ctx context.Context, peers []ticket.Candidate, timeout time.Duration) (*quic.Conn, error) {
	if len(peers) == 0 {
		return nil, errors.New("没有可用的房主地址")
	}
	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	var lastErr error
	for {
		if time.Now().After(deadline) {
			if lastErr == nil {
				lastErr = errors.New("连接超时")
			}
			return nil, lastErr
		}
		conn, err := c.tryRound(ctx, peers)
		if err == nil {
			if err := c.authenticate(conn); err == nil {
				return conn, nil
			} else {
				lastErr = err
				_ = conn.CloseWithError(1, "auth failed")
			}
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func (c *Client) tryRound(ctx context.Context, peers []ticket.Candidate) (*quic.Conn, error) {
	type result struct {
		conn *quic.Conn
		err  error
	}
	roundCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	ch := make(chan result, len(peers))
	for _, p := range peers {
		go func(p ticket.Candidate) {
			conn, err := c.tr.Dial(roundCtx, p.UDPAddr(), tlsConfig(), quicConfig())
			ch <- result{conn, err}
		}(p)
	}

	var firstErr error
	for i := 0; i < len(peers); i++ {
		r := <-ch
		if r.err == nil {
			// 回收本轮其它可能成功的连接。
			remaining := len(peers) - i - 1
			go func() {
				for j := 0; j < remaining; j++ {
					rr := <-ch
					if rr.conn != nil {
						_ = rr.conn.CloseWithError(0, "duplicate")
					}
				}
			}()
			return r.conn, nil
		}
		if firstErr == nil {
			firstErr = r.err
		}
	}
	return nil, firstErr
}

func (c *Client) authenticate(conn *quic.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := conn.OpenStreamSync(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	if _, err := st.Write(authMAC(c.secret, c.session)); err != nil {
		return err
	}
	_ = st.SetReadDeadline(time.Now().Add(10 * time.Second))
	ack := make([]byte, 2)
	if _, err := io.ReadFull(st, ack); err != nil {
		return err
	}
	if string(ack) != "OK" {
		return errAuth
	}
	return nil
}

// Close 关闭加入端。
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.tr.Close()
}
