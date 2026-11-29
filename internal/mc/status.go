package mc

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Status 是 Minecraft 服务器的状态信息。
type Status struct {
	Version  string
	Protocol int
	Online   int
	Max      int
	MOTD     string
	Latency  time.Duration
}

var colorCode = regexp.MustCompile("§.")

// Probe 对 addr 做一次 Server List Ping，返回服务器信息。
func Probe(addr string, timeout time.Duration) (*Status, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))

	start := time.Now()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, _ := strconv.Atoi(portStr)

	var body []byte
	body = appendVarint(body, 0x00) // 包 ID：Handshake
	body = appendVarint(body, 767)  // 协议版本（仅作展示，服务端通常忽略）
	body = appendString(body, host) // 服务器地址
	body = binary.BigEndian.AppendUint16(body, uint16(port))
	body = appendVarint(body, 0x01) // 下一状态：Status
	if err := writePacket(conn, body); err != nil {
		return nil, err
	}
	if err := writePacket(conn, []byte{0x00}); err != nil { // Status Request
		return nil, err
	}

	length, err := readVarintFrom(conn)
	if err != nil {
		return nil, err
	}
	if length <= 0 || length > 4<<20 {
		return nil, fmt.Errorf("非法的状态响应长度: %d", length)
	}
	pkt := make([]byte, length)
	if _, err := io.ReadFull(conn, pkt); err != nil {
		return nil, err
	}
	r := bytes.NewReader(pkt)
	id, err := readVarint(r)
	if err != nil {
		return nil, err
	}
	if id != 0x00 {
		return nil, fmt.Errorf("非预期的包 ID: %d", id)
	}
	js, err := readString(r)
	if err != nil {
		return nil, err
	}

	var raw struct {
		Version struct {
			Name     string `json:"name"`
			Protocol int    `json:"protocol"`
		} `json:"version"`
		Players struct {
			Max    int `json:"max"`
			Online int `json:"online"`
		} `json:"players"`
		Description json.RawMessage `json:"description"`
	}
	if err := json.Unmarshal([]byte(js), &raw); err != nil {
		return nil, err
	}
	return &Status{
		Version:  raw.Version.Name,
		Protocol: raw.Version.Protocol,
		Online:   raw.Players.Online,
		Max:      raw.Players.Max,
		MOTD:     colorCode.ReplaceAllString(flattenText(raw.Description), ""),
		Latency:  time.Since(start),
	}, nil
}

func flattenText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var obj struct {
		Text  string            `json:"text"`
		Extra []json.RawMessage `json:"extra"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil {
		var sb strings.Builder
		sb.WriteString(obj.Text)
		for _, e := range obj.Extra {
			sb.WriteString(flattenText(e))
		}
		return sb.String()
	}
	return ""
}

func writePacket(w io.Writer, payload []byte) error {
	buf := appendVarint(nil, len(payload))
	buf = append(buf, payload...)
	_, err := w.Write(buf)
	return err
}

func appendVarint(b []byte, v int) []byte {
	u := uint32(v)
	for {
		if u&^0x7F == 0 {
			return append(b, byte(u))
		}
		b = append(b, byte(u&0x7F|0x80))
		u >>= 7
	}
}

func appendString(b []byte, s string) []byte {
	b = appendVarint(b, len(s))
	return append(b, s...)
}

func readVarintFrom(r io.Reader) (int, error) {
	br, ok := r.(io.ByteReader)
	if !ok {
		br = bufio.NewReader(r)
	}
	return readVarint(br)
}

func readVarint(r io.ByteReader) (int, error) {
	var result uint32
	for shift := uint(0); shift < 35; shift += 7 {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		result |= uint32(b&0x7F) << shift
		if b&0x80 == 0 {
			return int(int32(result)), nil
		}
	}
	return 0, errors.New("VarInt 过长")
}

func readString(r *bytes.Reader) (string, error) {
	n, err := readVarint(r)
	if err != nil {
		return "", err
	}
	if n < 0 || n > r.Len() {
		return "", errors.New("字符串长度非法")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}
