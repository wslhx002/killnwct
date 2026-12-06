// Package ticket 实现 LanLink 房间邀请码的编解码。
//
// 邀请码由「随机密钥 + 会话号 + 有效期 + 应用名 + 转发规则 + 发现端口 + 候选地址」
// 组成，使用 Base32 编码并按 6 个字符分组，适合复制粘贴与二维码。
//
// 建立连接需要两段码（无中转服务器时交换双方的 NAT 端点）：
//
//	房主 --Offer--> 加入者 --Answer--> 房主
package ticket

import (
	"crypto/rand"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/wslhx002/killnwct/internal/rules"
)

const (
	// Version 是当前邀请码格式版本。
	Version byte = 2
	// magic 是邀请码固定前缀。
	magic = "LNK"
	// MaxCandidates 限制候选地址数量。
	MaxCandidates = 32
	// DefaultTTL 是邀请码默认有效期。
	DefaultTTL = 10 * time.Minute
)

// Kind 区分 Offer 与 Answer。
type Kind byte

const (
	KindOffer  Kind = 0
	KindAnswer Kind = 1
)

func (k Kind) String() string {
	if k == KindAnswer {
		return "answer"
	}
	return "offer"
}

// Candidate 是一个可尝试连接的 UDP 候选地址。
type Candidate struct {
	IP   net.IP
	Port uint16
}

func (c Candidate) String() string {
	return net.JoinHostPort(c.IP.String(), strconv.Itoa(int(c.Port)))
}

// UDPAddr 返回 net.UDPAddr 形式。
func (c Candidate) UDPAddr() *net.UDPAddr {
	return &net.UDPAddr{IP: c.IP, Port: int(c.Port)}
}

// Ticket 是邀请码解析后的结构体。
type Ticket struct {
	Kind       Kind
	Session    [8]byte
	Secret     [16]byte
	Expiry     time.Time
	App        string
	Rules      []rules.Rule
	Discovery  []uint16
	MOTD       string
	Candidates []Candidate
}

// New 生成一张带随机密钥与会话号的新邀请码。
func New(kind Kind, ttl time.Duration) (*Ticket, error) {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	t := &Ticket{Kind: kind, Expiry: time.Now().Add(ttl)}
	if err := fillRandom(t.Session[:]); err != nil {
		return nil, err
	}
	if err := fillRandom(t.Secret[:]); err != nil {
		return nil, err
	}
	return t, nil
}

// Valid 判断邀请码是否在有效期内（允许 60 秒时钟漂移）。
func (t *Ticket) Valid() bool {
	return time.Now().Before(t.Expiry.Add(60 * time.Second))
}

// Remaining 返回剩余有效期。
func (t *Ticket) Remaining() time.Duration {
	return time.Until(t.Expiry)
}

func fillRandom(b []byte) error {
	_, err := rand.Read(b)
	return err
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// Encode 把邀请码编码为便于分享的字符串。
func (t *Ticket) Encode() string {
	buf := make([]byte, 0, 160)
	buf = append(buf, magic...)
	buf = append(buf, Version, byte(t.Kind))
	buf = append(buf, t.Session[:]...)
	buf = append(buf, t.Secret[:]...)

	var u32 [4]byte
	binary.BigEndian.PutUint32(u32[:], uint32(t.Expiry.Unix()))
	buf = append(buf, u32[:]...)

	app := []byte(t.App)
	if len(app) > 64 {
		app = app[:64]
	}
	buf = append(buf, byte(len(app)))
	buf = append(buf, app...)

	rs := rules.Dedup(t.Rules)
	if len(rs) > rules.MaxRules {
		rs = rs[:rules.MaxRules]
	}
	var u16 [2]byte
	buf = append(buf, byte(len(rs)))
	for _, r := range rs {
		proto := byte(rules.TCP)
		if r.Proto == rules.UDP {
			proto = byte(rules.UDP)
		}
		buf = append(buf, proto)
		binary.BigEndian.PutUint16(u16[:], r.Port)
		buf = append(buf, u16[:]...)
	}

	if len(t.Discovery) > rules.MaxRules {
		t.Discovery = t.Discovery[:rules.MaxRules]
	}
	buf = append(buf, byte(len(t.Discovery)))
	for _, p := range t.Discovery {
		binary.BigEndian.PutUint16(u16[:], p)
		buf = append(buf, u16[:]...)
	}

	motd := []byte(t.MOTD)
	if len(motd) > 200 {
		motd = motd[:200]
	}
	buf = append(buf, byte(len(motd)))
	buf = append(buf, motd...)

	cands := make([]Candidate, 0, len(t.Candidates))
	for _, c := range t.Candidates {
		if c.IP.To4() != nil || c.IP.To16() != nil {
			cands = append(cands, c)
		}
		if len(cands) == MaxCandidates {
			break
		}
	}
	buf = append(buf, byte(len(cands)))
	for _, c := range cands {
		if ip4 := c.IP.To4(); ip4 != nil {
			buf = append(buf, 4)
			buf = append(buf, ip4...)
		} else {
			buf = append(buf, 6)
			buf = append(buf, c.IP.To16()...)
		}
		binary.BigEndian.PutUint16(u16[:], c.Port)
		buf = append(buf, u16[:]...)
	}

	var crc [4]byte
	binary.BigEndian.PutUint32(crc[:], crc32.ChecksumIEEE(buf))
	buf = append(buf, crc[:]...)

	return group(b32.EncodeToString(buf))
}

// Decode 解析邀请码字符串。
func Decode(code string) (*Ticket, error) {
	clean := strings.ToUpper(code)
	var sb strings.Builder
	for _, r := range clean {
		switch {
		case r >= 'A' && r <= 'Z', r >= '2' && r <= '7':
			sb.WriteRune(r)
		}
	}
	raw, err := b32.DecodeString(sb.String())
	if err != nil {
		return nil, fmt.Errorf("邀请码格式错误: %w", err)
	}
	if len(raw) < len(magic)+2+8+16+4+1+1+1+1+4 {
		return nil, errors.New("邀请码内容不完整")
	}
	if string(raw[:len(magic)]) != magic {
		return nil, errors.New("这不是 LanLink 邀请码")
	}
	if raw[3] != Version {
		if raw[3] == 1 {
			return nil, errors.New("这是 v0.1 旧版邀请码，请双方升级到 v0.2.0 或更高版本")
		}
		return nil, fmt.Errorf("邀请码版本不支持: %d", raw[3])
	}

	body, sum := raw[:len(raw)-4], raw[len(raw)-4:]
	if binary.BigEndian.Uint32(sum) != crc32.ChecksumIEEE(body) {
		return nil, errors.New("邀请码校验失败，可能复制不完整")
	}

	t := &Ticket{Kind: Kind(body[4])}
	off := 5
	copy(t.Session[:], body[off:off+8])
	off += 8
	copy(t.Secret[:], body[off:off+16])
	off += 16
	t.Expiry = time.Unix(int64(binary.BigEndian.Uint32(body[off:off+4])), 0)
	off += 4

	appLen := int(body[off])
	off++
	if off+appLen > len(body) {
		return nil, errors.New("邀请码应用名段损坏")
	}
	t.App = string(body[off : off+appLen])
	off += appLen

	if off >= len(body) {
		return nil, errors.New("邀请码缺少规则段")
	}
	nRules := int(body[off])
	off++
	for i := 0; i < nRules; i++ {
		if off+3 > len(body) {
			return nil, errors.New("邀请码规则段损坏")
		}
		proto := rules.TCP
		if rules.Proto(body[off]) == rules.UDP {
			proto = rules.UDP
		}
		port := binary.BigEndian.Uint16(body[off+1 : off+3])
		off += 3
		t.Rules = append(t.Rules, rules.Rule{Proto: proto, Port: port})
	}

	if off >= len(body) {
		return nil, errors.New("邀请码缺少发现端口段")
	}
	nDisc := int(body[off])
	off++
	for i := 0; i < nDisc; i++ {
		if off+2 > len(body) {
			return nil, errors.New("邀请码发现端口损坏")
		}
		t.Discovery = append(t.Discovery, binary.BigEndian.Uint16(body[off:off+2]))
		off += 2
	}

	if off >= len(body) {
		return nil, errors.New("邀请码缺少 MOTD 段")
	}
	motdLen := int(body[off])
	off++
	if off+motdLen > len(body) {
		return nil, errors.New("邀请码 MOTD 段损坏")
	}
	t.MOTD = string(body[off : off+motdLen])
	off += motdLen

	if off >= len(body) {
		return nil, errors.New("邀请码缺少候选地址")
	}
	n := int(body[off])
	off++
	for i := 0; i < n; i++ {
		if off >= len(body) {
			return nil, errors.New("邀请码候选地址段损坏")
		}
		family := body[off]
		off++
		var ip net.IP
		switch family {
		case 4:
			if off+4 > len(body) {
				return nil, errors.New("IPv4 候选地址损坏")
			}
			ip = make(net.IP, 4)
			copy(ip, body[off:off+4])
			off += 4
		case 6:
			if off+16 > len(body) {
				return nil, errors.New("IPv6 候选地址损坏")
			}
			ip = make(net.IP, 16)
			copy(ip, body[off:off+16])
			off += 16
		default:
			return nil, fmt.Errorf("未知地址族: %d", family)
		}
		if off+2 > len(body) {
			return nil, errors.New("候选地址端口损坏")
		}
		port := binary.BigEndian.Uint16(body[off : off+2])
		off += 2
		t.Candidates = append(t.Candidates, Candidate{IP: ip, Port: port})
	}

	if !t.Valid() {
		return nil, errors.New("邀请码已过期，请让对方重新生成")
	}
	if len(t.Candidates) == 0 {
		return nil, errors.New("邀请码不包含可用地址")
	}
	if len(t.Rules) == 0 {
		return nil, errors.New("邀请码不包含任何转发规则")
	}
	return t, nil
}

// group 每 6 个字符插入一个 "-"。
func group(s string) string {
	var sb strings.Builder
	for i, r := range s {
		if i > 0 && i%6 == 0 {
			sb.WriteByte('-')
		}
		sb.WriteRune(r)
	}
	return sb.String()
}
