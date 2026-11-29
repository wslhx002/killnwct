package p2p

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/wslhx002/killnwct/internal/ticket"
)

// GatherOptions 控制候选地址的收集。
type GatherOptions struct {
	// UseSTUN 为 true 时通过公共 STUN 服务器探测公网地址。
	UseSTUN bool
	// STUNServers 为空时使用默认服务器。
	STUNServers []string
	// Extra 是用户手动追加的候选地址，会排在列表最前面。
	Extra []ticket.Candidate
	// IncludeLoopback 为 true 时把 127.0.0.1 也作为候选（本机测试用）。
	IncludeLoopback bool
}

// Gathered 是候选地址收集结果。
type Gathered struct {
	Candidates []ticket.Candidate
	Public     string
	STUNError  string
	LocalIPv4  []string
	LocalIPv6  []string
}

// Gather 收集本机可用于打洞的候选地址。
func Gather(ctx context.Context, sock *Socket, opts GatherOptions) Gathered {
	var g Gathered
	seen := make(map[string]bool)
	add := func(ip net.IP, port int) {
		if ip == nil || port <= 0 || port > 65535 {
			return
		}
		c := ticket.Candidate{IP: ip, Port: uint16(port)}
		key := c.String()
		if seen[key] {
			return
		}
		seen[key] = true
		g.Candidates = append(g.Candidates, c)
	}

	for _, c := range opts.Extra {
		add(c.IP, int(c.Port))
	}

	if opts.UseSTUN {
		stunCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		res, err := sock.Discover(stunCtx, opts.STUNServers)
		cancel()
		if err != nil {
			g.STUNError = err.Error()
		} else {
			g.Public = net.JoinHostPort(res.IP.String(), fmt.Sprint(res.Port))
			add(res.IP, res.Port)
		}
	}

	port := sock.Port()
	ipv6Cap := sock.SupportsIPv6()

	ifaces, _ := net.Interfaces()
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP
			if ip.IsLoopback() {
				if opts.IncludeLoopback && ip.To4() != nil {
					add(ip, port)
				}
				continue
			}
			if ip.To4() != nil {
				if ip.IsLinkLocalUnicast() {
					continue
				}
				key := ip.String()
				if !contains(g.LocalIPv4, key) {
					g.LocalIPv4 = append(g.LocalIPv4, key)
				}
				add(ip, port)
				continue
			}
			if !ipv6Cap || !ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() {
				continue
			}
			key := ip.String()
			if !contains(g.LocalIPv6, key) {
				g.LocalIPv6 = append(g.LocalIPv6, key)
			}
			add(ip, port)
		}
	}

	return g
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}
