// Package ippref measures and selects "preferred IP" candidates for Cloudflare
// CDN acceleration and GitHub hosts optimization. The measurement algorithms are
// an independent implementation inspired by public speed-test tooling; no GPL
// project code is copied (CloudflareSpeedTest is GPL-3.0, GitHub520 has no
// license, so only the approach is reused and data sources are user-configurable).
package ippref

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"
)

// tcpStats returns average TCP connect latency and packet loss.
func tcpStats(ctx context.Context, ip string, port, attempts int, timeout time.Duration) (latencyMS float64, loss float64) {
	if attempts <= 0 {
		attempts = 3
	}
	success := 0
	var total time.Duration
	for i := 0; i < attempts; i++ {
		if ctx.Err() != nil {
			break
		}
		dialer := net.Dialer{Timeout: timeout}
		started := time.Now()
		conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(port)))
		if err == nil {
			total += time.Since(started)
			success++
			_ = conn.Close()
		}
	}
	loss = 1 - float64(success)/float64(attempts)
	if success > 0 {
		latencyMS = float64((total / time.Duration(success)).Microseconds()) / 1000
	}
	return latencyMS, loss
}

// tlsStats performs a TLS handshake with SNI=domain pinned to ip and validates
// the certificate chain (so only IPs that actually serve the domain are kept).
func tlsStats(ctx context.Context, ip, domain string, port int, timeout time.Duration) (latencyMS float64, err error) {
	address := net.JoinHostPort(ip, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: timeout}
	started := time.Now()
	raw, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return 0, fmt.Errorf("connect: %w", err)
	}
	defer raw.Close()
	conn := tls.Client(raw, &tls.Config{ServerName: domain, MinVersion: tls.VersionTLS12})
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}
	if err := conn.HandshakeContext(ctx); err != nil {
		return 0, fmt.Errorf("tls handshake: %w", err)
	}
	latencyMS = float64(time.Since(started).Microseconds()) / 1000
	return latencyMS, nil
}

// downloadStats measures HTTP(S) download throughput while pinning the TCP
// connection to ip and using SNI/Host = serverName.
func downloadStats(ctx context.Context, ip, serverName, path string, port int, bytes int64, timeout time.Duration) (mbps float64, err error) {
	address := net.JoinHostPort(ip, strconv.Itoa(port))
	dialer := &net.Dialer{Timeout: timeout}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", address)
		},
		TLSClientConfig:       &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12},
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: timeout,
	}
	defer transport.CloseIdleConnections()
	// 用 context 控制整个下载预算，而不是 http.Client.Timeout。
	// 慢速链路（例如当前网络到 Cloudflare 仅约 20-30 KB/s）通常能很快收到
	// 响应头，但在超时前读不完 8 MiB 请求体；此时已有字节足以计算吞吐量，
	// 不应把整个候选 IP 判为失败。
	downloadCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{Transport: transport}
	request, err := http.NewRequestWithContext(downloadCtx, http.MethodGet, "https://"+serverName+path, nil)
	if err != nil {
		return 0, err
	}
	request.Host = serverName
	request.Header.Set("Accept-Encoding", "identity")
	request.Header.Set("User-Agent", "mosdns-webui-ippref/1.0")
	started := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return 0, fmt.Errorf("download: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return 0, fmt.Errorf("download: HTTP %s", response.Status)
	}
	limit := bytes
	if limit <= 0 {
		limit = 1 << 20
	}
	written, readErr := io.Copy(io.Discard, io.LimitReader(response.Body, limit))
	elapsed := time.Since(started)
	if readErr != nil {
		if ctx.Err() != nil {
			return 0, fmt.Errorf("read download body: %w", readErr)
		}
		if written == 0 {
			return 0, fmt.Errorf("read download body: %w", readErr)
		}
	}
	if elapsed <= 0 || written <= 0 {
		return 0, fmt.Errorf("download returned no data")
	}
	// 若在下载预算内读到部分数据（readErr 为 context deadline），按实际
	// 已读字节和实际耗时估算吞吐量；完整下载时则不受影响。
	mbps = float64(written*8) / 1e6 / elapsed.Seconds()
	return mbps, nil
}
