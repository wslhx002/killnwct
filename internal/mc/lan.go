// Package mc 封装「我的世界 Java 版」联机相关的协议细节：
// 局域网广播协议、日志中的开放端口探测、服务器状态查询（Server List Ping）。
package mc

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"time"
)

const (
	lanMagic = "[MOTD]"
	lanGroup = "224.0.2.60"
	lanPort  = 4445
)

// LANWorld 描述一个通过局域网广播发现的房间。
type LANWorld struct {
	MOTD string
	Port int
}

var lanQuery = append([]byte(lanMagic), 0)

// QueryLAN 向局域网广播地址查询当前开放的房间，返回在 timeout 内收到的响应。
func QueryLAN(ctx context.Context, timeout time.Duration) []LANWorld {
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)

	targets := []*net.UDPAddr{
		{IP: net.ParseIP(lanGroup), Port: lanPort},
		{IP: net.IPv4(127, 0, 0, 1), Port: lanPort},
	}
	for _, t := range targets {
		_, _ = conn.WriteToUDP(lanQuery, t)
	}

	var out []LANWorld
	seen := make(map[int]bool)
	buf := make([]byte, 2048)
	for {
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		w, ok := parseLANResponse(buf[:n])
		if !ok || seen[w.Port] {
			continue
		}
		seen[w.Port] = true
		out = append(out, w)
	}
	return out
}

func parseLANResponse(b []byte) (LANWorld, bool) {
	if len(b) < len(lanMagic)+1 || !bytes.HasPrefix(b, []byte(lanMagic)) {
		return LANWorld{}, false
	}
	motdLen := int(b[len(lanMagic)])
	off := len(lanMagic) + 1
	if off+motdLen+2 > len(b) {
		return LANWorld{}, false
	}
	return LANWorld{
		MOTD: string(b[off : off+motdLen]),
		Port: int(binary.BigEndian.Uint16(b[off+motdLen : off+motdLen+2])),
	}, true
}

func buildLANReply(motd string, port int) []byte {
	m := []byte(motd)
	if len(m) > 200 {
		m = m[:200]
	}
	out := make([]byte, 0, len(lanMagic)+1+len(m)+2)
	out = append(out, lanMagic...)
	out = append(out, byte(len(m)))
	out = append(out, m...)
	out = binary.BigEndian.AppendUint16(out, uint16(port))
	return out
}
