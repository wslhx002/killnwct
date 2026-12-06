package app

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// udpJoin 负责加入侧的 UDP 转发：每个本地端口一个套接字，每个来源地址一个 flow。
type udpJoin struct {
	ctx context.Context
	log *RingLog

	mu       sync.Mutex
	qconn    *quic.Conn
	sockets  []*joinUDPSocket
	byID     map[uint32]*joinFlow
	byKey    map[string]uint32
	nextFlow uint32
	drop     atomic.Int64
	closed   bool
}

type joinUDPSocket struct {
	hostPort  uint16
	localPort int
	discovery bool
	pc        *net.UDPConn
}

type joinFlow struct {
	id   uint32
	sock *joinUDPSocket
	src  *net.UDPAddr
	last time.Time
}

func newUDPJoin(ctx context.Context, log *RingLog) *udpJoin {
	return &udpJoin{
		ctx: ctx, log: log,
		byID: map[uint32]*joinFlow{}, byKey: map[string]uint32{},
	}
}

func (u *udpJoin) setConn(conn *quic.Conn) {
	u.mu.Lock()
	u.qconn = conn
	u.mu.Unlock()
}

func (u *udpJoin) waitConn() *quic.Conn {
	for {
		u.mu.Lock()
		conn := u.qconn
		closed := u.closed
		u.mu.Unlock()
		if conn != nil || closed {
			return conn
		}
		if u.ctx.Err() != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// addSocket 绑定本地 UDP 端口并开始接收。
func (u *udpJoin) addSocket(hostPort uint16, want int, discovery, strict bool) (int, error) {
	pc, actual, err := bindUDP(want, discovery)
	if err != nil {
		return 0, err
	}
	if strict && actual != want {
		_ = pc.Close()
		return 0, fmt.Errorf("端口 %d 被占用，无法启用局域网发现", want)
	}
	if discovery {
		joinMulticast(pc, discoveryGroups())
	}
	s := &joinUDPSocket{hostPort: hostPort, localPort: actual, discovery: discovery, pc: pc}
	u.mu.Lock()
	u.sockets = append(u.sockets, s)
	u.mu.Unlock()
	go u.readSocket(s)
	return actual, nil
}

// markDiscovery 把已绑定的 UDP 端口标记为发现端口。
func (u *udpJoin) markDiscovery(port uint16) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, s := range u.sockets {
		if int(s.hostPort) == int(port) {
			s.discovery = true
			joinMulticast(s.pc, discoveryGroups())
			return true
		}
	}
	return false
}

func (u *udpJoin) readSocket(s *joinUDPSocket) {
	buf := make([]byte, 65535)
	for {
		n, src, err := s.pc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n == 0 {
			continue
		}
		id := u.flowFor(s, src)
		typ := dgUDP
		if s.discovery {
			typ = dgDiscovery
		}
		dg := encodeDatagram(typ, s.hostPort, id, buf[:n])
		if len(dg) > maxDatagramPacket {
			u.dropLarge(len(dg))
			continue
		}
		conn := u.waitConn()
		if conn == nil {
			return
		}
		if err := conn.SendDatagram(dg); err != nil {
			u.dropSend(err)
		}
	}
}

func (u *udpJoin) flowFor(s *joinUDPSocket, src *net.UDPAddr) uint32 {
	key := fmt.Sprintf("%d|%s", s.hostPort, src.String())
	u.mu.Lock()
	defer u.mu.Unlock()
	if id, ok := u.byKey[key]; ok {
		if f := u.byID[id]; f != nil {
			f.last = time.Now()
		}
		return id
	}
	u.nextFlow++
	id := u.nextFlow
	u.byKey[key] = id
	u.byID[id] = &joinFlow{id: id, sock: s, src: src, last: time.Now()}
	return id
}

// receive 处理来自房主的 UDP 回包。
func (u *udpJoin) receive() {
	conn := u.waitConn()
	if conn == nil {
		return
	}
	for {
		b, err := conn.ReceiveDatagram(u.ctx)
		if err != nil {
			return
		}
		_, _, id, payload, ok := decodeDatagram(b)
		if !ok || len(payload) == 0 {
			continue
		}
		u.mu.Lock()
		f := u.byID[id]
		u.mu.Unlock()
		if f == nil {
			continue
		}
		_, _ = f.sock.pc.WriteToUDP(payload, f.src)
	}
}

func (u *udpJoin) dropLarge(size int) {
	if u.drop.Add(1)%50 == 1 {
		u.log.Printf("UDP 包过大（%d 字节）已丢弃，部分游戏可能需要降低 MTU", size)
	}
}

func (u *udpJoin) dropSend(err error) {
	if u.drop.Add(1)%50 == 1 {
		u.log.Printf("发送 UDP 数据报失败：%v", err)
	}
}

func (u *udpJoin) close() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return
	}
	u.closed = true
	for _, s := range u.sockets {
		_ = s.pc.Close()
	}
	u.sockets = nil
}
