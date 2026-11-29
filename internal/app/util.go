package app

import (
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/wslhx002/killnwct/internal/ticket"
)

// ParseCandidates 解析 "1.2.3.4:5000, [2001:db8::1]:5000" 形式的候选地址。
func ParseCandidates(s string) ([]ticket.Candidate, error) {
	s = strings.ReplaceAll(s, ";", ",")
	s = strings.ReplaceAll(s, "\n", ",")
	s = strings.ReplaceAll(s, " ", ",")
	var out []ticket.Candidate
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		host, portStr, err := net.SplitHostPort(part)
		if err != nil {
			return nil, fmt.Errorf("候选地址 %q 格式应为 ip:port: %w", part, err)
		}
		port, err := strconv.Atoi(portStr)
		if err != nil || port <= 0 || port > 65535 {
			return nil, fmt.Errorf("候选地址 %q 端口非法", part)
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return nil, fmt.Errorf("候选地址 %q 不是合法 IP", part)
		}
		out = append(out, ticket.Candidate{IP: ip, Port: uint16(port)})
	}
	return out, nil
}
