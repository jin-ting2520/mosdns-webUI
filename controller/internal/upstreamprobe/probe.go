// Package upstreamprobe checks whether a DNS upstream supports RFC 7766 query
// pipelining before the UI enables mosdns' enable_pipeline option.
package upstreamprobe

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/url"
	"strings"
	"time"
)

type Result struct {
	Supported bool   `json:"supported"`
	Protocol  string `json:"protocol"`
	Detail    string `json:"detail"`
	RTTMS     int64  `json:"rtt_ms,omitempty"`
}

// Probe dials a tcp:// or tls:// upstream, sends two DNS queries on one
// connection before reading, and reports success only if both responses come
// back on the same connection.
func Probe(ctx context.Context, rawAddr string) Result {
	rawAddr = strings.TrimSpace(rawAddr)
	if rawAddr == "" {
		return Result{Detail: "上游地址为空"}
	}
	if !strings.Contains(rawAddr, "://") {
		return Result{Detail: "该地址没有显式协议，默认是 udp；enable_pipeline 仅支持 tcp:// 或 tls:// 上游"}
	}
	parsed, err := url.Parse(rawAddr)
	if err != nil || parsed.Host == "" {
		return Result{Detail: "无法解析上游地址：" + rawAddr}
	}
	protocol := strings.ToLower(parsed.Scheme)
	if protocol != "tcp" && protocol != "tls" {
		return Result{Protocol: protocol, Detail: fmt.Sprintf("%s:// 不支持 enable_pipeline，仅 tcp:// 与 tls:// 支持", protocol)}
	}
	host := parsed.Hostname()
	port := parsed.Port()
	if port == "" {
		if protocol == "tls" {
			port = "853"
		} else {
			port = "53"
		}
	}
	if net.ParseIP(host) == nil && strings.Contains(host, ":") {
		return Result{Protocol: protocol, Detail: "上游地址格式无效"}
	}
	address := net.JoinHostPort(host, port)
	timeout := 6 * time.Second
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := &net.Dialer{}
	started := time.Now()
	rawConn, err := dialer.DialContext(probeCtx, "tcp", address)
	if err != nil {
		return Result{Protocol: protocol, Detail: "连接失败：" + err.Error()}
	}
	defer rawConn.Close()
	conn := rawConn
	if protocol == "tls" {
		tlsConn := tls.Client(rawConn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(probeCtx); err != nil {
			return Result{Protocol: protocol, Detail: "TLS 握手失败：" + err.Error()}
		}
		conn = tlsConn
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))

	ids := [2]uint16{uint16(rand.Intn(1<<16)), uint16(rand.Intn(1<<16))}
	for ids[1] == ids[0] {
		ids[1] = uint16(rand.Intn(1 << 16))
	}
	names := [2]string{randomProbeName(), randomProbeName()}
	packets := [2][]byte{buildQuery(ids[0], names[0]), buildQuery(ids[1], names[1])}
	// Send both queries before reading any response: this is the property the
	// pipeline transport depends on.
	var writeBuf []byte
	for _, packet := range packets {
		framed := make([]byte, 2+len(packet))
		binary.BigEndian.PutUint16(framed, uint16(len(packet)))
		copy(framed[2:], packet)
		writeBuf = append(writeBuf, framed...)
	}
	if _, err := conn.Write(writeBuf); err != nil {
		return Result{Protocol: protocol, Detail: "写入探测查询失败：" + err.Error()}
	}
	seen := make(map[uint16]bool, 2)
	outOfOrder := false
	var rtt time.Duration
	for index := 0; index < 2; index++ {
		response, err := readTCPMessage(conn)
		if err != nil {
			return Result{Protocol: protocol, Detail: fmt.Sprintf("只收到 %d/2 个响应：%v", index, err)}
		}
		if len(response) < 12 {
			return Result{Protocol: protocol, Detail: "响应报文过短"}
		}
		id := binary.BigEndian.Uint16(response[0:2])
		if id != ids[0] && id != ids[1] {
			return Result{Protocol: protocol, Detail: "响应 ID 与探测查询不匹配"}
		}
		if index == 0 && rtt == 0 {
			rtt = time.Since(started)
		}
		if id != ids[index] {
			outOfOrder = true
		}
		seen[id] = true
	}
	if len(seen) != 2 {
		return Result{Protocol: protocol, Detail: "两个探测响应没有全部返回"}
	}
	detail := "支持同一连接上的多个 DNS 查询"
	if outOfOrder {
		detail = "支持 RFC7766 查询管线（收到乱序响应）"
	}
	return Result{Supported: true, Protocol: protocol, Detail: detail, RTTMS: rtt.Milliseconds()}
}

func randomProbeName() string {
	return fmt.Sprintf("probe-%08x-%08x.pipeline-probe.invalid.", rand.Uint32(), rand.Uint32())
}

func buildQuery(id uint16, name string) []byte {
	packet := make([]byte, 12)
	binary.BigEndian.PutUint16(packet[0:2], id)
	binary.BigEndian.PutUint16(packet[2:4], 0x0100) // RD
	binary.BigEndian.PutUint16(packet[4:6], 1)      // QDCOUNT
	for _, label := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		packet = append(packet, byte(len(label)))
		packet = append(packet, []byte(label)...)
	}
	packet = append(packet, 0)
	packet = append(packet, 0, 2) // NS
	packet = append(packet, 0, 1) // IN
	return packet
}

func readTCPMessage(conn net.Conn) ([]byte, error) {
	var length [2]byte
	if _, err := readFull(conn, length[:]); err != nil {
		return nil, err
	}
	size := int(binary.BigEndian.Uint16(length[:]))
	if size < 12 || size > 65535 {
		return nil, errors.New("invalid DNS message length")
	}
	message := make([]byte, size)
	if _, err := readFull(conn, message); err != nil {
		return nil, err
	}
	return message, nil
}

func readFull(conn net.Conn, buffer []byte) (int, error) {
	total := 0
	for total < len(buffer) {
		n, err := conn.Read(buffer[total:])
		total += n
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

