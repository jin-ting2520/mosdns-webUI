package app

import (
	"testing"

	"github.com/managed-dns/controller/internal/queryingest"
)

func TestUpstreamHealthClassification(t *testing.T) {
	cases := []struct {
		name    string
		enabled bool
		usage   queryingest.UpstreamUsage
		want    string
	}{
		{name: "disabled", enabled: false, usage: queryingest.UpstreamUsage{QueryCount: 10}, want: "disabled"},
		{name: "no traffic", enabled: true, want: "idle"},
		{name: "recent healthy", enabled: true, usage: queryingest.UpstreamUsage{QueryCount: 10, RecentQueryCount: 5, RecentErrorCount: 1}, want: "healthy"},
		{name: "recent half errors", enabled: true, usage: queryingest.UpstreamUsage{QueryCount: 10, RecentQueryCount: 4, RecentErrorCount: 2}, want: "unhealthy"},
		{name: "recent all errors", enabled: true, usage: queryingest.UpstreamUsage{QueryCount: 10, RecentQueryCount: 1, RecentErrorCount: 1}, want: "unhealthy"},
		{name: "old errors only", enabled: true, usage: queryingest.UpstreamUsage{QueryCount: 6, ErrorCount: 6}, want: "unhealthy"},
		{name: "old mixed traffic", enabled: true, usage: queryingest.UpstreamUsage{QueryCount: 10, ErrorCount: 2}, want: "idle"},
	}
	for _, tc := range cases {
		if got := upstreamHealth(tc.enabled, tc.usage); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}
