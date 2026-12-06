package app

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/wslhx002/killnwct/internal/rules"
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

func startTCPEcho(t *testing.T) (int, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp echo: %v", err)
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

func startUDPEcho(t *testing.T) (int, func()) {
	t.Helper()
	pc, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatalf("listen udp echo: %v", err)
	}
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := pc.ReadFromUDP(buf)
			if err != nil {
				return
			}
			_, _ = pc.WriteToUDP(buf[:n], addr)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port, func() { _ = pc.Close() }
}

func TestTCPAndUDPEndToEnd(t *testing.T) {
	tcpPort, closeTCP := startTCPEcho(t)
	defer closeTCP()
	udpPort, closeUDP := startUDPEcho(t)
	defer closeUDP()

	hostUDP := freeUDPPort(t)
	joinUDP := freeUDPPort(t)

	hostLog := NewRingLog(300)
	host := NewHostSession(HostConfig{
		App:     "E2E",
		Rules:   []rules.Rule{{Proto: rules.TCP, Port: uint16(tcpPort)}, {Proto: rules.UDP, Port: uint16(udpPort)}},
		UDPPort: hostUDP,
		UseSTUN: false,
		Advertise: []ticket.Candidate{
			{IP: net.IPv4(127, 0, 0, 1), Port: uint16(hostUDP)},
		},
	}, hostLog)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if err := host.Start(ctx); err != nil {
		t.Fatalf("host start: %v\n%s", err, joinLines(hostLog.Lines()))
	}
	defer host.Stop()

	joinLog := NewRingLog(300)
	join := NewJoinSession(JoinConfig{
		Offer:          host.Offer(),
		Bind:           "127.0.0.1",
		UDPPort:        joinUDP,
		UseSTUN:        false,
		ConnectTimeout: 15 * time.Second,
		Advertise: []ticket.Candidate{
			{IP: net.IPv4(127, 0, 0, 1), Port: uint16(joinUDP)},
		},
	}, joinLog)
	if err := join.Start(ctx); err != nil {
		t.Fatalf("join start: %v\n%s", err, joinLines(joinLog.Lines()))
	}
	defer join.Stop()

	if err := host.ApplyAnswer(join.Answer()); err != nil {
		t.Fatalf("apply answer: %v", err)
	}
	waitConnected(t, host, join, 20*time.Second, hostLog, joinLog)

	var tcpAddr, udpAddr string
	for _, f := range join.Status().Forwards {
		if !f.OK {
			continue
		}
		switch f.Proto {
		case "tcp":
			tcpAddr = f.LocalAddr
		case "udp":
			udpAddr = f.LocalAddr
		}
	}
	if tcpAddr == "" || udpAddr == "" {
		t.Fatalf("missing forwards: %+v", join.Status().Forwards)
	}

	// TCP 回环
	conn, err := net.DialTimeout("tcp", tcpAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial tcp forward: %v", err)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	msg := []byte("hello-lanlink")
	if _, err := conn.Write(msg); err != nil {
		t.Fatalf("tcp write: %v", err)
	}
	buf := make([]byte, len(msg))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("tcp read: %v\nhost:\n%s\njoin:\n%s", err, joinLines(hostLog.Lines()), joinLines(joinLog.Lines()))
	}
	if string(buf) != string(msg) {
		t.Fatalf("tcp echo mismatch: %q", buf)
	}
	_ = conn.Close()

	// UDP 回环
	uc, err := net.DialTimeout("udp", udpAddr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial udp forward: %v", err)
	}
	defer uc.Close()
	_ = uc.SetDeadline(time.Now().Add(10 * time.Second))
	umsg := []byte("udp-lanlink")
	if _, err := uc.Write(umsg); err != nil {
		t.Fatalf("udp write: %v", err)
	}
	ubuf := make([]byte, 2048)
	n, err := uc.Read(ubuf)
	if err != nil {
		t.Fatalf("udp read: %v\nhost:\n%s\njoin:\n%s", err, joinLines(hostLog.Lines()), joinLines(joinLog.Lines()))
	}
	if string(ubuf[:n]) != string(umsg) {
		t.Fatalf("udp echo mismatch: %q", ubuf[:n])
	}
}

func waitConnected(t *testing.T, host *HostSession, join *JoinSession, timeout time.Duration, hostLog, joinLog *RingLog) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if host.Status().Connected && join.Status().Connected {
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
