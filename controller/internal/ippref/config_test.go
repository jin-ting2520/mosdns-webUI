package ippref

import (
	"strings"
	"testing"
)

const testMosdnsConfig = `# managed config
log:
  level: info
plugins:
  - tag: dynamic_upstreams
    type: dynamic_upstream_registry
    args:
      initial_snapshot:
        schema_version: 2
  - tag: forward_routes
    type: sequence
    args:
      - exec: $dynamic_upstreams
      - exec: accept
  - tag: main
    type: sequence
    args:
      - exec: goto forward_routes
`

func TestBuildManagedConfigInjectsBlackholeBlock(t *testing.T) {
	cf := &cfPlan{
		CIDRs: []string{"173.245.48.0/20", "2400:cb00::/32"},
		IPv4:  []string{"104.19.5.44", "104.19.68.1"},
		IPv6:  []string{"2606:4700::1"},
	}
	gh := []ghPlan{{Domain: "github.com", IPv4: []string{"20.205.243.166"}}}
	content, ruleCount, err := buildManagedConfigContent(testMosdnsConfig, cf, gh)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"tag: ip_pref_blackhole",
		"tag: ip_pref_cf_set",
		"qname full:github.com",
		"resp_ip $ip_pref_cf_set",
		"black_hole 104.19.5.44 104.19.68.1 2606:4700::1",
		"black_hole 20.205.243.166",
		"# managed config",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("content missing %q:\n%s", want, content)
		}
	}
	if ruleCount != 2 {
		t.Fatalf("ruleCount = %d", ruleCount)
	}
	if !strings.Contains(content, "- exec: $dynamic_upstreams\n      - exec: $ip_pref_blackhole\n      - exec: accept") {
		t.Fatalf("forward hook order is wrong:\n%s", content)
	}

	// Re-applying the generated content must not duplicate plugins or the hook.
	again, _, err := buildManagedConfigContent(content, cf, gh)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(again, "tag: ip_pref_blackhole") != 1 || strings.Count(again, "exec: $ip_pref_blackhole") != 1 {
		t.Fatalf("generated block is not idempotent:\n%s", again)
	}
	if strings.Count(again, "tag: ip_pref_cf_set") != 1 {
		t.Fatalf("cf ip_set duplicated:\n%s", again)
	}
}

func TestBuildManagedConfigEmptyBlock(t *testing.T) {
	content, ruleCount, err := buildManagedConfigContent(testMosdnsConfig, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ruleCount != 0 || !strings.Contains(content, "tag: ip_pref_blackhole") || !strings.Contains(content, "args: []") {
		t.Fatalf("empty block content = %d\n%s", ruleCount, content)
	}
	if strings.Contains(content, "tag: ip_pref_cf_set") {
		t.Fatalf("empty block should not include ip_set:\n%s", content)
	}
}

func TestBuildManagedConfigRequiresForwardRoutes(t *testing.T) {
	config := "plugins:\n  - tag: main\n    type: sequence\n    args: []\n"
	if _, _, err := buildManagedConfigContent(config, nil, nil); err == nil {
		t.Fatal("config without forward_routes was accepted")
	}
}

func TestBuildManagedConfigPreservesOtherPlugins(t *testing.T) {
	content, _, err := buildManagedConfigContent(testMosdnsConfig, nil, []ghPlan{{Domain: "api.github.com", IPv4: []string{"140.82.112.6"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"tag: dynamic_upstreams", "tag: main", "tag: forward_routes"} {
		if !strings.Contains(content, want) {
			t.Fatalf("other plugin %q missing:\n%s", want, content)
		}
	}
	if strings.Count(content, "tag: ip_pref_blackhole") != 1 {
		t.Fatalf("blackhole plugin count wrong:\n%s", content)
	}
}
