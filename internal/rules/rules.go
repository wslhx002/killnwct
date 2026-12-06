// Package rules 定义通用的局域网联机转发规则与常见游戏预设。
package rules

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Proto 是转发协议。
type Proto uint8

const (
	TCP Proto = 1
	UDP Proto = 2
)

func (p Proto) String() string {
	if p == UDP {
		return "udp"
	}
	return "tcp"
}

// Rule 表示一条「本地端口 -> 对方端口」的转发规则。
// 两端使用相同端口号；若加入端端口被占用会自动顺延并在界面显示实际地址。
type Rule struct {
	Proto Proto
	Port  uint16
}

func (r Rule) String() string {
	return fmt.Sprintf("%s:%d", r.Proto, r.Port)
}

// Key 返回唯一标识。
func (r Rule) Key() string { return r.String() }

// MaxRules 是单个房间允许的最大规则数。
const MaxRules = 32

// MaxRange 是单个端口范围最多展开的数量。
const MaxRange = 16

// Parse 解析端口列表，例如 "25565,7777-7778"，可带 tcp:/udp: 前缀覆盖默认协议。
func Parse(spec string, defaultProto Proto) ([]Rule, error) {
	if defaultProto != UDP {
		defaultProto = TCP
	}
	spec = strings.NewReplacer("，", ",", ";", ",", "\n", ",", " ", ",").Replace(spec)
	var out []Rule
	seen := map[string]bool{}
	for _, token := range strings.Split(spec, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		proto := defaultProto
		lower := strings.ToLower(token)
		if strings.HasPrefix(lower, "tcp:") {
			proto = TCP
			token = token[4:]
		} else if strings.HasPrefix(lower, "udp:") {
			proto = UDP
			token = token[4:]
		}
		start, end, err := parseRange(token)
		if err != nil {
			return nil, err
		}
		if end-start+1 > MaxRange {
			return nil, fmt.Errorf("端口范围 %s 过大（最多 %d 个）", token, MaxRange)
		}
		for p := start; p <= end; p++ {
			r := Rule{Proto: proto, Port: uint16(p)}
			if seen[r.Key()] {
				continue
			}
			seen[r.Key()] = true
			out = append(out, r)
			if len(out) > MaxRules {
				return nil, fmt.Errorf("规则数量超过上限 %d", MaxRules)
			}
		}
	}
	return out, nil
}

func parseRange(s string) (int, int, error) {
	parts := strings.SplitN(s, "-", 2)
	start, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || start <= 0 || start > 65535 {
		return 0, 0, fmt.Errorf("端口 %q 非法", s)
	}
	end := start
	if len(parts) == 2 {
		end, err = strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || end < start || end > 65535 {
			return 0, 0, fmt.Errorf("端口范围 %q 非法", s)
		}
	}
	return start, end, nil
}

// ParseDiscovery 解析发现广播端口列表（仅 UDP 端口号）。
func ParseDiscovery(spec string) ([]uint16, error) {
	spec = strings.NewReplacer("，", ",", ";", ",", "\n", ",", " ", ",").Replace(spec)
	var out []uint16
	seen := map[uint16]bool{}
	for _, token := range strings.Split(spec, ",") {
		token = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(token), "udp:"))
		if token == "" {
			continue
		}
		start, end, err := parseRange(token)
		if err != nil {
			return nil, err
		}
		for p := start; p <= end; p++ {
			if seen[uint16(p)] {
				continue
			}
			seen[uint16(p)] = true
			out = append(out, uint16(p))
		}
	}
	return out, nil
}

// Dedup 去重并保持顺序。
func Dedup(in []Rule) []Rule {
	seen := map[string]bool{}
	out := make([]Rule, 0, len(in))
	for _, r := range in {
		if seen[r.Key()] {
			continue
		}
		seen[r.Key()] = true
		out = append(out, r)
	}
	return out
}

// Preset 是内置的联机预设。
type Preset struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Category  string   `json:"category"`
	Rules     []Rule   `json:"-"`
	Ports     []string `json:"ports"`
	Discovery []uint16 `json:"discovery,omitempty"`
	// Multicast 是发现端口对应的额外组播目标（如 Minecraft 224.0.2.60）。
	Multicast map[uint16][]string `json:"-"`
	Note      string              `json:"note,omitempty"`
}

// DiscoveryTargets 返回某个发现端口需要发送的目标地址。
func (p Preset) DiscoveryTargets(port uint16) []string {
	out := []string{fmt.Sprintf("255.255.255.255:%d", port)}
	for _, m := range p.Multicast[port] {
		if !strings.Contains(m, ":") {
			m = fmt.Sprintf("%s:%d", m, port)
		}
		out = append(out, m)
	}
	return out
}

func p(proto Proto, ports ...int) []Rule {
	var out []Rule
	for _, port := range ports {
		out = append(out, Rule{Proto: proto, Port: uint16(port)})
	}
	return out
}

func span(proto Proto, start, end int) []Rule {
	var out []Rule
	for port := start; port <= end; port++ {
		out = append(out, Rule{Proto: proto, Port: uint16(port)})
	}
	return out
}

// Presets 是所有内置预设。覆盖主流「可通过局域网 / 直连 IP 联机」的游戏。
var Presets = []Preset{
	{
		ID: "minecraft-java", Name: "Minecraft Java 版", Category: "沙盒",
		Rules:     p(TCP, 25565),
		Ports:     []string{"tcp:25565"},
		Discovery: []uint16{4445},
		Multicast: map[uint16][]string{4445: {"224.0.2.60"}},
		Note:      "支持「对局域网开放」自动检测世界端口与名称",
	},
	{
		ID: "minecraft-bedrock", Name: "Minecraft 基岩版", Category: "沙盒",
		Rules: p(UDP, 19132), Ports: []string{"udp:19132"},
		Note: "基岩版走 UDP，加入端地址填写 127.0.0.1:19132",
	},
	{
		ID: "terraria", Name: "泰拉瑞亚 Terraria", Category: "沙盒",
		Rules: p(TCP, 7777), Ports: []string{"tcp:7777"},
	},
	{
		ID: "stardew-valley", Name: "星露谷物语", Category: "模拟",
		Rules: p(TCP, 24642), Ports: []string{"tcp:24642"},
	},
	{
		ID: "among-us", Name: "Among Us", Category: "派对",
		Rules: p(UDP, 22023), Ports: []string{"udp:22023"},
	},
	{
		ID: "cs2", Name: "CS2 / CS:GO", Category: "射击",
		Rules: append(span(UDP, 27015, 27020), p(TCP, 27015)...),
		Ports: []string{"udp:27015-27020", "tcp:27015"},
	},
	{
		ID: "l4d2", Name: "求生之路 2", Category: "射击",
		Rules: append(p(UDP, 27015), span(UDP, 27020, 27021)...),
		Ports: []string{"udp:27015,27020-27021"},
	},
	{
		ID: "tf2", Name: "军团要塞 2", Category: "射击",
		Rules: p(UDP, 27015), Ports: []string{"udp:27015"},
	},
	{
		ID: "gmod", Name: "Garry's Mod", Category: "沙盒",
		Rules: p(UDP, 27015), Ports: []string{"udp:27015"},
	},
	{
		ID: "valheim", Name: "英灵神殿 Valheim", Category: "生存",
		Rules: span(UDP, 2456, 2457), Ports: []string{"udp:2456-2457"},
	},
	{
		ID: "palworld", Name: "幻兽帕鲁 Palworld", Category: "生存",
		Rules: p(UDP, 8211), Ports: []string{"udp:8211"},
	},
	{
		ID: "ark", Name: "方舟：生存进化", Category: "生存",
		Rules: append(span(UDP, 7777, 7778), p(UDP, 27015)...),
		Ports: []string{"udp:7777-7778,27015"},
	},
	{
		ID: "rust", Name: "腐蚀 Rust", Category: "生存",
		Rules: p(UDP, 28015, 28016), Ports: []string{"udp:28015-28016"},
	},
	{
		ID: "factorio", Name: "异星工厂 Factorio", Category: "策略",
		Rules: p(UDP, 34197), Ports: []string{"udp:34197"},
	},
	{
		ID: "7dtd", Name: "七日杀 7 Days to Die", Category: "生存",
		Rules: append(span(UDP, 26900, 26903), span(TCP, 26900, 26903)...),
		Ports: []string{"udp:26900-26903", "tcp:26900-26903"},
	},
	{
		ID: "project-zomboid", Name: "僵尸毁灭工程", Category: "生存",
		Rules: span(UDP, 16261, 16262),
		Ports: []string{"udp:16261-16262"},
	},
	{
		ID: "openttd", Name: "OpenTTD", Category: "策略",
		Rules: append(p(TCP, 3979), p(UDP, 3979)...), Ports: []string{"tcp:3979", "udp:3979"},
	},
	{
		ID: "teeworlds", Name: "Teeworlds", Category: "动作",
		Rules: p(UDP, 8303), Ports: []string{"udp:8303"},
	},
	{
		ID: "warcraft3", Name: "魔兽争霸 III", Category: "策略",
		Rules: append(p(TCP, 6112), p(UDP, 6112)...), Ports: []string{"tcp:6112", "udp:6112"},
	},
	{
		ID: "satisfactory", Name: "幸福工厂 Satisfactory", Category: "模拟",
		Rules: append(p(TCP, 7777), p(UDP, 7777)...), Ports: []string{"tcp:7777", "udp:7777"},
	},
	{
		ID: "vintage-story", Name: "Vintage Story", Category: "生存",
		Rules: p(TCP, 42420), Ports: []string{"tcp:42420"},
	},
	{
		ID: "mindustry", Name: "Mindustry", Category: "策略",
		Rules: append(p(TCP, 6567), p(UDP, 6567)...), Ports: []string{"tcp:6567", "udp:6567"},
	},
	{
		ID: "dont-starve-together", Name: "饥荒联机版", Category: "生存",
		Rules: p(UDP, 10999), Ports: []string{"udp:10999"},
		Note: "若使用 Steam 内置联机（P2P），可能无需端口转发",
	},
	{
		ID: "custom", Name: "自定义端口", Category: "通用",
		Rules: nil, Ports: nil,
		Note: "填写任意 TCP / UDP 端口或范围，例如 tcp:8080,udp:7777-7778",
	},
}

// FindPreset 按 ID 查找预设。
func FindPreset(id string) (Preset, bool) {
	for _, preset := range Presets {
		if preset.ID == id {
			return preset, true
		}
	}
	return Preset{}, false
}

// Compose 组合预设与自定义端口，生成最终规则集。
func Compose(presetID, tcpSpec, udpSpec, discSpec, appName string) ([]Rule, []uint16, string, map[uint16][]string, error) {
	var rs []Rule
	var disc []uint16
	var mcTargets map[uint16][]string
	name := strings.TrimSpace(appName)

	if preset, ok := FindPreset(presetID); ok && presetID != "custom" {
		rs = append(rs, preset.Rules...)
		disc = append(disc, preset.Discovery...)
		mcTargets = preset.Multicast
		if name == "" {
			name = preset.Name
		}
	}
	if name == "" {
		name = "自定义联机"
	}

	tcp, err := Parse(tcpSpec, TCP)
	if err != nil {
		return nil, nil, "", nil, err
	}
	udp, err := Parse(udpSpec, UDP)
	if err != nil {
		return nil, nil, "", nil, err
	}
	rs = Dedup(append(append(rs, tcp...), udp...))

	extraDisc, err := ParseDiscovery(discSpec)
	if err != nil {
		return nil, nil, "", nil, err
	}
	all := make([]uint16, 0, len(disc)+len(extraDisc))
	all = append(all, disc...)
	all = append(all, extraDisc...)
	seen := map[uint16]bool{}
	out := make([]uint16, 0, len(all))
	for _, p := range all {
		if p == 0 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	disc = out

	if len(rs) == 0 {
		return nil, nil, "", nil, fmt.Errorf("请选择游戏预设，或至少填写一个 TCP / UDP 端口")
	}
	if len(rs) > MaxRules {
		return nil, nil, "", nil, fmt.Errorf("规则数量超过上限 %d", MaxRules)
	}
	return rs, disc, name, mcTargets, nil
}

// PresetIDs 返回排序后的预设 ID（便于测试/文档）。
func PresetIDs() []string {
	out := make([]string, 0, len(Presets))
	for _, preset := range Presets {
		out = append(out, preset.ID)
	}
	sort.Strings(out)
	return out
}

// Summary 返回人类可读的端口摘要。
func Summary(in []Rule) string {
	if len(in) == 0 {
		return "无"
	}
	parts := make([]string, 0, len(in))
	for _, r := range in {
		parts = append(parts, r.String())
	}
	return strings.Join(parts, ", ")
}

// PrimaryPort 返回主端口（优先 TCP），供界面展示。
func PrimaryPort(in []Rule) uint16 {
	for _, r := range in {
		if r.Proto == TCP {
			return r.Port
		}
	}
	if len(in) > 0 {
		return in[0].Port
	}
	return 0
}

// TargetsFor 返回发现端口对应的广播目标（自定义规则使用默认值）。
func TargetsFor(port uint16) []string {
	out := []string{fmt.Sprintf("255.255.255.255:%d", port)}
	if port == 4445 {
		out = append(out, "224.0.2.60:4445")
	}
	return out
}
