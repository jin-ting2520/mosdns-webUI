package ippref

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

const (
	defaultCloudflareV4URL = "https://www.cloudflare.com/ips-v4"
	defaultCloudflareV6URL = "https://www.cloudflare.com/ips-v6"
)

var defaultGitHubDomains = []string{
	"github.com",
	"api.github.com",
	"raw.githubusercontent.com",
	"objects.githubusercontent.com",
	"codeload.github.com",
	"gist.githubusercontent.com",
	"avatar.githubusercontent.com",
	"github.io",
}

var defaultDoHEndpoints = []string{
	"https://223.5.5.5/dns-query",
	"https://1.1.1.1/dns-query",
	"https://dns.google/dns-query",
}

// isPublicAddr rejects loopback/private/link-local/CGNAT/metadata targets so a
// user-configurable URL cannot turn the controller into an SSRF pivot.
func isPublicAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsPrivate() {
		return false
	}
	if addr.Is4() {
		octets := addr.As4()
		if octets[0] == 100 && octets[1]&0xC0 == 64 {
			return false
		}
	}
	return true
}

func safeDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("split address: %w", err)
	}
	if port != "80" && port != "443" {
		return nil, fmt.Errorf("port %s is not allowed", port)
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	var lastErr error
	for _, addr := range addresses {
		if !isPublicAddr(addr) {
			lastErr = fmt.Errorf("host %s resolves to a blocked address", host)
			continue
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("host %s has no usable address", host)
	}
	return nil, lastErr
}

func newSafeHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DialContext:            safeDialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("redirect limit exceeded")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("unsupported redirect scheme")
			}
			if req.URL.User != nil {
				return errors.New("redirect must not contain credentials")
			}
			return nil
		},
	}
}

func fetchLimited(ctx context.Context, client *http.Client, rawURL string, maxBytes int64) ([]byte, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("URL must be an HTTP(S) URL without credentials")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "mosdns-webui-ippref/1.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds %d bytes", maxBytes)
	}
	return data, nil
}

// parseCIDRList parses a Cloudflare ips-v4/ips-v6 style list.
func parseCIDRList(data []byte) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0, 64)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if prefix, err := netip.ParsePrefix(line); err == nil {
			prefixes = append(prefixes, prefix.Masked())
			continue
		}
		if addr, err := netip.ParseAddr(line); err == nil && isPublicAddr(addr) {
			prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
		}
	}
	if len(prefixes) == 0 {
		return nil, errors.New("no usable CIDR prefixes")
	}
	return prefixes, nil
}

// sampleIPs picks up to count random addresses inside prefixes.
func sampleIPs(prefixes []netip.Prefix, count int, seed int64) []netip.Addr {
	if count <= 0 || len(prefixes) == 0 {
		return nil
	}
	rng := rand.New(rand.NewSource(seed))
	seen := make(map[netip.Addr]struct{}, count)
	out := make([]netip.Addr, 0, count)
	for attempt := 0; attempt < count*8 && len(out) < count; attempt++ {
		prefix := prefixes[attempt%len(prefixes)]
		addr := prefix.Addr()
		bitLen := addr.BitLen()
		if prefix.Bits() >= bitLen {
			if _, dup := seen[addr]; !dup {
				seen[addr] = struct{}{}
				out = append(out, addr)
			}
			continue
		}
		var bytes []byte
		if addr.Is4() {
			v := addr.As4()
			bytes = append([]byte(nil), v[:]...)
		} else {
			v := addr.As16()
			bytes = append([]byte(nil), v[:]...)
		}
		for bit := prefix.Bits(); bit < bitLen; bit++ {
			byteIndex := bit / 8
			mask := byte(1 << uint(7-bit%8))
			if rng.Intn(2) == 1 {
				bytes[byteIndex] |= mask
			} else {
				bytes[byteIndex] &^= mask
			}
		}
		var sampled netip.Addr
		if addr.Is4() {
			var v [4]byte
			copy(v[:], bytes)
			sampled = netip.AddrFrom4(v)
		} else {
			var v [16]byte
			copy(v[:], bytes)
			sampled = netip.AddrFrom16(v)
		}
		if _, dup := seen[sampled]; dup {
			continue
		}
		seen[sampled] = struct{}{}
		out = append(out, sampled)
	}
	return out
}

type dohResponse struct {
	Answer []struct {
		Name string `json:"name"`
		Type int    `json:"type"`
		Data string `json:"data"`
	} `json:"Answer"`
}

func resolveDomainDoH(ctx context.Context, endpoints []string, domain string, family int) ([]netip.Addr, error) {
	client := newSafeHTTPClient(8 * time.Second)
	var lastErr error
	qtype := "A"
	if family == 6 {
		qtype = "AAAA"
	}
	for _, endpoint := range endpoints {
		parsed, err := url.Parse(endpoint)
		if err != nil {
			continue
		}
		query := parsed.Query()
		query.Set("name", domain)
		query.Set("type", qtype)
		parsed.RawQuery = query.Encode()
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
		if err != nil {
			continue
		}
		request.Header.Set("Accept", "application/dns-json")
		response, err := client.Do(request)
		if err != nil {
			lastErr = err
			continue
		}
		var payload dohResponse
		decodeErr := json.NewDecoder(io.LimitReader(response.Body, 256<<10)).Decode(&payload)
		response.Body.Close()
		if decodeErr != nil {
			lastErr = decodeErr
			continue
		}
		addrs := make([]netip.Addr, 0, len(payload.Answer))
		for _, answer := range payload.Answer {
			addr, parseErr := netip.ParseAddr(strings.TrimSpace(answer.Data))
			if parseErr != nil || !isPublicAddr(addr) {
				continue
			}
			if family == 4 && !addr.Is4() {
				continue
			}
			if family == 6 && (addr.Is4() || addr.Is4In6()) {
				continue
			}
			addrs = append(addrs, addr)
		}
		if len(addrs) > 0 {
			return addrs, nil
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no %s records for %s", qtype, domain)
	}
	return nil, lastErr
}

// parseHostsSource parses a classic hosts file ("IP domain [domain...]").
func parseHostsSource(data []byte) map[string][]string {
	result := make(map[string][]string)
	for _, line := range strings.Split(string(data), "\n") {
		if index := strings.IndexByte(line, '#'); index >= 0 {
			line = line[:index]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		ip := strings.TrimSpace(fields[0])
		if _, err := netip.ParseAddr(ip); err != nil {
			continue
		}
		for _, domain := range fields[1:] {
			domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
			if domain == "" || strings.ContainsAny(domain, "/:") {
				continue
			}
			result[domain] = append(result[domain], ip)
		}
	}
	return result
}
