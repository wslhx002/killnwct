package ticket

import (
	"net"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	tk, err := New(KindOffer, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	tk.MCPort = 25565
	tk.MOTD = "测试世界"
	tk.Candidates = []Candidate{
		{IP: []byte{192, 168, 1, 10}, Port: 5000},
		{IP: net.ParseIP("2001:db8::1"), Port: 5000},
	}
	code := tk.Encode()
	if len(code) == 0 {
		t.Fatal("empty code")
	}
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
	if got.MCPort != tk.MCPort || got.MOTD != tk.MOTD {
		t.Fatalf("meta mismatch: %d %q", got.MCPort, got.MOTD)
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
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	code := tk.Encode()

	// 模拟用户复制时带上的空格、换行、小写。
	messy := "  " + lower(code) + "\n"
	if _, err := Decode(messy); err != nil {
		t.Fatalf("decode messy: %v", err)
	}
}

func TestDecodeRejectsExpired(t *testing.T) {
	tk, _ := New(KindOffer, time.Second)
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	tk.Expiry = time.Now().Add(-2 * time.Minute)
	code := tk.Encode()
	if _, err := Decode(code); err == nil {
		t.Fatal("expected expired error")
	}
}

func TestDecodeRejectsCorrupt(t *testing.T) {
	tk, _ := New(KindOffer, time.Minute)
	tk.Candidates = []Candidate{{IP: []byte{10, 0, 0, 1}, Port: 1234}}
	code := tk.Encode()
	// 改掉一个字符。
	b := []byte(code)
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

func lower(s string) string {
	o := []byte(s)
	for i := range o {
		if o[i] >= 'A' && o[i] <= 'Z' {
			o[i] += 'a' - 'A'
		}
	}
	return string(o)
}
