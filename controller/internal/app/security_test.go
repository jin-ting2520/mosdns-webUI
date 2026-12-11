package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/managed-dns/controller/internal/config"
)

func TestSecurityHeadersAppliedToPublicRoutes(t *testing.T) {
	application := testApp(t)
	recorder := httptest.NewRecorder()
	application.PublicHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/live", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d", recorder.Code)
	}
	header := recorder.Header()
	if header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing nosniff: %v", header)
	}
	if header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing frame options: %v", header)
	}
	if !strings.Contains(header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("missing CSP: %v", header)
	}
	if header.Get("Strict-Transport-Security") != "" {
		t.Fatalf("HSTS must not be sent for insecure deployments: %v", header)
	}
}

func TestAPICacheControlNoStore(t *testing.T) {
	application := testApp(t)
	recorder := httptest.NewRecorder()
	application.PublicHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/auth/bootstrap", nil))
	if recorder.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("api response must be no-store: %v", recorder.Header())
	}
}

func TestResolveClientIPTrustedProxyChain(t *testing.T) {
	cfg := config.Default()
	cfg.Server.TrustedProxies = []string{"10.0.0.0/8"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	application := &App{config: cfg}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "10.1.2.3:4444"
	request.Header.Set("X-Forwarded-For", "198.51.100.7, 10.1.2.3")
	if got := application.resolveClientIP(request); got != "198.51.100.7" {
		t.Fatalf("trusted proxy chain resolved to %q", got)
	}

	// 非可信直连对端必须忽略伪造的 X-Forwarded-For。
	request = httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "203.0.113.9:5555"
	request.Header.Set("X-Forwarded-For", "198.51.100.7")
	if got := application.resolveClientIP(request); got != "203.0.113.9" {
		t.Fatalf("untrusted peer spoofed client ip: %q", got)
	}
}
