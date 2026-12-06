package rules

import (
	"strings"
	"testing"
)

func TestParseRules(t *testing.T) {
	rs, err := Parse("25565, 7000-7002, udp:19132", TCP)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range rs {
		got = append(got, r.String())
	}
	want := "tcp:25565,tcp:7000,tcp:7001,tcp:7002,udp:19132"
	if strings.Join(got, ",") != want {
		t.Fatalf("got %v", got)
	}
}

func TestParseRejectsBadPorts(t *testing.T) {
	for _, spec := range []string{"0", "70000", "10-5", "abc", "1-99"} {
		if _, err := Parse(spec, TCP); err == nil {
			t.Fatalf("%q should fail", spec)
		}
	}
}

func TestParseDiscovery(t *testing.T) {
	ports, err := ParseDiscovery("4445, udp:19132, 4445")
	if err != nil {
		t.Fatal(err)
	}
	if len(ports) != 2 || ports[0] != 4445 || ports[1] != 19132 {
		t.Fatalf("ports = %v", ports)
	}
}

func TestComposePreset(t *testing.T) {
	rs, disc, name, mc, err := Compose("terraria", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if name != "泰拉瑞亚 Terraria" {
		t.Fatalf("name = %q", name)
	}
	if len(rs) != 1 || rs[0].String() != "tcp:7777" {
		t.Fatalf("rules = %v", rs)
	}
	if len(disc) != 0 || mc != nil {
		t.Fatalf("unexpected discovery: %v %v", disc, mc)
	}
}

func TestComposeMinecraftDiscovery(t *testing.T) {
	rs, disc, _, mc, err := Compose("minecraft-java", "", "", "4446", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || rs[0].String() != "tcp:25565" {
		t.Fatalf("rules = %v", rs)
	}
	if len(disc) != 2 || disc[0] != 4445 || disc[1] != 4446 {
		t.Fatalf("discovery = %v", disc)
	}
	if len(mc[4445]) == 0 {
		t.Fatalf("missing multicast targets")
	}
}

func TestComposeCustom(t *testing.T) {
	rs, disc, name, _, err := Compose("custom", "8080", "7777-7778", "4445", "我的游戏")
	if err != nil {
		t.Fatal(err)
	}
	if name != "我的游戏" {
		t.Fatalf("name = %q", name)
	}
	if len(rs) != 3 {
		t.Fatalf("rules = %v", rs)
	}
	if len(disc) != 1 || disc[0] != 4445 {
		t.Fatalf("discovery = %v", disc)
	}
}

func TestComposeEmpty(t *testing.T) {
	if _, _, _, _, err := Compose("custom", "", "", "", ""); err == nil {
		t.Fatal("expected error")
	}
}

func TestAllPresetsValid(t *testing.T) {
	for _, p := range Presets {
		if p.ID == "custom" {
			continue
		}
		if len(p.Rules) == 0 {
			t.Errorf("%s has no rules", p.ID)
		}
		for _, r := range p.Rules {
			if r.Port == 0 {
				t.Errorf("%s has zero port", p.ID)
			}
		}
		if len(p.Rules) > MaxRules {
			t.Errorf("%s has too many rules: %d", p.ID, len(p.Rules))
		}
	}
}
