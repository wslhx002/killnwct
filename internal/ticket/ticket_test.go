package ticket

import (
	"net"
	"testing"
	"time"

	"github.com/wslhx002/killnwct/internal/rules"
)

func TestRoundTrip(t *testing.T) {
	tk, err := New(KindOffer, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tk.App = "泰拉瑞亚"
	tk.Rules = []rules.Rule{
		{Proto: rules.TCP, Port: 7777},
		{Proto: rules.UDP, Port: 27015},
	}
	tk.Discovery = []uint16{4445}
	tk.MOTD = "测试世界"
	tk.Candidates = []Candidate{
		{IP: []byte{192, 168, 1, 10}, Port: 5000},
		{IP: net.ParseIP("2001:db8::1"), Port: 5000},
	}
	code := tk.Encode()
	got, err := Decode(code)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Kind != tk.Kind {
		t.Fatalf("kind mismatch: %v != %v", got.Kind, tk.Kind)
	}
	if got.Secret != tk.Secret || got.Session != tk.Session {
		t.Fatal("secret/session mismatch")
	}
	if got.App != tk.App || got.MOTD != tk.MOTD {
		t.Fatalf("meta mismatch: %q %q", got.App, got.MOTD)
	}
	if len(got.Rules) != 2 || got.Rules[0].String() != "tcp:7777" || got.Rules[1].String() != "udp:27015" {
		t.Fatalf("rules = %+v", got.Rules)
	}
	if len(got.Discovery) != 1 || got.Discovery[0] != 4445 {
		t.Fatalf("discovery = %+v", got.Discovery)
	}
	if len(got.Candidates) != 2 {
		t.Fatalf("candidates = %d", len(got.Candidates))
	}
	if got.Candidates[0].String() != "192.168.1.10:5000" {
		t.Fatalf("candidate[0] = %s", got.Candidates[0].String())
	}
	if got.Candidates[1].String() != "[2001:db8::1]:5000" {
		t.Fatalf("candidate[1] = %s", got.Candidates[1].String())
	}
}

func TestDecodeWithNoise(t *testing.T) {
	tk, _ := New(KindAnswer, time.Minute)
	tk.Rules = []rules.Rule{{Proto: rules.TCP, Port: 25565}}
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	if _, err := Decode("  " + lower(tk.Encode()) + "\n"); err != nil {
		t.Fatalf("decode messy: %v", err)
	}
}

func TestDecodeRejectsExpired(t *testing.T) {
	tk, _ := New(KindOffer, time.Second)
	tk.Rules = []rules.Rule{{Proto: rules.TCP, Port: 25565}}
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	tk.Expiry = time.Now().Add(-2 * time.Minute)
	if _, err := Decode(tk.Encode()); err == nil {
		t.Fatal("expected expired error")
	}
}

func TestDecodeRejectsCorrupt(t *testing.T) {
	tk, _ := New(KindOffer, time.Minute)
	tk.Rules = []rules.Rule{{Proto: rules.TCP, Port: 25565}}
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	b := []byte(tk.Encode())
	for i := range b {
		if b[i] >= 'A' && b[i] < 'Z' {
			b[i]++
			break
		}
	}
	if _, err := Decode(string(b)); err == nil {
		t.Fatal("expected checksum error")
	}
}

func TestDecodeRequiresRules(t *testing.T) {
	tk, _ := New(KindOffer, time.Minute)
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	if _, err := Decode(tk.Encode()); err == nil {
		t.Fatal("expected missing rules error")
	}
}

func lower(s string) string {
	o := []byte(s)
	for i := range o {
		if o[i] >= 'A' && o[i] <= 'Z' {
			o[i] += 'a' - 'A'
		}
	}
	return string(o)
}
