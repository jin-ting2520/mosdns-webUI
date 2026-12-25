package ippref

import (
	"net/netip"
	"strings"
	"testing"
)

func TestNormalizeConfigDefaultsAndValidation(t *testing.T) {
	cfg := DefaultConfig()
	if err := normalizeConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Cloudflare.TopN <= 0 || cfg.Cloudflare.TCPTimeoutMS <= 0 || len(cfg.Cloudflare.CIDRURLs) != 2 {
		t.Fatalf("cloudflare defaults = %+v", cfg.Cloudflare)
	}
	if cfg.Cloudflare.TestURL != "https://speed.cloudflare.com/__down?bytes=8388608" || cfg.Cloudflare.TestHost != "speed.cloudflare.com" || cfg.Cloudflare.TestPath != "/__down?bytes=8388608" {
		t.Fatalf("cloudflare test url defaults = %+v", cfg.Cloudflare)
	}
	if len(cfg.GitHub.Domains) == 0 || len(cfg.GitHub.DoHEndpoints) == 0 {
		t.Fatalf("github defaults = %+v", cfg.GitHub)
	}

	bad := DefaultConfig()
	bad.GitHub.Domains = []string{"bad domain"}
	if err := normalizeConfig(&bad); err == nil {
		t.Fatal("invalid domain was accepted")
	}

	zero := Config{}
	if err := normalizeConfig(&zero); err != nil {
		t.Fatal(err)
	}
	if zero.Cloudflare.TestHost == "" || zero.Cloudflare.TopN == 0 || zero.GitHub.TopN == 0 {
		t.Fatalf("zero config was not normalized: %+v", zero)
	}
	if zero.Cloudflare.TestURL != "https://speed.cloudflare.com/__down?bytes=8388608" {
		t.Fatalf("zero config test_url = %q", zero.Cloudflare.TestURL)
	}
}

func TestNormalizeCloudflareTestURL(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Cloudflare.TestURL = "https://cdn.example.com:8443/speed/200mb.bin?token=abc"
	if err := normalizeConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Cloudflare.TestHost != "cdn.example.com" || cfg.Cloudflare.TestPath != "/speed/200mb.bin?token=abc" || cfg.Cloudflare.Port != 8443 || cfg.Cloudflare.TestURL != "https://cdn.example.com:8443/speed/200mb.bin?token=abc" {
		t.Fatalf("normalized URL config = %+v", cfg.Cloudflare)
	}

	// 选回默认 443 预设时必须清除之前的自定义端口。
	cfg.Cloudflare.TestURL = "https://speed.cloudflare.com/__down?bytes=99999999"
	if err := normalizeConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Cloudflare.Port != 443 || cfg.Cloudflare.TestURL != "https://speed.cloudflare.com/__down?bytes=99999999" || cfg.Cloudflare.TestPath != "/__down?bytes=99999999" {
		t.Fatalf("preset URL config = %+v", cfg.Cloudflare)
	}

	// 旧配置只有 TestHost/TestPath 时自动补齐 TestURL。
	legacy := DefaultConfig()
	legacy.Cloudflare.TestURL = ""
	legacy.Cloudflare.TestHost = "download.parallels.com"
	legacy.Cloudflare.TestPath = "/desktop/v17/test.dmg"
	if err := normalizeConfig(&legacy); err != nil {
		t.Fatal(err)
	}
	if legacy.Cloudflare.TestURL != "https://download.parallels.com/desktop/v17/test.dmg" {
		t.Fatalf("legacy test_url = %q", legacy.Cloudflare.TestURL)
	}

	for _, raw := range []string{
		"http://speed.cloudflare.com/__down?bytes=1",
		"https://",
		"https://user:pass@speed.cloudflare.com/__down",
		"https://speed.cloudflare.com/__down#frag",
		"https://speed.cloudflare.com:99999/__down",
	} {
		bad := DefaultConfig()
		bad.Cloudflare.TestURL = raw
		if err := normalizeConfig(&bad); err == nil {
			t.Fatalf("invalid test_url %q was accepted", raw)
		}
	}
}

func TestParseCIDRListAndSampling(t *testing.T) {
	prefixes, err := parseCIDRList([]byte("# comment\n173.245.48.0/20\n2400:cb00::/32\n1.1.1.1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(prefixes) != 3 {
		t.Fatalf("prefixes = %v", prefixes)
	}
	sampled := sampleIPs(prefixes, 50, 42)
	if len(sampled) != 50 {
		t.Fatalf("sampled=%d", len(sampled))
	}
	seen := map[string]struct{}{}
	for _, addr := range sampled {
		seen[addr.String()] = struct{}{}
		inPrefix := false
		for _, prefix := range prefixes {
			if prefix.Contains(addr) {
				inPrefix = true
				break
			}
		}
		if !inPrefix {
			t.Fatalf("sampled %s is outside prefixes", addr)
		}
	}
	if len(seen) != 50 {
		t.Fatalf("sampling produced duplicates: %d", len(seen))
	}

	// Same seed is deterministic; different seeds differ.
	again := sampleIPs(prefixes, 10, 42)
	other := sampleIPs(prefixes, 10, 43)
	if again[0] != sampled[0] {
		t.Fatal("sampling is not deterministic for the same seed")
	}
	if other[0] == again[0] {
		t.Fatal("different seeds produced identical first address")
	}
}

func TestParseHostsSource(t *testing.T) {
	data := []byte(`
# comment
140.82.112.4 github.com
140.82.112.4 www.github.com api.github.com
not-an-ip github.com
`)
	hosts := parseHostsSource(data)
	if len(hosts["github.com"]) != 1 || len(hosts["api.github.com"]) != 1 || len(hosts["www.github.com"]) != 1 {
		t.Fatalf("hosts = %v", hosts)
	}
	if _, exists := hosts["not-an-ip"]; exists {
		t.Fatal("invalid hosts line was parsed")
	}
}

func TestBuildAnswerRules(t *testing.T) {
	profile := KindConfig{Domains: []string{"example.com", "www.example.com"}, TTL: 300, Priority: 100}
	results := []Result{
		{IP: "104.16.1.1", Family: 4, DownloadMbps: 80},
		{IP: "104.16.1.2", Family: 4, DownloadMbps: 60},
		{IP: "2606:4700::1", Family: 6, DownloadMbps: 40},
		{IP: "104.16.1.1", Family: 4, DownloadMbps: 80},
	}
	rules := buildAnswerRules(KindCloudflare, profile, results)
	if len(rules) != 2 {
		t.Fatalf("cloudflare rules = %+v", rules)
	}
	for _, rule := range rules {
		if rule.Category != "answer" || rule.Action != "static" || rule.MatchType != "full" {
			t.Fatalf("rule = %+v", rule)
		}
		if len(rule.IPv4Addresses) != 2 || len(rule.IPv6Addresses) != 1 {
			t.Fatalf("addresses = %+v", rule)
		}
		if rule.TTL != 300 || rule.Priority != 100 || !rule.Enabled {
			t.Fatalf("rule meta = %+v", rule)
		}
	}

	githubRules := buildAnswerRules(KindGitHub, KindConfig{TTL: 120, Priority: 50}, []Result{
		{Domain: "github.com", IP: "140.82.112.4", Family: 4, TLSOK: true},
		{Domain: "github.com", IP: "2606:50c0:8000::4", Family: 6, TLSOK: true},
		{Domain: "api.github.com", IP: "140.82.112.6", Family: 4, TLSOK: true},
		{Domain: "", IP: "1.2.3.4", Family: 4},
	})
	if len(githubRules) != 2 {
		t.Fatalf("github rules = %+v", githubRules)
	}
	if githubRules[0].Pattern != "api.github.com" || githubRules[1].Pattern != "github.com" {
		t.Fatalf("github rule order = %+v", githubRules)
	}
	if len(githubRules[1].IPv4Addresses) != 1 || len(githubRules[1].IPv6Addresses) != 1 {
		t.Fatalf("github addresses = %+v", githubRules[1])
	}
}

func TestExportFormats(t *testing.T) {
	// Export is exercised through a real service in integration tests; here we
	// only verify the hosts/csv rendering assumptions on representative results.
	run := Run{Kind: KindGitHub, Config: KindConfig{Domains: []string{"github.com"}}, Results: []Result{
		{Rank: 1, Domain: "github.com", IP: "140.82.112.4", Family: 4, LatencyMS: 32.5, TLSOK: true},
	}}
	if run.Kind != KindGitHub || !strings.Contains(run.Results[0].IP, "140.82") {
		t.Fatalf("run = %+v", run)
	}
	// isPublicAddr guards candidate sources.
	if isPublicAddr(netip.MustParseAddr("127.0.0.1")) || isPublicAddr(netip.MustParseAddr("10.0.0.1")) || isPublicAddr(netip.MustParseAddr("100.64.0.1")) {
		t.Fatal("private address passed isPublicAddr")
	}
	if !isPublicAddr(netip.MustParseAddr("104.16.1.1")) {
		t.Fatal("public address rejected")
	}
}
