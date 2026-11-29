package app

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/wslhx002/killnwct/internal/ticket"
)

func freeTCPPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("alloc tcp port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func freeUDPPort(t *testing.T) int {
	t.Helper()
	c, err := net.ListenUDP("udp", &net.UDPAddr{})
	if err != nil {
		t.Fatalf("alloc udp port: %v", err)
	}
	defer c.Close()
	return c.LocalAddr().(*net.UDPAddr).Port
}

func startEchoServer(t *testing.T) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen echo: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, func() { _ = ln.Close() }
}

// TestHostJoinEndToEnd 在本机回环上跑通完整的「邀请码交换 → 打洞 → TCP 隧道」链路。
func TestHostJoinEndToEnd(t *testing.T) {
	mcPort, closeMC := startEchoServer(t)
	defer closeMC()

	hostUDP := freeUDPPort(t)
	joinUDP := freeUDPPort(t)
	joinTCP := freeTCPPort(t)

	hostLog := NewRingLog(200)
	host := NewHostSession(HostConfig{
		MCPort:    mcPort,
		UDPPort:   hostUDP,
		UseSTUN:   false,
		AutoLAN:   false,
		Advertise: []ticket.Candidate{{IP: net.IPv4(127, 0, 0, 1), Port: uint16(hostUDP)}},
	}, hostLog)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if err := host.Start(ctx); err != nil {
		t.Fatalf("host start: %v\n%s", err, joinLines(hostLog.Lines()))
	}
	defer host.Stop()
	if host.Offer() == "" {
		t.Fatal("empty offer")
	}

	joinLog := NewRingLog(200)
	join := NewJoinSession(JoinConfig{
		Offer:          host.Offer(),
		LocalPort:      joinTCP,
		Bind:           "127.0.0.1",
		UDPPort:        joinUDP,
		UseSTUN:        false,
		ConnectTimeout: 15 * time.Second,
		Advertise:      []ticket.Candidate{{IP: net.IPv4(127, 0, 0, 1), Port: uint16(joinUDP)}},
	}, joinLog)
	if err := join.Start(ctx); err != nil {
		t.Fatalf("join start: %v\n%s", err, joinLines(joinLog.Lines()))
	}
	defer join.Stop()

	if err := host.ApplyAnswer(join.Answer()); err != nil {
		t.Fatalf("apply answer: %v", err)
	}

	waitConnected(t, host, join, 20*time.Second, hostLog, joinLog)

	conn, err := net.DialTimeout("tcp", join.LocalAddr(), 5*time.Second)
	if err != nil {
		t.Fatalf("dial local: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	msg := []byte("hello-mctunnel")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("read echo: %v\nhost log:\n%s\njoin log:\n%s", err, joinLines(hostLog.Lines()), joinLines(joinLog.Lines()))
	}
	if string(buf) != string(msg) {
		t.Fatalf("echo mismatch: %q", buf)
	}
}

func waitConnected(t *testing.T, host *HostSession, join *JoinSession, timeout time.Duration, hostLog, joinLog *RingLog) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		hs := host.Status()
		js := join.Status()
		if hs.Connected && js.Connected {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("connections not established\nhost: %+v\njoin: %+v\nhost log:\n%s\njoin log:\n%s",
		host.Status(), join.Status(), joinLines(hostLog.Lines()), joinLines(joinLog.Lines()))
}

func joinLines(lines []string) string {
	out := ""
	for _, l := range lines {
		out += l + "\n"
	}
	return out
}
