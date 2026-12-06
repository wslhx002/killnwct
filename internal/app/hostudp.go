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

// udpRelay 负责房主侧的 UDP 转发：每个 flow 对应一个本地 UDP 套接字。
type udpRelay struct {
	conn    *quic.Conn
	ctx     context.Context
	log     *RingLog
	targets func(port uint16) []string

	mu    sync.Mutex
	flows map[uint32]*hostUDPFlow
	drop  atomic.Int64
	once  sync.Once
}

type hostUDPFlow struct {
	id      uint32
	port    uint16
	typ     byte
	pc      *net.UDPConn
	targets []*net.UDPAddr
	last    atomic.Int64
}

func newUDPRelay(conn *quic.Conn, ctx context.Context, log *RingLog, targets func(uint16) []string) *udpRelay {
	return &udpRelay{conn: conn, ctx: ctx, log: log, targets: targets, flows: map[uint32]*hostUDPFlow{}}
}

func (r *udpRelay) run() {
	go r.janitor()
	r.receive()
}

// receive 是实际的数据报循环（单独实现以便复用缓冲区）。
func (r *udpRelay) receive() {
	for {
		b, err := r.conn.ReceiveDatagram(r.ctx)
		if err != nil {
			return
		}
		typ, port, id, payload, ok := decodeDatagram(b)
		if !ok || len(payload) == 0 {
			continue
		}
		f := r.getFlow(typ, port, id)
		if f == nil {
			continue
		}
		f.write(payload)
	}
}

func (r *udpRelay) getFlow(typ byte, port uint16, id uint32) *hostUDPFlow {
	r.mu.Lock()
	defer r.mu.Unlock()
	if f, ok := r.flows[id]; ok {
		f.last.Store(time.Now().UnixNano())
		return f
	}

	var pc *net.UDPConn
	var err error
	var targets []string
	if typ == dgDiscovery {
		pc, err = listenUDPBroadcast(0)
		targets = r.targets(port)
	} else {
		pc, err = net.ListenUDP("udp4", &net.UDPAddr{})
		targets = []string{fmt.Sprintf("127.0.0.1:%d", port)}
	}
	if err != nil {
		name := "udp"
		if typ == dgDiscovery {
			name = "discovery"
		}
		r.log.Printf("创建 UDP 转发失败（%s:%d）：%v", name, port, err)
		return nil
	}

	f := &hostUDPFlow{id: id, port: port, typ: typ, pc: pc}
	for _, t := range targets {
		addr, err := net.ResolveUDPAddr("udp4", t)
		if err != nil {
			continue
		}
		f.targets = append(f.targets, addr)
	}
	f.last.Store(time.Now().UnixNano())
	r.flows[id] = f
	go f.readLoop(r)
	return f
}

func (f *hostUDPFlow) write(payload []byte) {
	for _, t := range f.targets {
		_, _ = f.pc.WriteToUDP(payload, t)
	}
}

func (f *hostUDPFlow) readLoop(r *udpRelay) {
	buf := make([]byte, 65535)
	for {
		n, _, err := f.pc.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n == 0 {
			continue
		}
		dg := encodeDatagram(f.typ, f.port, f.id, buf[:n])
		if len(dg) > maxDatagramPacket {
			if r.drop.Add(1)%50 == 1 {
				r.log.Printf("UDP 包过大（%d 字节）已丢弃，部分游戏可能需要降低 MTU", len(dg))
			}
			continue
		}
		if err := r.conn.SendDatagram(dg); err != nil {
			if r.drop.Add(1)%50 == 1 {
				r.log.Printf("发送 UDP 数据报失败：%v", err)
			}
			return
		}
	}
}

func (r *udpRelay) janitor() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			cutoff := time.Now().Add(-2 * time.Minute).UnixNano()
			r.mu.Lock()
			for id, f := range r.flows {
				if f.last.Load() < cutoff {
					_ = f.pc.Close()
					delete(r.flows, id)
				}
			}
			r.mu.Unlock()
		}
	}
}

func (r *udpRelay) close() {
	r.once.Do(func() {
		r.mu.Lock()
		for id, f := range r.flows {
			_ = f.pc.Close()
			delete(r.flows, id)
		}
		r.mu.Unlock()
	})
}
