package upstreamprobe

import (
	"context"
	"strings"
	"testing"
)

func TestProbeHTTP3RejectsUnsupportedAddresses(t *testing.T) {
	cases := []struct {
		name       string
		addr       string
		bootstrap  string
		bootstrapV int
		wantDetail string
	}{
		{name: "empty", addr: "", wantDetail: "为空"},
		{name: "no scheme", addr: "1.1.1.1", wantDetail: "https://"},
		{name: "tcp", addr: "tcp://1.1.1.1:53", wantDetail: "https"},
		{name: "tls", addr: "tls://dns.example:853", wantDetail: "https"},
		{name: "udp", addr: "udp://1.1.1.1:53", wantDetail: "https"},
		{name: "quic", addr: "quic://dns.example:853", wantDetail: "https"},
		{name: "bad url", addr: "https://", wantDetail: "无法解析"},
		{name: "invalid bootstrap", addr: "https://dns.example/dns-query", bootstrap: "dns.example", wantDetail: "引导 DNS"},
		{name: "invalid bootstrap version", addr: "https://dns.example/dns-query", bootstrapV: 5, wantDetail: "地址族"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := ProbeHTTP3(context.Background(), tc.addr, tc.bootstrap, tc.bootstrapV)
			if result.Supported {
				t.Fatalf("address %q should not support HTTP/3: %+v", tc.addr, result)
			}
			if !strings.Contains(result.Detail, tc.wantDetail) {
				t.Fatalf("detail %q does not contain %q", result.Detail, tc.wantDetail)
			}
		})
	}
}

func TestNormalizeProbeBootstrap(t *testing.T) {
	valid := map[string]string{
		"223.5.5.5":         "223.5.5.5:53",
		"223.5.5.5:5353":    "223.5.5.5:5353",
		"[2400:3200::1]:53": "[2400:3200::1]:53",
		"2400:3200::1":      "[2400:3200::1]:53",
	}
	for input, want := range valid {
		got, err := normalizeProbeBootstrap(input)
		if err != nil || got != want {
			t.Fatalf("normalize %q = %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"dns.example", "https://223.5.5.5", "223.5.5.5:0", "223.5.5.5:65536"} {
		if _, err := normalizeProbeBootstrap(input); err == nil {
			t.Fatalf("invalid bootstrap %q accepted", input)
		}
	}
}
