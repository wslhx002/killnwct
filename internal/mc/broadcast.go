package mc

import (
	"context"
	"fmt"
	"io"
	"net"

	"golang.org/x/net/ipv4"
)

// StartLANBridge 在加入方启动一个假的局域网房间广播，
// 使同一 WiFi 下的其他正版客户端在「多人游戏」列表中直接看到该房间。
// advertisePort 是本地隧道 TCP 监听端口。
func StartLANBridge(ctx context.Context, advertisePort int, motd string) (io.Closer, error) {
	if advertisePort <= 0 || advertisePort > 65535 {
		return nil, fmt.Errorf("非法端口: %d", advertisePort)
	}
	if motd == "" {
		motd = "MCTunnel World"
	}
	lc := net.ListenConfig{Control: reuseControl}
	pconn, err := lc.ListenPacket(ctx, "udp4", fmt.Sprintf(":%d", lanPort))
	if err != nil {
		return nil, fmt.Errorf("监听局域网广播端口 %d 失败: %w", lanPort, err)
	}

	p := ipv4.NewPacketConn(pconn)
	group := &net.UDPAddr{IP: net.IPv4(224, 0, 2, 60)}
	ifaces, _ := net.Interfaces()
	for i := range ifaces {
		ifi := ifaces[i]
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 {
			continue
		}
		_ = p.JoinGroup(&ifi, group)
	}

	reply := buildLANReply(motd, advertisePort)
	go func() {
		buf := make([]byte, 2048)
		for {
			n, _, src, err := p.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < len(lanMagic) || string(buf[:len(lanMagic)]) != lanMagic {
				continue
			}
			_, _ = p.PacketConn.WriteTo(reply, src)
		}
	}()

	return &lanBridge{pconn: pconn}, nil
}

type lanBridge struct {
	pconn net.PacketConn
}

func (b *lanBridge) Close() error {
	return b.pconn.Close()
}
