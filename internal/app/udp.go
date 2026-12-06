package app

import (
	"context"
	"fmt"
	"net"
	"time"

	"golang.org/x/net/ipv4"
)

// listenUDPBroadcast 绑定一个允许广播的 UDP 端口。
func listenUDPBroadcast(port int) (*net.UDPConn, error) {
	lc := net.ListenConfig{Control: controlBroadcast}
	pc, err := lc.ListenPacket(context.Background(), "udp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return nil, err
	}
	if udp, ok := pc.(*net.UDPConn); ok {
		_ = udp.SetReadBuffer(1 << 20)
		return udp, nil
	}
	_ = pc.Close()
	return nil, fmt.Errorf("无法转换为 UDPConn")
}

// bindUDP 尝试绑定指定端口；被占用时自动顺延，返回实际端口。
func bindUDP(want int, broadcast bool) (*net.UDPConn, int, error) {
	start := want
	if start <= 0 {
		start = 20000
	}
	var lastErr error
	for p := start; p <= start+50 && p <= 65535; p++ {
		var conn *net.UDPConn
		var err error
		if broadcast {
			conn, err = listenUDPBroadcast(p)
		} else {
			conn, err = net.ListenUDP("udp4", &net.UDPAddr{Port: p})
		}
		if err == nil {
			return conn, p, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("没有可用 UDP 端口")
	}
	return nil, 0, lastErr
}

// joinMulticast 让 socket 加入常见局域网发现组播组。
func joinMulticast(conn *net.UDPConn, groups []net.IP) {
	p := ipv4.NewPacketConn(conn)
	ifaces, _ := net.Interfaces()
	for _, group := range groups {
		addr := &net.UDPAddr{IP: group}
		for i := range ifaces {
			ifi := ifaces[i]
			if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 {
				continue
			}
			_ = p.JoinGroup(&ifi, addr)
		}
	}
}

// discoveryGroups 是默认加入的组播组；Minecraft Java 使用 224.0.2.60。
func discoveryGroups() []net.IP {
	return []net.IP{net.IPv4(224, 0, 2, 60)}
}

// waitCtx 在 ctx 结束或 d 后返回 true 表示 ctx 已结束。
func waitCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}
