// Package stun 实现一个最小可用的 STUN (RFC 5389) 绑定请求客户端。
//
// 之所以要能在「已有的 UDP 套接字」上做探测，是因为 P2P 打洞必须保证：
// 查询到的公网端口 == 后续 QUIC 发报文使用的端口。若重新建套接字，NAT 映射就变了。
package stun

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"time"
)

// DefaultServers 是默认使用的公共 STUN 服务器列表。
// 这些服务器只用于发现自己的公网地址，不参与任何数据转发。
//
// 优先使用 IP 字面量：Android 上内嵌的 Go 进程无法使用系统 DNS
// （/etc/resolv.conf 不可用，查询会落到 127.0.0.1:53 被拒绝），
// 直接写 IP 才能保证 STUN 可用；域名作为后备，供普通桌面环境使用。
var DefaultServers = []string{
	"111.206.174.2:3478",   // 小米 STUN
	"106.55.99.228:3478",   // 腾讯 STUN
	"74.125.250.129:19302", // Google STUN
	"162.159.207.0:3478",   // Cloudflare STUN
	"stun.miwifi.com:3478",
	"stun.l.google.com:19302",
	"stun.cloudflare.com:3478",
}

const (
	magicCookie   uint32 = 0x2112A442
	bindingReq    uint16 = 0x0001
	bindingResp   uint16 = 0x0101
	attrMapped    uint16 = 0x0001
	attrXorMapped uint16 = 0x0020
	headerLen            = 20
)

// Result 描述一次成功的 STUN 探测结果。
type Result struct {
	IP     net.IP
	Port   int
	Server string
}

// Discover 在 conn 上向 servers 依次发起绑定请求，返回第一个成功结果。
// 调用期间会临时设置读写超时，返回前恢复为零值。
func Discover(ctx context.Context, conn *net.UDPConn, servers []string) (Result, error) {
	if len(servers) == 0 {
		servers = DefaultServers
	}
	defer func() {
		_ = conn.SetReadDeadline(time.Time{})
		_ = conn.SetWriteDeadline(time.Time{})
	}()

	var lastErr error
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		res, err := discoverOne(ctx, conn, server)
		if err == nil {
			return res, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的 STUN 服务器")
	}
	return Result{}, lastErr
}

func discoverOne(ctx context.Context, conn *net.UDPConn, server string) (Result, error) {
	raddr, err := net.ResolveUDPAddr("udp", server)
	if err != nil {
		return Result{}, fmt.Errorf("解析 STUN 服务器 %s: %w", server, err)
	}

	req := make([]byte, headerLen)
	binary.BigEndian.PutUint16(req[0:2], bindingReq)
	binary.BigEndian.PutUint16(req[2:4], 0)
	binary.BigEndian.PutUint32(req[4:8], magicCookie)
	var txid [12]byte
	if _, err := rand.Read(txid[:]); err != nil {
		return Result{}, err
	}
	copy(req[8:20], txid[:])

	deadline := time.Now().Add(1500 * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}

	_ = conn.SetWriteDeadline(deadline)
	if _, err := conn.WriteToUDP(req, raddr); err != nil {
		return Result{}, err
	}

	buf := make([]byte, 1500)
	for {
		_ = conn.SetReadDeadline(deadline)
		n, _, err := conn.ReadFromUDP(buf)
		if err != nil {
			return Result{}, fmt.Errorf("STUN %s 无响应: %w", server, err)
		}
		ip, port, err := parseBindingResponse(buf[:n], txid)
		if err != nil {
			// 可能收到无关报文，继续等待。
			if time.Now().After(deadline) {
				return Result{}, err
			}
			continue
		}
		return Result{IP: ip, Port: port, Server: server}, nil
	}
}

func parseBindingResponse(b []byte, txid [12]byte) (net.IP, int, error) {
	if len(b) < headerLen {
		return nil, 0, errors.New("STUN 响应过短")
	}
	if binary.BigEndian.Uint16(b[0:2]) != bindingResp {
		return nil, 0, errors.New("不是 STUN 绑定成功响应")
	}
	if binary.BigEndian.Uint32(b[4:8]) != magicCookie {
		return nil, 0, errors.New("STUN magic cookie 不匹配")
	}
	if string(b[8:20]) != string(txid[:]) {
		return nil, 0, errors.New("STUN 事务号不匹配")
	}
	msgLen := int(binary.BigEndian.Uint16(b[2:4]))
	if headerLen+msgLen > len(b) {
		return nil, 0, errors.New("STUN 响应长度非法")
	}

	var mappedIP net.IP
	var mappedPort int
	for off := headerLen; off+4 <= headerLen+msgLen; {
		atype := binary.BigEndian.Uint16(b[off : off+2])
		alen := int(binary.BigEndian.Uint16(b[off+2 : off+4]))
		val := b[off+4 : off+4+alen]
		switch atype {
		case attrXorMapped:
			ip, port, err := decodeAddress(val, true, txid)
			if err == nil {
				mappedIP, mappedPort = ip, port
			}
		case attrMapped:
			ip, port, err := decodeAddress(val, false, txid)
			if err == nil && mappedIP == nil {
				mappedIP, mappedPort = ip, port
			}
		}
		off += 4 + alen
		// 属性按 4 字节对齐。
		if pad := alen % 4; pad != 0 {
			off += 4 - pad
		}
	}
	if mappedIP == nil {
		return nil, 0, errors.New("STUN 响应中没有映射地址")
	}
	return mappedIP, mappedPort, nil
}

func decodeAddress(val []byte, xor bool, txid [12]byte) (net.IP, int, error) {
	if len(val) < 4 {
		return nil, 0, errors.New("地址属性过短")
	}
	family := val[1]
	port := int(binary.BigEndian.Uint16(val[2:4]))
	if xor {
		port ^= int(magicCookie >> 16)
	}
	switch family {
	case 0x01:
		if len(val) < 8 {
			return nil, 0, errors.New("IPv4 地址过短")
		}
		ip := make(net.IP, 4)
		copy(ip, val[4:8])
		if xor {
			var m [4]byte
			binary.BigEndian.PutUint32(m[:], magicCookie)
			for i := 0; i < 4; i++ {
				ip[i] ^= m[i]
			}
		}
		return ip, port, nil
	case 0x02:
		if len(val) < 20 {
			return nil, 0, errors.New("IPv6 地址过短")
		}
		ip := make(net.IP, 16)
		copy(ip, val[4:20])
		if xor {
			var m [16]byte
			binary.BigEndian.PutUint32(m[0:4], magicCookie)
			copy(m[4:], txid[:])
			for i := 0; i < 16; i++ {
				ip[i] ^= m[i]
			}
		}
		return ip, port, nil
	default:
		return nil, 0, fmt.Errorf("未知 STUN 地址族: %d", family)
	}
}
