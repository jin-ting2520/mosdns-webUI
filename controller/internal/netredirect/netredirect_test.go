package netredirect

import (
	"strings"
	"testing"
)

func TestBuildScript(t *testing.T) {
	script := BuildScript(53, 1053)
	for _, want := range []string{
		"table inet mosdns_redirect",
		"hook prerouting priority dstnat",
		"udp dport 53 redirect to :1053",
		"tcp dport 53 redirect to :1053",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q:\n%s", want, script)
		}
	}
}

func TestManagerUnavailable(t *testing.T) {
	manager := &Manager{}
	if manager.Available() {
		t.Skip("nft unexpectedly available in PATH")
	}
	if _, err := manager.Enabled(t.Context()); err == nil {
		t.Fatal("Enabled() should fail without nft")
	}
	if err := manager.Apply(t.Context(), true, 1053); err == nil {
		t.Fatal("Apply() should fail without nft")
	}
}
