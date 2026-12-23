package config

import "testing"

func TestValidateRejectsInvalidConfiguration(t *testing.T) {
	c := Default()
	c.Server.InternalListen = c.Server.PublicListen
	if err := c.Validate(); err == nil {
		t.Fatal("expected duplicate listener error")
	}
	c = Default()
	c.Web.SessionTTLRaw = "invalid"
	if err := c.Validate(); err == nil {
		t.Fatal("expected invalid duration error")
	}
}

func TestLoadRejectsInvalidEnvironmentOverride(t *testing.T) {
	t.Setenv("CONTROLLER_SECURE_COOKIE", "not-a-bool")
	if _, err := Load(""); err == nil {
		t.Fatal("expected invalid environment override error")
	}
}

func TestTrustedProxiesAreParsedAndValidated(t *testing.T) {
	c := Default()
	c.Server.TrustedProxies = []string{"10.0.0.0/8", "192.0.2.5"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(c.Server.TrustedProxyPrefixes) != 2 {
		t.Fatalf("prefixes=%v", c.Server.TrustedProxyPrefixes)
	}
	c = Default()
	c.Server.TrustedProxies = []string{"not-a-cidr"}
	if err := c.Validate(); err == nil {
		t.Fatal("expected invalid trusted proxy error")
	}
}

func TestBasePathNormalization(t *testing.T) {
	for input, want := range map[string]string{
		"":          "",
		"/":         "",
		"/mosdns":   "/mosdns",
		"/mosdns/":  "/mosdns",
		" /mosdns ": "/mosdns",
		"/a/b":      "/a/b",
	} {
		c := Default()
		c.Web.BasePath = input
		if err := c.Validate(); err != nil {
			t.Fatalf("Validate(%q): %v", input, err)
		}
		if c.Web.BasePath != want {
			t.Fatalf("BasePath(%q)=%q, want %q", input, c.Web.BasePath, want)
		}
	}
	for _, input := range []string{"mosdns", "/mosdns?x=1", "/../etc", "/a//b", "/mosdns#frag"} {
		c := Default()
		c.Web.BasePath = input
		if err := c.Validate(); err == nil {
			t.Fatalf("invalid base path %q was accepted", input)
		}
	}
}
