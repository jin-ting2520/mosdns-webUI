package ippref

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/managed-dns/controller/internal/mosdnsconfig"
	"github.com/managed-dns/controller/internal/rules"
)

const (
	KindCloudflare = "cloudflare"
	KindGitHub     = "github"

	sourceCloudflare = "ip-pref:cloudflare"
	sourceGitHub     = "ip-pref:github"

	configStateKey = "ip_pref_config"
	maxRunResults  = 2000
)

var (
	ErrInvalidKind = errors.New("invalid ip preference kind")
	ErrRunNotFound = errors.New("ip preference run not found")
	ErrRunActive   = errors.New("an ip preference run is already active for this kind")
)

// KindConfig is the user-tunable configuration of one acceleration profile.
type KindConfig struct {
	Enabled           bool     `json:"enabled"`
	IntervalSeconds   int      `json:"interval_seconds"`
	Domains           []string `json:"domains"`
	CIDRURLs          []string `json:"cidr_urls,omitempty"`
	DoHEndpoints      []string `json:"doh_endpoints,omitempty"`
	HostsURL          string   `json:"hosts_url,omitempty"`
	Port              int      `json:"port"`
	Concurrent        int      `json:"concurrent"`
	Attempts          int      `json:"attempts"`
	TCPTimeoutMS      int      `json:"tcp_timeout_ms"`
	TLSTimeoutMS      int      `json:"tls_timeout_ms"`
	DownloadTimeoutMS int      `json:"download_timeout_ms"`
	TestURL           string   `json:"test_url,omitempty"`
	TestHost          string   `json:"test_host,omitempty"`
	TestPath          string   `json:"test_path,omitempty"`
	DownloadBytes     int64    `json:"download_bytes"`
	DownloadCount     int      `json:"download_count"`
	TopN              int      `json:"top_n"`
	MaxLatencyMS      float64  `json:"max_latency_ms"`
	TTL               int      `json:"ttl"`
	Priority          int      `json:"priority"`
	Apply             bool     `json:"apply"`
	// ResolvedCIDRs is filled by a Cloudflare run and persisted with the run so
	// apply can build an ip_set without refetching Cloudflare ranges.
	ResolvedCIDRs []string `json:"resolved_cidrs,omitempty"`
}

type Config struct {
	Cloudflare KindConfig `json:"cloudflare"`
	GitHub     KindConfig `json:"github"`
}

func DefaultConfig() Config {
	return Config{
		Cloudflare: KindConfig{
			Enabled:           false,
			IntervalSeconds:   6 * 60 * 60,
			Domains:           []string{},
			CIDRURLs:          []string{defaultCloudflareV4URL, defaultCloudflareV6URL},
			Port:              443,
			Concurrent:        64,
			Attempts:          3,
			TCPTimeoutMS:      1000,
			TLSTimeoutMS:      2000,
			DownloadTimeoutMS: 15000,
			TestURL:           "https://speed.cloudflare.com/__down?bytes=8388608",
			TestHost:          "speed.cloudflare.com",
			TestPath:          "/__down?bytes=8388608",
			DownloadBytes:     8 << 20,
			DownloadCount:     16,
			TopN:              8,
			MaxLatencyMS:      300,
			TTL:               300,
			Priority:          100,
			Apply:             true,
		},
		GitHub: KindConfig{
			Enabled:           false,
			IntervalSeconds:   12 * 60 * 60,
			Domains:           append([]string(nil), defaultGitHubDomains...),
			DoHEndpoints:      append([]string(nil), defaultDoHEndpoints...),
			Port:              443,
			Concurrent:        16,
			Attempts:          2,
			TCPTimeoutMS:      1200,
			TLSTimeoutMS:      2500,
			DownloadTimeoutMS: 5000,
			DownloadBytes:     1 << 20,
			DownloadCount:     0,
			TopN:              2,
			MaxLatencyMS:      500,
			TTL:               300,
			Priority:          100,
			Apply:             true,
		},
	}
}

type Result struct {
	Rank         int     `json:"rank"`
	Domain       string  `json:"domain,omitempty"`
	IP           string  `json:"ip"`
	Family       int     `json:"family"`
	LatencyMS    float64 `json:"latency_ms"`
	Loss         float64 `json:"loss"`
	DownloadMbps float64 `json:"download_mbps,omitempty"`
	TLSOK        bool    `json:"tls_ok"`
	Error        string  `json:"error,omitempty"`
}

type Run struct {
	ID           int64      `json:"id"`
	Kind         string     `json:"kind"`
	Status       string     `json:"status"`
	StartedAtMS  int64      `json:"started_at_ms"`
	FinishedAtMS int64      `json:"finished_at_ms,omitempty"`
	Total        int        `json:"total"`
	Probed       int        `json:"probed"`
	Succeeded    int        `json:"succeeded"`
	Error        string     `json:"error,omitempty"`
	Config       KindConfig `json:"config"`
	Results      []Result   `json:"results,omitempty"`
}

type ApplyOutcome struct {
	Kind          string `json:"kind"`
	Applied       bool   `json:"applied"`
	ConfigVersion int64  `json:"config_version"`
	ConfigSHA256  string `json:"config_sha256"`
	ReloadMS      int64  `json:"reload_ms"`
	PluginCount   int    `json:"plugin_count"`
	RuleCount     int    `json:"rule_count"`
	Message       string `json:"message,omitempty"`
}

// AppliedState records which run was installed into the mosdns black_hole
// sequence for each kind.
type AppliedState struct {
	RunID       int64 `json:"run_id"`
	AppliedAtMS int64 `json:"applied_at_ms"`
}

type appliedConfig struct {
	Cloudflare *AppliedState `json:"cloudflare,omitempty"`
	GitHub     *AppliedState `json:"github,omitempty"`
}

// ConfigManager is the subset of mosdnsconfig.Service used to install the
// generated ip_set/black_hole plugin block into the managed mosdns config.
type ConfigManager interface {
	Snapshot(context.Context) (mosdnsconfig.Snapshot, error)
	Apply(context.Context, mosdnsconfig.ApplyInput, int64) (mosdnsconfig.ApplyResult, error)
}

type activeRun struct {
	mu  sync.Mutex
	run Run
}

type Service struct {
	db     *sql.DB
	rules  *rules.Service
	config ConfigManager
	logger *slog.Logger

	mu     sync.Mutex
	active map[string]*activeRun
}

func New(db *sql.DB, rulesService *rules.Service, configManager ConfigManager, logger *slog.Logger) *Service {
	return &Service{db: db, rules: rulesService, config: configManager, logger: logger, active: make(map[string]*activeRun)}
}

func (s *Service) Config(ctx context.Context) (Config, error) {
	cfg := DefaultConfig()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM system_state WHERE key=?`, configStateKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return cfg, nil
	}
	if err != nil {
		return Config{}, err
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return Config{}, fmt.Errorf("decode ip preference config: %w", err)
	}
	if err := normalizeConfig(&cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (s *Service) UpdateConfig(ctx context.Context, cfg Config, adminID int64) (Config, error) {
	if err := normalizeConfig(&cfg); err != nil {
		return Config{}, err
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return Config{}, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO system_state(key,value_json,updated_at_ms) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at_ms=excluded.updated_at_ms`, configStateKey, string(data), time.Now().UnixMilli()); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func normalizeConfig(cfg *Config) error {
	var normalize func(*KindConfig, string, bool) error
	normalize = func(profile *KindConfig, kind string, isCloudflare bool) error {
		if profile.IntervalSeconds != 0 && (profile.IntervalSeconds < 900 || profile.IntervalSeconds > 7*24*3600) {
			return fmt.Errorf("%s interval_seconds must be 0 or between 900 and 604800", kind)
		}
		if profile.Port == 0 {
			profile.Port = 443
		}
		if profile.Port < 1 || profile.Port > 65535 {
			return fmt.Errorf("%s port is invalid", kind)
		}
		if profile.Concurrent == 0 {
			if isCloudflare {
				profile.Concurrent = 64
			} else {
				profile.Concurrent = 16
			}
		}
		if profile.Concurrent < 0 || profile.Concurrent > 256 {
			return fmt.Errorf("%s concurrent must be within 1..256", kind)
		}
		if profile.Attempts <= 0 || profile.Attempts > 5 {
			profile.Attempts = 3
		}
		if profile.TCPTimeoutMS == 0 {
			profile.TCPTimeoutMS = 1000
		}
		if profile.TCPTimeoutMS < 100 || profile.TCPTimeoutMS > 10000 {
			return fmt.Errorf("%s tcp_timeout_ms must be within 100..10000", kind)
		}
		if profile.TLSTimeoutMS == 0 {
			profile.TLSTimeoutMS = 2000
		}
		if profile.TLSTimeoutMS < 100 || profile.TLSTimeoutMS > 10000 {
			return fmt.Errorf("%s tls_timeout_ms must be within 100..10000", kind)
		}
		if profile.DownloadTimeoutMS == 0 {
			profile.DownloadTimeoutMS = 15000
		}
		if profile.DownloadTimeoutMS < 100 || profile.DownloadTimeoutMS > 60000 {
			profile.DownloadTimeoutMS = 15000
		}
		if profile.DownloadBytes <= 0 || profile.DownloadBytes > 64<<20 {
			profile.DownloadBytes = 4 << 20
		}
		if profile.DownloadCount < 0 || profile.DownloadCount > 64 {
			profile.DownloadCount = 8
		}
		if profile.TopN <= 0 || profile.TopN > 32 {
			profile.TopN = 4
		}
		if profile.TTL < 1 || profile.TTL > 86400 {
			profile.TTL = 300
		}
		if profile.Priority < 0 || profile.Priority > 1000 {
			profile.Priority = 100
		}
		if profile.MaxLatencyMS <= 0 {
			profile.MaxLatencyMS = 500
		}
		domains := make([]string, 0, len(profile.Domains))
		seen := make(map[string]struct{}, len(profile.Domains))
		for _, domain := range profile.Domains {
			domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
			if domain == "" {
				continue
			}
			if !validDomainName(domain) {
				return fmt.Errorf("%s domain %q is invalid", kind, domain)
			}
			if _, dup := seen[domain]; dup {
				continue
			}
			seen[domain] = struct{}{}
			domains = append(domains, domain)
		}
		profile.Domains = domains
		if isCloudflare {
			urls := make([]string, 0, len(profile.CIDRURLs))
			for _, rawURL := range profile.CIDRURLs {
				if rawURL = strings.TrimSpace(rawURL); rawURL != "" {
					urls = append(urls, rawURL)
				}
			}
			if len(urls) == 0 {
				urls = []string{defaultCloudflareV4URL, defaultCloudflareV6URL}
			}
			profile.CIDRURLs = urls
			if rawURL := strings.TrimSpace(profile.TestURL); rawURL != "" {
				parsed, err := url.Parse(rawURL)
				if err != nil || strings.ToLower(parsed.Scheme) != "https" || parsed.Hostname() == "" {
					return fmt.Errorf("%s test_url must be a valid https URL", kind)
				}
				if parsed.User != nil {
					return fmt.Errorf("%s test_url must not contain credentials", kind)
				}
				if parsed.Fragment != "" {
					return fmt.Errorf("%s test_url must not contain a fragment", kind)
				}
				if port := parsed.Port(); port != "" {
					value, err := strconv.Atoi(port)
					if err != nil || value < 1 || value > 65535 {
						return fmt.Errorf("%s test_url port is invalid", kind)
					}
					profile.Port = value
				} else {
					profile.Port = 443
				}
				profile.TestHost = parsed.Hostname()
				profile.TestPath = parsed.RequestURI()
				if profile.TestPath == "" {
					profile.TestPath = "/"
				}
			} else {
				if strings.TrimSpace(profile.TestHost) == "" {
					profile.TestHost = "speed.cloudflare.com"
				}
				if strings.TrimSpace(profile.TestPath) == "" {
					profile.TestPath = "/__down?bytes=8388608"
				}
			}
			profile.TestHost = strings.TrimSpace(profile.TestHost)
			profile.TestPath = strings.TrimSpace(profile.TestPath)
			if !strings.HasPrefix(profile.TestPath, "/") {
				profile.TestPath = "/" + profile.TestPath
			}
			// 统一回写标准 URL，供前端回显并保持与 TestHost/TestPath 一致。
			host := profile.TestHost
			if profile.Port != 443 {
				host = net.JoinHostPort(host, strconv.Itoa(profile.Port))
			} else if strings.Contains(host, ":") {
				host = "[" + host + "]"
			}
			profile.TestURL = "https://" + host + profile.TestPath
		} else {
			endpoints := make([]string, 0, len(profile.DoHEndpoints))
			for _, endpoint := range profile.DoHEndpoints {
				if endpoint = strings.TrimSpace(endpoint); endpoint != "" {
					endpoints = append(endpoints, endpoint)
				}
			}
			if len(endpoints) == 0 {
				endpoints = append([]string(nil), defaultDoHEndpoints...)
			}
			profile.DoHEndpoints = endpoints
			if len(profile.Domains) == 0 {
				profile.Domains = append([]string(nil), defaultGitHubDomains...)
			}
		}
		return nil
	}
	if err := normalize(&cfg.Cloudflare, KindCloudflare, true); err != nil {
		return err
	}
	if err := normalize(&cfg.GitHub, KindGitHub, false); err != nil {
		return err
	}
	return nil
}

func validDomainName(domain string) bool {
	if len(domain) > 253 || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z') && !(char >= '0' && char <= '9') && char != '-' && char != '_' {
				return false
			}
		}
	}
	return true
}

func (s *Service) profile(kind string, cfg Config) (KindConfig, string, error) {
	switch kind {
	case KindCloudflare:
		return cfg.Cloudflare, sourceCloudflare, nil
	case KindGitHub:
		return cfg.GitHub, sourceGitHub, nil
	default:
		return KindConfig{}, "", ErrInvalidKind
	}
}

// Start begins a measurement run in the background and returns the running row.
func (s *Service) Start(ctx context.Context, kind string) (*Run, error) {
	cfg, err := s.Config(ctx)
	if err != nil {
		return nil, err
	}
	profile, _, err := s.profile(kind, cfg)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if existing, ok := s.active[kind]; ok {
		s.mu.Unlock()
		existing.mu.Lock()
		run := existing.run
		existing.mu.Unlock()
		return &run, ErrRunActive
	}
	now := time.Now().UnixMilli()
	configJSON, _ := json.Marshal(profile)
	result, err := s.db.ExecContext(ctx, `INSERT INTO ip_pref_runs(kind,status,started_at_ms,config_json) VALUES(?,?,?,?)`, kind, "running", now, string(configJSON))
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	runID, err := result.LastInsertId()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	run := Run{ID: runID, Kind: kind, Status: "running", StartedAtMS: now, Config: profile}
	active := &activeRun{run: run}
	s.active[kind] = active
	s.mu.Unlock()

	go s.execute(runID, kind, profile, active)
	return &run, nil
}

func (s *Service) execute(runID int64, kind string, profile KindConfig, active *activeRun) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	defer func() {
		s.mu.Lock()
		if s.active[kind] == active {
			delete(s.active, kind)
		}
		s.mu.Unlock()
	}()
	results, total, probed, err := s.measure(ctx, kind, profile, active)
	now := time.Now().UnixMilli()
	status := "succeeded"
	errorText := ""
	if err != nil {
		status = "failed"
		errorText = err.Error()
	}
	if len(results) == 0 && err == nil {
		status = "failed"
		errorText = "没有可用的测量结果"
	}
	active.mu.Lock()
	profile = active.run.Config
	active.mu.Unlock()
	if err := s.persistRun(context.Background(), runID, status, now, total, probed, len(results), errorText, results, profile); err != nil {
		s.logger.Error("persist ip preference run failed", "run_id", runID, "error", err)
	}
	active.mu.Lock()
	active.run.Status = status
	active.run.FinishedAtMS = now
	active.run.Total = total
	active.run.Probed = probed
	active.run.Succeeded = len(results)
	active.run.Error = errorText
	active.run.Results = results
	active.mu.Unlock()
	if status == "succeeded" && profile.Apply {
		go func() {
			applyCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			if _, applyErr := s.Apply(applyCtx, runID, 0, "auto", ""); applyErr != nil {
				s.logger.Error("auto apply ip preference failed", "run_id", runID, "error", applyErr)
			}
		}()
	}
}

func (s *Service) measure(ctx context.Context, kind string, profile KindConfig, active *activeRun) ([]Result, int, int, error) {
	if kind == KindCloudflare {
		return s.measureCloudflare(ctx, profile, active)
	}
	return s.measureGitHub(ctx, profile, active)
}

func (s *Service) bumpProgress(active *activeRun, probedDelta int, run *Run) {
	active.mu.Lock()
	defer active.mu.Unlock()
	active.run.Probed += probedDelta
	if run != nil {
		active.run.Total = run.Total
	}
}

func (s *Service) setTotal(active *activeRun, total int) {
	active.mu.Lock()
	active.run.Total = total
	active.mu.Unlock()
}

func (s *Service) measureCloudflare(ctx context.Context, profile KindConfig, active *activeRun) ([]Result, int, int, error) {
	client := newSafeHTTPClient(20 * time.Second)
	prefixes := make([]netip.Prefix, 0, 32)
	for _, rawURL := range profile.CIDRURLs {
		data, err := fetchLimited(ctx, client, rawURL, 256<<10)
		if err != nil {
			if len(prefixes) == 0 {
				return nil, 0, 0, fmt.Errorf("fetch Cloudflare ranges from %s: %w", rawURL, err)
			}
			continue
		}
		parsed, err := parseCIDRList(data)
		if err != nil {
			if len(prefixes) == 0 {
				return nil, 0, 0, fmt.Errorf("parse Cloudflare ranges from %s: %w", rawURL, err)
			}
			continue
		}
		prefixes = append(prefixes, parsed...)
	}
	if len(prefixes) == 0 {
		return nil, 0, 0, errors.New("no Cloudflare CIDR prefixes available")
	}
	resolved := make([]string, 0, len(prefixes))
	for _, prefix := range prefixes {
		resolved = append(resolved, prefix.String())
	}
	active.mu.Lock()
	active.run.Config.ResolvedCIDRs = resolved
	active.mu.Unlock()
	count := profile.Concurrent * 8
	if count < 200 {
		count = 200
	}
	if count > 4096 {
		count = 4096
	}
	candidates := sampleIPs(prefixes, count, time.Now().UnixNano())
	if len(candidates) == 0 {
		return nil, 0, 0, errors.New("could not sample Cloudflare candidate addresses")
	}
	total := len(candidates)
	s.setTotal(active, total)

	type probe struct {
		ip      string
		latency float64
		loss    float64
	}
	var mu sync.Mutex
	probes := make([]probe, 0, len(candidates))
	var wg sync.WaitGroup
	sem := make(chan struct{}, profile.Concurrent)
	probed := 0
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			latency, loss := tcpStats(ctx, ip, profile.Port, profile.Attempts, time.Duration(profile.TCPTimeoutMS)*time.Millisecond)
			<-sem
			mu.Lock()
			probed++
			if loss <= 0.5 && latency > 0 && latency <= profile.MaxLatencyMS {
				probes = append(probes, probe{ip: ip, latency: latency, loss: loss})
			}
			mu.Unlock()
			s.bumpProgress(active, 1, nil)
		}(candidate.String())
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, total, probed, ctx.Err()
	}
	if len(probes) == 0 {
		return nil, total, probed, errors.New("no Cloudflare address passed the latency/loss threshold")
	}
	sort.Slice(probes, func(i, j int) bool { return probes[i].latency < probes[j].latency })
	downloadCount := profile.DownloadCount
	if downloadCount <= 0 {
		downloadCount = profile.TopN
	}
	if downloadCount > len(probes) {
		downloadCount = len(probes)
	}
	results := make([]Result, 0, downloadCount)
	for _, item := range probes[:downloadCount] {
		result := Result{IP: item.ip, Family: 4, LatencyMS: item.latency, Loss: item.loss}
		if strings.Contains(item.ip, ":") {
			result.Family = 6
		}
		mbps, err := downloadStats(ctx, item.ip, profile.TestHost, profile.TestPath, profile.Port, profile.DownloadBytes, time.Duration(profile.DownloadTimeoutMS)*time.Millisecond)
		if err != nil {
			result.Error = err.Error()
		} else {
			result.DownloadMbps = mbps
		}
		results = append(results, result)
	}
	sort.SliceStable(results, func(i, j int) bool {
		if results[i].DownloadMbps != results[j].DownloadMbps {
			return results[i].DownloadMbps > results[j].DownloadMbps
		}
		return results[i].LatencyMS < results[j].LatencyMS
	})
	for index := range results {
		results[index].Rank = index + 1
	}
	if len(results) > maxRunResults {
		results = results[:maxRunResults]
	}
	return results, total, probed, nil
}

func (s *Service) measureGitHub(ctx context.Context, profile KindConfig, active *activeRun) ([]Result, int, int, error) {
	domains := profile.Domains
	if len(domains) == 0 {
		domains = append([]string(nil), defaultGitHubDomains...)
	}
	hostsIPs := map[string][]string{}
	if rawURL := strings.TrimSpace(profile.HostsURL); rawURL != "" {
		client := newSafeHTTPClient(20 * time.Second)
		data, err := fetchLimited(ctx, client, rawURL, 4<<20)
		if err != nil {
			return nil, 0, 0, fmt.Errorf("fetch hosts source: %w", err)
		}
		hostsIPs = parseHostsSource(data)
	}
	type candidate struct {
		domain string
		ip     string
		family int
	}
	candidates := make([]candidate, 0, len(domains)*4)
	seen := make(map[string]struct{}, len(domains)*8)
	var resolveErr error
	for _, domain := range domains {
		for _, family := range []int{4, 6} {
			addrs, err := resolveDomainDoH(ctx, profile.DoHEndpoints, domain, family)
			if err != nil {
				resolveErr = err
				continue
			}
			for _, addr := range addrs {
				key := domain + "\x00" + addr.String()
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				candidates = append(candidates, candidate{domain: domain, ip: addr.String(), family: family})
			}
		}
		for _, rawIP := range hostsIPs[domain] {
			addr, err := netip.ParseAddr(rawIP)
			if err != nil || !isPublicAddr(addr) {
				continue
			}
			family := 4
			if addr.Is6() && !addr.Is4In6() {
				family = 6
			}
			key := domain + "\x00" + addr.String()
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			candidates = append(candidates, candidate{domain: domain, ip: addr.String(), family: family})
		}
	}
	if len(candidates) == 0 {
		if resolveErr != nil {
			return nil, 0, 0, fmt.Errorf("could not resolve any GitHub domain: %w", resolveErr)
		}
		return nil, 0, 0, errors.New("no GitHub address candidates found")
	}
	total := len(candidates)
	s.setTotal(active, total)
	var mu sync.Mutex
	results := make([]Result, 0, len(candidates))
	var wg sync.WaitGroup
	sem := make(chan struct{}, profile.Concurrent)
	probed := 0
	for _, item := range candidates {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(item candidate) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			latency, loss := tcpStats(ctx, item.ip, profile.Port, profile.Attempts, time.Duration(profile.TCPTimeoutMS)*time.Millisecond)
			result := Result{IP: item.ip, Family: item.family, Domain: item.domain, LatencyMS: latency, Loss: loss}
			if loss > 0.5 || latency <= 0 || latency > profile.MaxLatencyMS {
				result.Error = "latency/loss threshold exceeded"
			} else {
				tlsLatency, err := tlsStats(ctx, item.ip, item.domain, profile.Port, time.Duration(profile.TLSTimeoutMS)*time.Millisecond)
				if err != nil {
					result.Error = err.Error()
				} else {
					result.TLSOK = true
					result.LatencyMS = tlsLatency
				}
			}
			<-sem
			mu.Lock()
			probed++
			results = append(results, result)
			mu.Unlock()
			s.bumpProgress(active, 1, nil)
		}(item)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, total, probed, ctx.Err()
	}
	usable := make([]Result, 0, len(results))
	for _, result := range results {
		if result.TLSOK && result.Error == "" {
			usable = append(usable, result)
		}
	}
	if len(usable) == 0 {
		return nil, total, probed, errors.New("no GitHub address passed TCP/TLS validation")
	}
	sort.SliceStable(usable, func(i, j int) bool {
		if usable[i].Domain != usable[j].Domain {
			return usable[i].Domain < usable[j].Domain
		}
		return usable[i].LatencyMS < usable[j].LatencyMS
	})
	for index := range usable {
		usable[index].Rank = index + 1
	}
	if len(usable) > maxRunResults {
		usable = usable[:maxRunResults]
	}
	return usable, total, probed, nil
}

func buildAnswerRules(kind string, profile KindConfig, selected []Result) []rules.Rule {
	type group struct {
		v4 []string
		v6 []string
	}
	grouped := make(map[string]*group)
	add := func(domain, ip string, family int) {
		domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
		if domain == "" || ip == "" {
			return
		}
		entry := grouped[domain]
		if entry == nil {
			entry = &group{}
			grouped[domain] = entry
		}
		if family == 4 {
			entry.v4 = append(entry.v4, ip)
		} else {
			entry.v6 = append(entry.v6, ip)
		}
	}
	for _, item := range selected {
		if item.Error != "" || item.IP == "" {
			continue
		}
		if kind == KindCloudflare {
			for _, domain := range profile.Domains {
				add(domain, item.IP, item.Family)
			}
			continue
		}
		add(item.Domain, item.IP, item.Family)
	}
	domains := make([]string, 0, len(grouped))
	for domain := range grouped {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	out := make([]rules.Rule, 0, len(domains))
	for _, domain := range domains {
		entry := grouped[domain]
		v4 := uniqueStrings(entry.v4)
		v6 := uniqueStrings(entry.v6)
		if len(v4) == 0 && len(v6) == 0 {
			continue
		}
		out = append(out, rules.Rule{
			Category:      "answer",
			Action:        "static",
			MatchType:     "full",
			Pattern:       domain,
			Priority:      profile.Priority,
			Comment:       "auto: ip-preference",
			Enabled:       true,
			IPv4Addresses: v4,
			IPv6Addresses: v6,
			TTL:           uint32(profile.TTL),
		})
	}
	return out
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if _, dup := seen[value]; dup {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func (s *Service) persistRun(ctx context.Context, runID int64, status string, finishedAt int64, total, probed, succeeded int, errorText string, results []Result, profile KindConfig) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM ip_pref_results WHERE run_id=?`, runID); err != nil {
		return err
	}
	for _, item := range results {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ip_pref_results(run_id,rank,domain,ip,family,latency_ms,loss,download_mbps,tls_ok,error) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			runID, item.Rank, item.Domain, item.IP, item.Family, item.LatencyMS, item.Loss, item.DownloadMbps, boolInt(item.TLSOK), item.Error); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE ip_pref_runs SET status=?,finished_at_ms=?,total=?,probed=?,succeeded=?,error=?,config_json=? WHERE id=?`, status, finishedAt, total, probed, succeeded, errorText, mustJSON(profile), runID); err != nil {
		return err
	}
	return tx.Commit()
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func mustJSON(value any) string {
	data, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func (s *Service) Run(ctx context.Context, id int64) (Run, error) {
	s.mu.Lock()
	for _, active := range s.active {
		active.mu.Lock()
		if active.run.ID == id {
			run := active.run
			active.mu.Unlock()
			s.mu.Unlock()
			return run, nil
		}
		active.mu.Unlock()
	}
	s.mu.Unlock()
	return s.loadRun(ctx, id)
}

func (s *Service) loadRun(ctx context.Context, id int64) (Run, error) {
	var run Run
	var configJSON string
	err := s.db.QueryRowContext(ctx, `SELECT id,kind,status,started_at_ms,COALESCE(finished_at_ms,0),total,probed,succeeded,error,config_json FROM ip_pref_runs WHERE id=?`, id).Scan(&run.ID, &run.Kind, &run.Status, &run.StartedAtMS, &run.FinishedAtMS, &run.Total, &run.Probed, &run.Succeeded, &run.Error, &configJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrRunNotFound
	}
	if err != nil {
		return Run{}, err
	}
	_ = json.Unmarshal([]byte(configJSON), &run.Config)
	rows, err := s.db.QueryContext(ctx, `SELECT rank,domain,ip,family,latency_ms,loss,download_mbps,tls_ok,error FROM ip_pref_results WHERE run_id=? ORDER BY rank,id`, id)
	if err != nil {
		return Run{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item Result
		var tlsOK int
		if err := rows.Scan(&item.Rank, &item.Domain, &item.IP, &item.Family, &item.LatencyMS, &item.Loss, &item.DownloadMbps, &tlsOK, &item.Error); err != nil {
			return Run{}, err
		}
		item.TLSOK = tlsOK == 1
		run.Results = append(run.Results, item)
	}
	return run, rows.Err()
}

func (s *Service) Runs(ctx context.Context, limit int) ([]Run, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,status,started_at_ms,COALESCE(finished_at_ms,0),total,probed,succeeded,error FROM ip_pref_runs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := make([]Run, 0)
	for rows.Next() {
		var run Run
		if err := rows.Scan(&run.ID, &run.Kind, &run.Status, &run.StartedAtMS, &run.FinishedAtMS, &run.Total, &run.Probed, &run.Succeeded, &run.Error); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// Export renders a run as CSV, hosts file or JSON.
func (s *Service) Export(ctx context.Context, id int64, format string) (string, string, error) {
	run, err := s.Run(ctx, id)
	if err != nil {
		return "", "", err
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "hosts":
		lines := make([]string, 0)
		for _, domain := range run.Config.Domains {
			for _, item := range run.Results {
				if item.Domain != "" && item.Domain != domain {
					continue
				}
				if item.IP == "" {
					continue
				}
				lines = append(lines, item.IP+" "+domain)
			}
		}
		if len(lines) == 0 {
			return "", "", errors.New("run has no result to export")
		}
		return strings.Join(lines, "\n") + "\n", "text/plain; charset=utf-8", nil
	case "json":
		data, err := json.MarshalIndent(run, "", "  ")
		return string(data), "application/json; charset=utf-8", err
	default:
		var builder strings.Builder
		writer := csv.NewWriter(&builder)
		_ = writer.Write([]string{"rank", "kind", "domain", "ip", "family", "latency_ms", "loss", "download_mbps", "tls_ok", "error"})
		for _, item := range run.Results {
			_ = writer.Write([]string{
				strconv.Itoa(item.Rank), run.Kind, item.Domain, item.IP, strconv.Itoa(item.Family),
				fmt.Sprintf("%.3f", item.LatencyMS), fmt.Sprintf("%.3f", item.Loss), fmt.Sprintf("%.3f", item.DownloadMbps),
				strconv.FormatBool(item.TLSOK), item.Error,
			})
		}
		writer.Flush()
		return builder.String(), "text/csv; charset=utf-8", writer.Error()
	}
}

// Apply installs the selected run as an ip_set + black_hole response rewrite in
// the managed mosdns config (the old answer-rule method is retired).
func (s *Service) Apply(ctx context.Context, runID, adminID int64, requestID, clientIP string) (ApplyOutcome, error) {
	if s.config == nil {
		return ApplyOutcome{}, errors.New("mosdns 配置管理接口不可用，无法安装 black_hole 规则")
	}
	run, err := s.Run(ctx, runID)
	if err != nil {
		return ApplyOutcome{}, err
	}
	if run.Status != "succeeded" {
		return ApplyOutcome{}, errors.New("只有成功的测速任务可以应用")
	}
	states, err := s.loadAppliedStates(ctx)
	if err != nil {
		return ApplyOutcome{}, err
	}
	states.set(run.Kind, AppliedState{RunID: runID, AppliedAtMS: time.Now().UnixMilli()})
	outcome, err := s.installAppliedStates(ctx, states, adminID)
	if err != nil {
		return ApplyOutcome{}, err
	}
	outcome.Kind = run.Kind
	outcome.Applied = true
	// Best-effort cleanup of answer rules created by the old apply method.
	if err := s.cleanupLegacyAnswerRules(ctx, adminID, requestID, clientIP); err != nil {
		s.logger.Warn("cleanup legacy ip preference answer rules failed", "error", err)
	}
	return outcome, nil
}

// Clear removes one kind from the black_hole block and re-applies the config.
func (s *Service) Clear(ctx context.Context, kind string, adminID int64) (ApplyOutcome, error) {
	if s.config == nil {
		return ApplyOutcome{}, errors.New("mosdns 配置管理接口不可用")
	}
	if kind != KindCloudflare && kind != KindGitHub {
		return ApplyOutcome{}, ErrInvalidKind
	}
	states, err := s.loadAppliedStates(ctx)
	if err != nil {
		return ApplyOutcome{}, err
	}
	states.clear(kind)
	outcome, err := s.installAppliedStates(ctx, states, adminID)
	if err != nil {
		return ApplyOutcome{}, err
	}
	outcome.Kind = kind
	return outcome, nil
}

func (s *Service) Applied(ctx context.Context) (map[string]AppliedState, error) {
	states, err := s.loadAppliedStates(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]AppliedState)
	if states.Cloudflare != nil {
		result[KindCloudflare] = *states.Cloudflare
	}
	if states.GitHub != nil {
		result[KindGitHub] = *states.GitHub
	}
	return result, nil
}

func (s *Service) installAppliedStates(ctx context.Context, states appliedConfig, adminID int64) (ApplyOutcome, error) {
	snapshot, err := s.config.Snapshot(ctx)
	if err != nil {
		return ApplyOutcome{}, err
	}
	cf, gh, err := s.buildPlans(ctx, states)
	if err != nil {
		return ApplyOutcome{}, err
	}
	content, ruleCount, err := buildManagedConfigContent(snapshot.Current.Content, cf, gh)
	if err != nil {
		return ApplyOutcome{}, err
	}
	result, err := s.config.Apply(ctx, mosdnsconfig.ApplyInput{Content: content, ExpectedSHA256: snapshot.Current.ConfigSHA256}, adminID)
	if err != nil {
		return ApplyOutcome{}, err
	}
	if err := s.saveAppliedStates(ctx, states); err != nil {
		return ApplyOutcome{}, err
	}
	return ApplyOutcome{
		ConfigVersion: result.Version.ID,
		ConfigSHA256:  result.Reload.ConfigSHA256,
		ReloadMS:      result.Reload.DurationMS,
		PluginCount:   result.Reload.PluginCount,
		RuleCount:     ruleCount,
	}, nil
}

func (s *Service) buildPlans(ctx context.Context, states appliedConfig) (*cfPlan, []ghPlan, error) {
	var cf *cfPlan
	gh := make([]ghPlan, 0)
	for kind, state := range map[string]*AppliedState{KindCloudflare: states.Cloudflare, KindGitHub: states.GitHub} {
		if state == nil {
			continue
		}
		run, err := s.loadRun(ctx, state.RunID)
		if err != nil {
			return nil, nil, err
		}
		selected := selectRunResults(run, run.Config)
		if len(selected) == 0 {
			return nil, nil, fmt.Errorf("%s 测速任务 #%d 没有可用结果", kind, state.RunID)
		}
		if kind == KindCloudflare {
			plan := &cfPlan{CIDRs: run.Config.ResolvedCIDRs}
			if len(plan.CIDRs) == 0 {
				return nil, nil, errors.New("Cloudflare 测速任务缺少 IP 段信息，请重新运行测速")
			}
			for _, item := range selected {
				if item.Family == 4 {
					plan.IPv4 = append(plan.IPv4, item.IP)
				} else {
					plan.IPv6 = append(plan.IPv6, item.IP)
				}
			}
			cf = plan
			continue
		}
		byDomain := make(map[string]*ghPlan)
		for _, item := range selected {
			if item.Domain == "" {
				continue
			}
			plan := byDomain[item.Domain]
			if plan == nil {
				plan = &ghPlan{Domain: item.Domain}
				byDomain[item.Domain] = plan
			}
			if item.Family == 4 {
				plan.IPv4 = append(plan.IPv4, item.IP)
			} else {
				plan.IPv6 = append(plan.IPv6, item.IP)
			}
		}
		domains := make([]string, 0, len(byDomain))
		for domain := range byDomain {
			domains = append(domains, domain)
		}
		sort.Strings(domains)
		for _, domain := range domains {
			gh = append(gh, *byDomain[domain])
		}
	}
	return cf, gh, nil
}

func selectRunResults(run Run, profile KindConfig) []Result {
	selected := make([]Result, 0)
	if profile.TopN <= 0 {
		profile.TopN = 4
	}
	if run.Kind == KindCloudflare {
		byFamily := map[int][]Result{}
		for _, item := range run.Results {
			if item.Error != "" || item.IP == "" {
				continue
			}
			byFamily[item.Family] = append(byFamily[item.Family], item)
		}
		for family := range byFamily {
			sort.SliceStable(byFamily[family], func(i, j int) bool {
				if byFamily[family][i].DownloadMbps != byFamily[family][j].DownloadMbps {
					return byFamily[family][i].DownloadMbps > byFamily[family][j].DownloadMbps
				}
				return byFamily[family][i].LatencyMS < byFamily[family][j].LatencyMS
			})
			limit := profile.TopN
			if limit > len(byFamily[family]) {
				limit = len(byFamily[family])
			}
			selected = append(selected, byFamily[family][:limit]...)
		}
		return selected
	}
	byDomain := make(map[string][]Result)
	for _, item := range run.Results {
		if item.Error != "" || !item.TLSOK || item.Domain == "" || item.IP == "" {
			continue
		}
		byDomain[item.Domain] = append(byDomain[item.Domain], item)
	}
	domains := make([]string, 0, len(byDomain))
	for domain := range byDomain {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	for _, domain := range domains {
		items := byDomain[domain]
		sort.SliceStable(items, func(i, j int) bool { return items[i].LatencyMS < items[j].LatencyMS })
		limit := profile.TopN
		if limit > len(items) {
			limit = len(items)
		}
		selected = append(selected, items[:limit]...)
	}
	return selected
}

func (s *Service) cleanupLegacyAnswerRules(ctx context.Context, adminID int64, requestID, clientIP string) error {
	var errs []error
	for _, source := range []string{sourceCloudflare, sourceGitHub} {
		if _, _, _, err := s.rules.ReplaceSourceRules(ctx, source, nil, adminID, requestID, clientIP); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (c *appliedConfig) set(kind string, state AppliedState) {
	if kind == KindGitHub {
		c.GitHub = &state
		return
	}
	c.Cloudflare = &state
}

func (c *appliedConfig) clear(kind string) {
	if kind == KindGitHub {
		c.GitHub = nil
		return
	}
	c.Cloudflare = nil
}

// StartScheduler periodically refreshes enabled profiles according to their
// interval. It returns when ctx is canceled.
func (s *Service) StartScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.scheduleDue()
			}
		}
	}()
}

func (s *Service) scheduleDue() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg, err := s.Config(ctx)
	if err != nil {
		return
	}
	for kind, profile := range map[string]KindConfig{KindCloudflare: cfg.Cloudflare, KindGitHub: cfg.GitHub} {
		if !profile.Enabled || profile.IntervalSeconds <= 0 {
			continue
		}
		var last int64
		_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(started_at_ms),0) FROM ip_pref_runs WHERE kind=?`, kind).Scan(&last)
		if time.Now().UnixMilli()-last < int64(profile.IntervalSeconds)*1000 {
			continue
		}
		if _, err := s.Start(ctx, kind); err != nil && !errors.Is(err, ErrRunActive) {
			s.logger.Warn("ip preference scheduled run failed", "kind", kind, "error", err)
		}
	}
}
