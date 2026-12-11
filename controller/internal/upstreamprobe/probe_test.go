package upstreamprobe

import (
	"context"
	"strings"
	"testing"
)

func TestProbeRejectsUnsupportedProtocols(t *testing.T) {
	for _, addr := range []string{
		"https://dns.example/dns-query",
		"udp://1.1.1.1:53",
		"quic://dns.example:853",
		"1.1.1.1",
	} {
		result := Probe(context.Background(), addr)
		if result.Supported {
			t.Fatalf("%s should not support enable_pipeline", addr)
		}
		if result.Detail == "" {
			t.Fatalf("%s has empty detail", addr)
		}
	}
}

func TestProbeInvalidAddress(t *testing.T) {
	result := Probe(context.Background(), "://bad")
	if result.Supported || !strings.Contains(result.Detail, "无法解析") {
		t.Fatalf("invalid address result = %+v", result)
	}
}

func TestBuildQueryWireFormat(t *testing.T) {
	packet := buildQuery(0x1234, "probe.example.")
	if len(packet) < 12 || packet[0] != 0x12 || packet[1] != 0x34 {
		t.Fatalf("bad header: %x", packet[:12])
	}
	if packet[12] != 5 || string(packet[13:18]) != "probe" {
		t.Fatalf("bad qname encoding: %x", packet[12:])
	}
	if packet[len(packet)-4] != 0 || packet[len(packet)-3] != 2 || packet[len(packet)-2] != 0 || packet[len(packet)-1] != 1 {
		t.Fatalf("bad qtype/qclass: %x", packet[len(packet)-4:])
	}
}
