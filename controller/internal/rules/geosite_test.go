package rules

import (
	"context"
	"strings"
	"testing"
)

// ---- minimal protobuf writer used to build geosite.dat fixtures ----

func appendVarint(out []byte, value uint64) []byte {
	for value >= 0x80 {
		out = append(out, byte(value)|0x80)
		value >>= 7
	}
	return append(out, byte(value))
}

func pbKey(field, wire int) []byte { return appendVarint(nil, uint64(field<<3|wire)) }
func pbVarintField(field int, value uint64) []byte {
	out := pbKey(field, 0)
	return appendVarint(out, value)
}
func pbBytesField(field int, payload []byte) []byte {
	out := pbKey(field, 2)
	out = appendVarint(out, uint64(len(payload)))
	return append(out, payload...)
}

func geositeDomainFixture(domainType uint64, value string) []byte {
	out := pbVarintField(1, domainType)
	return append(out, pbBytesField(2, []byte(value))...)
}

func geositeEntryFixture(code string, domains ...[]byte) []byte {
	out := pbBytesField(1, []byte(code))
	for _, domain := range domains {
		out = append(out, pbBytesField(2, domain)...)
	}
	return out
}

func geositeListFixture(entries ...[]byte) []byte {
	var out []byte
	for _, entry := range entries {
		out = append(out, pbBytesField(1, entry)...)
	}
	return out
}

func TestParseGeoSiteDATSelectsCodesAndMapsDomainTypes(t *testing.T) {
	data := geositeListFixture(
		geositeEntryFixture("cn",
			geositeDomainFixture(2, "example.cn"),
			geositeDomainFixture(3, "www.example.cn"),
			geositeDomainFixture(1, `\.regex\.cn$`),
			geositeDomainFixture(0, "keyword"),
			geositeDomainFixture(2, ".leading.dot.cn"),
		),
		geositeEntryFixture("geolocation-!cn",
			geositeDomainFixture(2, "example.org"),
		),
	)
	patterns, err := parseGeoSiteDAT(data, []string{"cn"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"example.cn", "www.example.cn"}
	if len(patterns) != len(want) {
		t.Fatalf("patterns = %v, want %v", patterns, want)
	}
	for i := range want {
		if patterns[i] != want[i] {
			t.Fatalf("patterns = %v, want %v", patterns, want)
		}
	}

	patterns, err = parseGeoSiteDAT(data, []string{"cn", "geolocation-!cn"})
	if err != nil {
		t.Fatal(err)
	}
	if len(patterns) != 3 || patterns[2] != "example.org" {
		t.Fatalf("multi-code patterns = %v", patterns)
	}

	if _, err := parseGeoSiteDAT(data, []string{"missing"}); err == nil || !strings.Contains(err.Error(), "does not contain") {
		t.Fatalf("missing code error = %v", err)
	}
	if _, err := parseGeoSiteDAT([]byte("this is not protobuf"), []string{"cn"}); err == nil {
		t.Fatal("garbage dat was accepted")
	}
}

func TestParseTextSubscriptionHostsAndAdblock(t *testing.T) {
	body := []byte(`# hosts and adblock mixed list
127.0.0.1 ads.example.com tracker.example.com
0.0.0.0 doubleclick.net
||adservice.example^
||ads.example.com^$third-party
@@||allowed.example^
example.org
! adblock comment
`)
	patterns, err := parseTextSubscription(body)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ads.example.com", "tracker.example.com", "doubleclick.net", "adservice.example", "example.org"}
	if len(patterns) != len(want) {
		t.Fatalf("patterns = %v, want %v", patterns, want)
	}
	for _, expected := range want {
		found := false
		for _, pattern := range patterns {
			if pattern == expected {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing %q in %v", expected, patterns)
		}
	}
	if _, err := parseTextSubscription([]byte("not a domain\n")); err == nil {
		t.Fatal("strict text list accepted an invalid line")
	}
}

func TestCreateUploadDATSubscription(t *testing.T) {
	service, _ := testService(t)
	data := geositeListFixture(geositeEntryFixture("cn",
		geositeDomainFixture(2, "blocked-one.cn"),
		geositeDomainFixture(3, "blocked-two.cn"),
	))
	priority := 10
	registryVersion := uint64(1)
	input := SubscriptionInput{
		Category: "route", Action: "upstream", Format: "dat", DATCode: "cn",
		UpstreamGroupID: "default_dns", Priority: &priority, ExpectedUpstreamRegistryVersion: &registryVersion,
		RefreshIntervalSeconds: 86400, Enabled: true,
	}
	subscription, _, err := service.CreateUploadSubscription(context.Background(), input, "geosite-cn.dat", data, 1, "dat-create", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if subscription.Format != "dat" || subscription.DATCode != "cn" || subscription.RuleCount != 2 {
		t.Fatalf("subscription = %+v", subscription)
	}
	sets, err := service.subscriptionSets(context.Background())
	if err != nil || len(sets) != 1 || len(sets[0].Domains) != 2 {
		t.Fatalf("sets=%+v err=%v", sets, err)
	}

	// DAT uploads must be .dat, text uploads must be .txt.
	if _, _, err := service.CreateUploadSubscription(context.Background(), input, "list.txt", data, 1, "bad", ""); err == nil {
		t.Fatal("DAT content with .txt filename was accepted")
	}
	input.Format = "text"
	if _, _, err := service.CreateUploadSubscription(context.Background(), input, "list.dat", []byte("a.example\n"), 1, "bad2", ""); err == nil {
		t.Fatal("text content with .dat filename was accepted")
	}
	if _, _, err := service.CreateUploadSubscription(context.Background(), SubscriptionInput{
		Category: "route", Action: "upstream", Format: "dat", DATCode: "",
		RefreshIntervalSeconds: 86400, Enabled: true,
	}, "x.dat", data, 1, "bad3", ""); err == nil {
		t.Fatal("DAT subscription without dat_code was accepted")
	}
}

func TestParseDATRejectsGeoIPFile(t *testing.T) {
	cidr := pbBytesField(1, []byte{1, 2, 3, 0})
	cidr = append(cidr, pbVarintField(2, 24)...)
	entry := pbBytesField(1, []byte("cn"))
	entry = append(entry, pbBytesField(2, cidr)...)
	data := pbBytesField(1, entry)
	if _, err := parseGeoSiteDAT(data, []string{"cn"}); err == nil || !strings.Contains(err.Error(), "geoip.dat") {
		t.Fatalf("geoip.dat error = %v", err)
	}
}

func TestParseGeoSiteCategories(t *testing.T) {
	data := geositeListFixture(
		geositeEntryFixture("cn", geositeDomainFixture(2, "example.cn"), geositeDomainFixture(3, "www.example.cn")),
		geositeEntryFixture("ads", geositeDomainFixture(2, "ads.example"), geositeDomainFixture(1, `\.regex$`)),
	)
	categories, err := ParseGeoSiteCategories(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(categories) != 2 || categories[0].Code != "cn" || categories[0].Count != 2 || categories[1].Count != 1 {
		t.Fatalf("categories = %+v", categories)
	}
}

func TestParseGeoIPCategories(t *testing.T) {
	cidr := func() []byte {
		out := pbBytesField(1, []byte{1, 2, 3, 0})
		return append(out, pbVarintField(2, 24)...)
	}
	entry := pbBytesField(1, []byte("cn"))
	entry = append(entry, pbBytesField(2, cidr())...)
	entry = append(entry, pbBytesField(2, cidr())...)
	data := pbBytesField(1, entry)
	categories, err := ParseGeoIPCategories(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(categories) != 1 || categories[0].Code != "cn" || categories[0].Count != 2 {
		t.Fatalf("geoip categories = %+v", categories)
	}
	if _, err := ParseGeoIPCategories(geositeListFixture(geositeEntryFixture("cn", geositeDomainFixture(2, "example.cn")))); err == nil {
		t.Fatal("geosite data was accepted as geoip")
	}
}

func TestFallbackSubscriptionName(t *testing.T) {
	if got := fallbackSubscriptionName(SubscriptionInput{SourceURL: "https://example.com/list.txt"}); got != "https://example.com/list.txt" {
		t.Fatalf("url name = %q", got)
	}
	if got := fallbackSubscriptionName(SubscriptionInput{Format: "dat"}); got != "subscription-dat" {
		t.Fatalf("dat name = %q", got)
	}
	long := "https://example.com/" + strings.Repeat("a", 200)
	if got := fallbackSubscriptionName(SubscriptionInput{SourceURL: long}); len([]rune(got)) != 128 {
		t.Fatalf("long name length = %d", len([]rune(got)))
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("  abc  ", 10); got != "abc" {
		t.Fatalf("trim = %q", got)
	}
	if got := truncateRunes(strings.Repeat("汉", 130), 128); len([]rune(got)) != 128 {
		t.Fatalf("truncate length = %d", len([]rune(got)))
	}
}

func TestUpdateSubscriptionMetadata(t *testing.T) {
	service, _ := testService(t)
	created, _, err := service.CreateUploadSubscription(context.Background(), SubscriptionInput{
		Category: "access", Action: "block", Name: "old-name", Format: "text",
		RefreshIntervalSeconds: 86400, Enabled: true,
	}, "old.txt", []byte("a.example\nb.example\n"), 1, "create", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	enabled := true
	updated, _, err := service.UpdateSubscription(context.Background(), created.ID, SubscriptionUpdateInput{
		Name: "new-name", RefreshIntervalSeconds: 3600, Enabled: &enabled,
	}, nil, nil, 1, "update", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "new-name" || updated.RefreshIntervalSeconds != 3600 || updated.RuleCount != 2 {
		t.Fatalf("updated = %+v", updated)
	}
}
