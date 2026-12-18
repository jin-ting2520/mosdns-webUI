package upstreamprobe

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/quic-go/quic-go"
	"github.com/quic-go/quic-go/http3"
)

const (
	h3ProbeTimeout      = 6 * time.Second
	h3ResolveTimeout    = 2500 * time.Millisecond
	h3CandidateTimeout  = 2 * time.Second
	h3MaxResponseBytes  = 64 * 1024
	h3ProbeQueryName    = "example.com."
	defaultBootstrapDNS = 53
)

// ProbeHTTP3 sends one RFC 8484 DoH query to an https:// upstream over HTTP/3
// (QUIC/UDP). The probe uses the same bootstrap DNS and address-family options
// as mosdns' dynamic upstream registry, and does not use SOCKS5 because mosdns'
// HTTP/3 transport is UDP based and bypasses SOCKS5 as well.
func ProbeHTTP3(ctx context.Context, rawAddr, bootstrap string, bootstrapVersion int) Result {
	rawAddr = strings.TrimSpace(rawAddr)
	if rawAddr == "" {
		return Result{Detail: "上游地址为空"}
	}
	if !strings.Contains(rawAddr, "://") {
		return Result{Detail: "该地址没有显式协议，默认是 udp；enable_http3 仅支持 https://（DoH）上游"}
	}
	parsed, err := url.Parse(rawAddr)
	if err != nil || parsed.Host == "" || parsed.Hostname() == "" {
		return Result{Detail: "无法解析上游地址：" + rawAddr}
	}
	protocol := strings.ToLower(parsed.Scheme)
	if protocol != "https" {
		return Result{Protocol: protocol, Detail: fmt.Sprintf("%s:// 不支持 enable_http3，仅 https://（DoH）支持 HTTP/3", protocol)}
	}
	host := parsed.Hostname()
	port := parsed.Port()
	if port == "" {
		port = "443"
	}
	if _, err := strconv.Atoi(port); err != nil {
		return Result{Protocol: protocol, Detail: "上游地址端口无效：" + port}
	}
	if bootstrapVersion == 0 {
		bootstrapVersion = 4
	}
	if bootstrapVersion != 4 && bootstrapVersion != 6 && bootstrapVersion != 46 {
		return Result{Protocol: protocol, Detail: "引导 DNS 解析地址族无效，仅支持 4、6 或 46"}
	}
	bootstrapAddr := ""
	if strings.TrimSpace(bootstrap) != "" {
		bootstrapAddr, err = normalizeProbeBootstrap(bootstrap)
		if err != nil {
			return Result{Protocol: protocol, Detail: "引导 DNS 配置无效：" + err.Error()}
		}
	}

	probeCtx, cancel := context.WithTimeout(ctx, h3ProbeTimeout)
	defer cancel()
	started := time.Now()

	resolveCtx, cancelResolve := context.WithTimeout(probeCtx, h3ResolveTimeout)
	addrs, err := resolveProbeHTTP3Addrs(resolveCtx, host, bootstrapAddr, bootstrapVersion)
	cancelResolve()
	if err != nil || len(addrs) == 0 {
		detail := "解析上游域名失败：" + errorDetail(err)
		if bootstrapAddr != "" {
			detail = "通过引导 DNS " + bootstrapAddr + " 解析 " + host + " 失败：" + errorDetail(err)
		}
		return Result{Protocol: protocol, Detail: detail}
	}

	query := new(dns.Msg)
	query.SetQuestion(h3ProbeQueryName, dns.TypeA)
	query.RecursionDesired = true
	query.Id = dns.Id()
	wire, err := query.Pack()
	if err != nil {
		return Result{Protocol: protocol, Detail: "构造探测查询失败：" + err.Error()}
	}
	queryValues := parsed.Query()
	queryValues.Set("dns", base64.RawURLEncoding.EncodeToString(wire))
	probeURL := *parsed
	probeURL.RawQuery = queryValues.Encode()

	transport := &http3.Transport{
		TLSClientConfig: &tls.Config{ServerName: host, MinVersion: tls.VersionTLS13},
		QUICConfig: &quic.Config{
			HandshakeIdleTimeout: h3CandidateTimeout,
			MaxIdleTimeout:       5 * time.Second,
		},
		Dial: func(dialCtx context.Context, _ string, dialTLS *tls.Config, dialQUIC *quic.Config) (*quic.Conn, error) {
			var lastErr error
			for _, addr := range addrs {
				attemptCtx, cancelAttempt := context.WithTimeout(dialCtx, h3CandidateTimeout)
				tlsConfig := dialTLS.Clone()
				if tlsConfig.ServerName == "" {
					tlsConfig.ServerName = host
				}
				conn, err := quic.DialAddr(attemptCtx, net.JoinHostPort(addr.String(), port), tlsConfig, dialQUIC)
				cancelAttempt()
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			if lastErr == nil {
				lastErr = errors.New("没有可用地址")
			}
			return nil, lastErr
		},
		MaxResponseHeaderBytes: 4096,
	}
	defer transport.Close()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL.String(), nil)
	if err != nil {
		return Result{Protocol: protocol, Detail: "构造 HTTP/3 探测请求失败：" + err.Error()}
	}
	req.Header.Set("Accept", "application/dns-message")
	req.Header.Set("User-Agent", "mosdns-manager-http3-probe/1")
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return Result{Protocol: protocol, Detail: "HTTP/3 探测失败：" + h3ErrorDetail(err)}
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, h3MaxResponseBytes))
	if readErr != nil {
		return Result{Protocol: protocol, Detail: "读取 HTTP/3 响应失败：" + readErr.Error()}
	}
	if resp.StatusCode != http.StatusOK {
		return Result{Protocol: protocol, Detail: fmt.Sprintf("HTTP/3 探测返回 HTTP %d（该地址可能不支持 DoH3）", resp.StatusCode)}
	}
	var answer dns.Msg
	if err := answer.Unpack(body); err != nil || !answer.Response || answer.Id != query.Id {
		detail := "收到 HTTP/3 响应，但不是有效的 RFC8484 DNS 应答"
		if err != nil {
			detail += "：" + err.Error()
		}
		return Result{Protocol: protocol, Detail: detail}
	}
	detail := "支持 HTTP/3（DoH3）"
	if answer.Rcode != dns.RcodeSuccess && answer.Rcode != dns.RcodeNameError {
		detail = fmt.Sprintf("支持 HTTP/3，但探测查询返回 %s", dns.RcodeToString[answer.Rcode])
	}
	return Result{Supported: true, Protocol: "h3", Detail: detail, RTTMS: time.Since(started).Milliseconds()}
}

func normalizeProbeBootstrap(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if addrPort, err := netip.ParseAddrPort(raw); err == nil && addrPort.Port() != 0 {
		return addrPort.String(), nil
	}
	if addr, err := netip.ParseAddr(raw); err == nil {
		return netip.AddrPortFrom(addr.Unmap(), defaultBootstrapDNS).String(), nil
	}
	return "", errors.New("必须是 IP 地址，可带端口（例如 223.5.5.5 或 [2400:3200::1]:53）")
}

func resolveProbeHTTP3Addrs(ctx context.Context, host, bootstrapAddr string, bootstrapVersion int) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	if bootstrapAddr == "" {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		addrs := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			addr, ok := netip.AddrFromSlice(ip.IP)
			if ok {
				addrs = append(addrs, addr.Unmap())
			}
		}
		sortProbeAddrs(addrs)
		return addrs, nil
	}
	qtypes := []uint16{dns.TypeA}
	if bootstrapVersion == 46 {
		qtypes = []uint16{dns.TypeA, dns.TypeAAAA}
	} else if bootstrapVersion == 6 {
		qtypes = []uint16{dns.TypeAAAA}
	}
	type lookupResult struct {
		index int
		addrs []netip.Addr
		err   error
	}
	results := make(chan lookupResult, len(qtypes))
	for index, qtype := range qtypes {
		go func(index int, qtype uint16) {
			msg := new(dns.Msg)
			msg.SetQuestion(dns.Fqdn(host), qtype)
			msg.RecursionDesired = true
			msg.Id = dns.Id()
			client := &dns.Client{Net: "udp", Timeout: 2 * time.Second}
			resp, _, err := client.ExchangeContext(ctx, msg, bootstrapAddr)
			if err != nil {
				results <- lookupResult{index: index, err: err}
				return
			}
			if resp.Rcode != dns.RcodeSuccess {
				results <- lookupResult{index: index, err: fmt.Errorf("bootstrap 返回 %s", dns.RcodeToString[resp.Rcode])}
				return
			}
			var addrs []netip.Addr
			for _, rr := range resp.Answer {
				switch value := rr.(type) {
				case *dns.A:
					if addr, ok := netip.AddrFromSlice(value.A); ok {
						addrs = append(addrs, addr.Unmap())
					}
				case *dns.AAAA:
					if addr, ok := netip.AddrFromSlice(value.AAAA); ok {
						addrs = append(addrs, addr.Unmap())
					}
				}
			}
			results <- lookupResult{index: index, addrs: addrs}
		}(index, qtype)
	}
	ordered := make([][]netip.Addr, len(qtypes))
	var errs []string
	for range qtypes {
		result := <-results
		ordered[result.index] = result.addrs
		if result.err != nil {
			errs = append(errs, result.err.Error())
		}
	}
	var addrs []netip.Addr
	seen := make(map[netip.Addr]struct{})
	for _, list := range ordered {
		for _, addr := range list {
			addr = addr.Unmap()
			if _, exists := seen[addr]; exists {
				continue
			}
			seen[addr] = struct{}{}
			addrs = append(addrs, addr)
		}
	}
	sortProbeAddrs(addrs)
	if len(addrs) == 0 {
		if len(errs) > 0 {
			return nil, errors.New(strings.Join(errs, "; "))
		}
		return nil, errors.New("没有 A/AAAA 记录")
	}
	return addrs, nil
}

func sortProbeAddrs(addrs []netip.Addr) {
	sort.SliceStable(addrs, func(i, j int) bool {
		return addrs[i].Is4() && !addrs[j].Is4()
	})
}

func h3ErrorDetail(err error) string {
	if err == nil {
		return "未知错误"
	}
	text := strings.ReplaceAll(err.Error(), "\n", " ")
	lower := strings.ToLower(text)
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded") {
		return "连接超时，上游可能未启用 HTTP/3 或 UDP 443 不可达（" + text + "）"
	}
	if len(text) > 300 {
		text = text[:300] + "..."
	}
	return text
}

func errorDetail(err error) string {
	if err == nil {
		return "没有可用地址"
	}
	return strings.ReplaceAll(err.Error(), "\n", " ")
}
