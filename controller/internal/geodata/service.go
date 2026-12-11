// Package geodata manages downloaded GeoIP/GeoSite databases and refreshes
// subscriptions backed by them (plus URL-based ad-filter lists).
package geodata

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/managed-dns/controller/internal/rules"
)

const (
	datasetGeoSite = "geosite"
	datasetGeoIP   = "geoip"
	settingsKey    = "geodata_settings"
	maxDownload    = 96 << 20

	defaultGeoSiteURL = "https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geosite.dat"
	defaultGeoIPURL   = "https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geoip.dat"
	geoIPLiteURL      = "https://cdn.jsdelivr.net/gh/Loyalsoldier/v2ray-rules-dat@release/geoip-only-cn-private.dat"
)

type Settings struct {
	Enabled          bool   `json:"enabled"`
	UpdateHour       int    `json:"update_hour"`
	GeoIPType        string `json:"geoip_type"`
	GitHubProxy      string `json:"github_proxy"`
	GeoSiteURL       string `json:"geosite_url"`
	GeoIPURL         string `json:"geoip_url"`
	RefreshAdSources bool   `json:"refresh_ad_sources"`
}

type Category struct {
	Code  string `json:"code"`
	Count int    `json:"count"`
}

type DatasetStatus struct {
	Name       string     `json:"name"`
	SourceURL  string     `json:"source_url"`
	SHA256     string     `json:"content_sha256"`
	SizeBytes  int64      `json:"size_bytes"`
	UpdatedAt  int64      `json:"updated_at_ms"`
	Categories []Category `json:"categories"`
	Error      string     `json:"error,omitempty"`
}

type Status struct {
	Settings  Settings                 `json:"settings"`
	Datasets  map[string]DatasetStatus `json:"datasets"`
	Updating  bool                     `json:"updating"`
	LastError string                   `json:"last_error,omitempty"`
}

type Service struct {
	db     *sql.DB
	dir    string
	rules  *rules.Service
	logger *slog.Logger

	mu       sync.Mutex
	updating bool
	lastErr  string
}

func New(db *sql.DB, dbPath string, rulesService *rules.Service, logger *slog.Logger) *Service {
	dir := filepath.Join(filepath.Dir(dbPath), "datasets")
	_ = os.MkdirAll(dir, 0o750)
	return &Service{db: db, dir: dir, rules: rulesService, logger: logger}
}

func DefaultSettings() Settings {
	return Settings{Enabled: false, UpdateHour: 4, GeoIPType: "full", GeoSiteURL: defaultGeoSiteURL, RefreshAdSources: true}
}

func (s *Service) Settings(ctx context.Context) (Settings, error) {
	settings := DefaultSettings()
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM system_state WHERE key=?`, settingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return settings, nil
	}
	if err != nil {
		return Settings{}, err
	}
	if err := json.Unmarshal([]byte(raw), &settings); err != nil {
		return Settings{}, err
	}
	s.normalize(&settings)
	return settings, nil
}

func (s *Service) normalize(settings *Settings) {
	if settings.UpdateHour < 0 || settings.UpdateHour > 23 {
		settings.UpdateHour = 4
	}
	if settings.GeoIPType != "full" && settings.GeoIPType != "lite" {
		settings.GeoIPType = "full"
	}
	settings.GitHubProxy = strings.TrimSpace(settings.GitHubProxy)
	settings.GeoSiteURL = strings.TrimSpace(settings.GeoSiteURL)
	settings.GeoIPURL = strings.TrimSpace(settings.GeoIPURL)
	if settings.GeoSiteURL == "" {
		settings.GeoSiteURL = defaultGeoSiteURL
	}
}

func (s *Service) UpdateSettings(ctx context.Context, settings Settings) (Settings, error) {
	s.normalize(&settings)
	if settings.UpdateHour < 0 || settings.UpdateHour > 23 {
		return Settings{}, errors.New("update_hour must be within 0..23")
	}
	if settings.GeoIPType != "full" && settings.GeoIPType != "lite" {
		return Settings{}, errors.New("geoip_type must be full or lite")
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return Settings{}, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO system_state(key,value_json,updated_at_ms) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at_ms=excluded.updated_at_ms`, settingsKey, string(data), time.Now().UnixMilli())
	return settings, err
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	settings, err := s.Settings(ctx)
	if err != nil {
		return Status{}, err
	}
	status := Status{Settings: settings, Datasets: map[string]DatasetStatus{}}
	rows, err := s.db.QueryContext(ctx, `SELECT name,source_url,content_sha256,size_bytes,updated_at_ms,categories_json,error FROM managed_datasets`)
	if err != nil {
		return Status{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var dataset DatasetStatus
		var categories string
		if err := rows.Scan(&dataset.Name, &dataset.SourceURL, &dataset.SHA256, &dataset.SizeBytes, &dataset.UpdatedAt, &categories, &dataset.Error); err != nil {
			return Status{}, err
		}
		_ = json.Unmarshal([]byte(categories), &dataset.Categories)
		status.Datasets[dataset.Name] = dataset
	}
	s.mu.Lock()
	status.Updating = s.updating
	status.LastError = s.lastErr
	s.mu.Unlock()
	return status, rows.Err()
}

// StartUpdate runs an update in the background and returns immediately. The
// caller should poll Status.Updating for completion.
func (s *Service) StartUpdate(adminID int64) error {
	s.mu.Lock()
	if s.updating {
		s.mu.Unlock()
		return errors.New("数据库正在更新，请稍后再试")
	}
	s.mu.Unlock()
	go func() {
		if _, err := s.Update(context.Background(), adminID); err != nil {
			s.logger.Warn("manual geodata update failed", "error", err)
		}
	}()
	return nil
}

// Update downloads both databases, validates them and refreshes managed
// subscriptions (and optionally URL-based ad-filter subscriptions).
func (s *Service) Update(ctx context.Context, adminID int64) (Status, error) {
	s.mu.Lock()
	if s.updating {
		s.mu.Unlock()
		return Status{}, errors.New("数据库正在更新，请稍后再试")
	}
	s.updating = true
	s.lastErr = ""
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.updating = false
		s.mu.Unlock()
	}()

	settings, err := s.Settings(ctx)
	if err != nil {
		return Status{}, err
	}
	var errs []error
	geoSiteURL := s.proxiedURL(settings, settings.GeoSiteURL)
	geoSiteData, err := download(ctx, geoSiteURL)
	if err == nil {
		geoSiteCategories, parseErr := rules.ParseGeoSiteCategories(geoSiteData)
		if parseErr != nil {
			err = parseErr
		} else {
			categories := make([]Category, 0, len(geoSiteCategories))
			for _, item := range geoSiteCategories {
				categories = append(categories, Category{Code: item.Code, Count: item.Count})
			}
			if writeErr := s.storeDataset(ctx, datasetGeoSite, geoSiteURL, geoSiteData, categories); writeErr != nil {
				err = writeErr
			}
		}
	}
	if err != nil {
		s.recordDatasetError(ctx, datasetGeoSite, geoSiteURL, err)
		errs = append(errs, fmt.Errorf("geosite: %w", err))
	}

	geoIPURL := s.proxiedURL(settings, s.geoIPURL(settings))
	geoIPData, err := download(ctx, geoIPURL)
	if err == nil {
		geoIPCategories, parseErr := rules.ParseGeoIPCategories(geoIPData)
		if parseErr != nil {
			err = parseErr
		} else {
			categories := make([]Category, 0, len(geoIPCategories))
			for _, item := range geoIPCategories {
				categories = append(categories, Category{Code: item.Code, Count: item.Count})
			}
			if writeErr := s.storeDataset(ctx, datasetGeoIP, geoIPURL, geoIPData, categories); writeErr != nil {
				err = writeErr
			}
		}
	}
	if err != nil {
		s.recordDatasetError(ctx, datasetGeoIP, geoIPURL, err)
		errs = append(errs, fmt.Errorf("geoip: %w", err))
	}

	if len(errs) == 0 {
		if syncErr := s.syncManagedSubscriptions(ctx, adminID); syncErr != nil {
			errs = append(errs, syncErr)
		}
		if settings.RefreshAdSources && s.rules != nil {
			go s.refreshAdSubscriptions()
		}
	}
	status, statusErr := s.Status(ctx)
	if statusErr != nil {
		return Status{}, statusErr
	}
	if len(errs) > 0 {
		joined := errors.Join(errs...)
		s.mu.Lock()
		s.lastErr = joined.Error()
		s.mu.Unlock()
		return status, joined
	}
	return status, nil
}

func (s *Service) geoIPURL(settings Settings) string {
	if strings.TrimSpace(settings.GeoIPURL) != "" {
		return strings.TrimSpace(settings.GeoIPURL)
	}
	if settings.GeoIPType == "lite" {
		return geoIPLiteURL
	}
	return defaultGeoIPURL
}

func (s *Service) proxiedURL(settings Settings, rawURL string) string {
	if settings.GitHubProxy == "" {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	host := strings.ToLower(parsed.Hostname())
	if host != "github.com" && host != "raw.githubusercontent.com" && !strings.HasSuffix(host, ".githubusercontent.com") {
		return rawURL
	}
	return strings.TrimRight(settings.GitHubProxy, "/") + "/" + rawURL
}

func (s *Service) storeDataset(ctx context.Context, name, sourceURL string, data []byte, categories []Category) error {
	path := filepath.Join(s.dir, name+".dat")
	if err := writeFileAtomic(path, data, 0o640); err != nil {
		return err
	}
	categoriesJSON, err := json.Marshal(categories)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	_, err = s.db.ExecContext(ctx, `INSERT INTO managed_datasets(name,source_url,content_sha256,size_bytes,updated_at_ms,categories_json,error) VALUES(?,?,?,?,?,?,'') ON CONFLICT(name) DO UPDATE SET source_url=excluded.source_url,content_sha256=excluded.content_sha256,size_bytes=excluded.size_bytes,updated_at_ms=excluded.updated_at_ms,categories_json=excluded.categories_json,error=''`, name, sourceURL, hex.EncodeToString(sum[:]), len(data), time.Now().UnixMilli(), string(categoriesJSON))
	return err
}

func (s *Service) recordDatasetError(ctx context.Context, name, sourceURL string, cause error) {
	s.logger.Error("geodata dataset update failed", "dataset", name, "error", cause)
	_, _ = s.db.ExecContext(ctx, `INSERT INTO managed_datasets(name,source_url,error) VALUES(?,?,?) ON CONFLICT(name) DO UPDATE SET source_url=excluded.source_url,error=excluded.error`, name, sourceURL, cause.Error())
}

func (s *Service) datasetPath(name string) string {
	return filepath.Join(s.dir, name+".dat")
}

// Categories returns parsed categories for a dataset.
func (s *Service) Categories(ctx context.Context, name string) ([]Category, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT categories_json FROM managed_datasets WHERE name=?`, name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var categories []Category
	if err := json.Unmarshal([]byte(raw), &categories); err != nil {
		return nil, err
	}
	sort.Slice(categories, func(i, j int) bool { return categories[i].Code < categories[j].Code })
	return categories, nil
}

// GeoSiteDomains extracts domains for the requested codes from the saved
// geosite database.
func (s *Service) GeoSiteDomains(ctx context.Context, codes []string) ([]string, error) {
	if len(codes) == 0 {
		return nil, errors.New("at least one geosite category code is required")
	}
	data, err := os.ReadFile(s.datasetPath(datasetGeoSite))
	if err != nil {
		return nil, errors.New("GeoSet 数据库尚未更新，请先到「数据库更新」页面更新")
	}
	return rules.GeoSiteDomains(data, codes)
}

func (s *Service) syncManagedSubscriptions(ctx context.Context, adminID int64) error {
	if s.rules == nil {
		return nil
	}
	subscriptions, err := s.rules.ManagedSubscriptions(ctx, datasetGeoSite)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(s.datasetPath(datasetGeoSite))
	if err != nil {
		return err
	}
	var errs []error
	for _, subscription := range subscriptions {
		codes := splitCodes(subscription.DATCode)
		domains, err := rules.GeoSiteDomains(data, codes)
		if err != nil {
			errs = append(errs, fmt.Errorf("subscription %d: %w", subscription.ID, err))
			continue
		}
		if _, err := s.rules.UpdateManagedSubscriptionDomains(ctx, subscription.ID, domains, adminID, "geodata-update", ""); err != nil {
			errs = append(errs, fmt.Errorf("subscription %d: %w", subscription.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) refreshAdSubscriptions() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	for _, target := range [][2]string{{"access", "block"}, {"access", "allow"}, {"route", "upstream"}} {
		subscriptions, err := s.rules.Subscriptions(ctx, target[0], target[1])
		if err != nil {
			s.logger.Warn("list text subscriptions failed", "category", target[0], "action", target[1], "error", err)
			continue
		}
		for _, subscription := range subscriptions {
			if subscription.Kind != "url" || !subscription.Enabled || subscription.Format != "text" {
				continue
			}
			if _, _, err := s.rules.RefreshSubscription(ctx, subscription.ID, 0, "geodata-update", ""); err != nil {
				s.logger.Warn("refresh text subscription failed", "subscription_id", subscription.ID, "error", err)
			}
		}
	}
}

// StartScheduler runs a daily database update at the configured local hour.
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	settings, err := s.Settings(ctx)
	if err != nil || !settings.Enabled {
		return
	}
	var lastUpdate int64
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(updated_at_ms),0) FROM managed_datasets`).Scan(&lastUpdate)
	now := time.Now()
	if now.Hour() < settings.UpdateHour {
		return
	}
	last := time.UnixMilli(lastUpdate)
	if lastUpdate > 0 && last.Year() == now.Year() && last.YearDay() == now.YearDay() {
		return
	}
	s.mu.Lock()
	if s.updating {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	if _, err := s.Update(context.Background(), 0); err != nil {
		s.logger.Warn("scheduled geodata update failed", "error", err)
	}
}

func splitCodes(spec string) []string {
	fields := strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\t' || r == '\n' })
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		if field = strings.TrimSpace(field); field != "" {
			out = append(out, field)
		}
	}
	return out
}

func download(ctx context.Context, rawURL string) ([]byte, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(rawURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return nil, errors.New("URL must be an HTTP(S) URL without credentials")
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			if port != "80" && port != "443" {
				return nil, fmt.Errorf("port %s is not allowed", port)
			}
			addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil {
				return nil, err
			}
			var lastErr error
			for _, address := range addresses {
				address = address.Unmap()
				if !publicAddress(address) {
					lastErr = fmt.Errorf("host %s resolves to a blocked address", host)
					continue
				}
				dialer := &net.Dialer{Timeout: 15 * time.Second}
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(address.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			if lastErr == nil {
				lastErr = errors.New("no usable address")
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 120 * time.Second, Transport: transport}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "mosdns-webui-geodata/1.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDownload {
		return nil, fmt.Errorf("response exceeds %d bytes", maxDownload)
	}
	if len(data) == 0 {
		return nil, errors.New("empty response")
	}
	return data, nil
}

func publicAddress(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() || addr.IsPrivate() || addr.IsLinkLocalUnicast() {
		return false
	}
	if addr.Is4() {
		octets := addr.As4()
		if octets[0] == 100 && octets[1]&0xC0 == 64 {
			return false
		}
	}
	return true
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".geodata-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	if directory, err := os.Open(dir); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}
