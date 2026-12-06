package app

import "encoding/binary"

const (
	// 数据报类型。
	dgUDP       byte = 1
	dgDiscovery byte = 2

	dgHeaderLen = 8
	// 单条 QUIC 数据报的安全上限（留出 QUIC / UDP 头空间）。
	maxDatagramPacket = 1150

	tcpHeaderLen = 3
)

// encodeDatagram 把 UDP 负载封装成隧道数据报。
// 布局: [type:1][port:2][flow:4][flags:1][payload]
func encodeDatagram(typ byte, port uint16, flow uint32, payload []byte) []byte {
	out := make([]byte, dgHeaderLen+len(payload))
	out[0] = typ
	binary.BigEndian.PutUint16(out[1:3], port)
	binary.BigEndian.PutUint32(out[3:7], flow)
	out[7] = 0
	copy(out[dgHeaderLen:], payload)
	return out
}

func decodeDatagram(b []byte) (typ byte, port uint16, flow uint32, payload []byte, ok bool) {
	if len(b) < dgHeaderLen {
		return 0, 0, 0, nil, false
	}
	typ = b[0]
	if typ != dgUDP && typ != dgDiscovery {
		return 0, 0, 0, nil, false
	}
	port = binary.BigEndian.Uint16(b[1:3])
	flow = binary.BigEndian.Uint32(b[3:7])
	return typ, port, flow, b[dgHeaderLen:], true
}

// tcpHeader 是 TCP 流开头的目标端口声明。
func tcpHeader(port uint16) []byte {
	out := make([]byte, tcpHeaderLen)
	out[0] = 'T'
	binary.BigEndian.PutUint16(out[1:3], port)
	return out
}

func parseTCPHeader(b []byte) (uint16, bool) {
	if len(b) < tcpHeaderLen || b[0] != 'T' {
		return 0, false
	}
	return binary.BigEndian.Uint16(b[1:3]), true
}
