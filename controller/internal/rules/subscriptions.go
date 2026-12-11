package rules

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/managed-dns/controller/internal/mosdnsclient"
)

const (
	minRefreshInterval  = 15 * time.Minute
	maxRefreshInterval  = 30 * 24 * time.Hour
	maxSubscriptionSize = 20 << 20
)

type Subscription struct {
	ID                     int64                `json:"id"`
	Category               string               `json:"category"`
	Action                 string               `json:"action"`
	Kind                   string               `json:"kind"`
	Format                 string               `json:"format"`
	DATCode                string               `json:"dat_code,omitempty"`
	ManagedDataset         string               `json:"managed_dataset,omitempty"`
	Name                   string               `json:"name"`
	SourceURL              string               `json:"source_url"`
	RefreshIntervalSeconds int                  `json:"refresh_interval_seconds"`
	Enabled                bool                 `json:"enabled"`
	RuleCount              int                  `json:"rule_count"`
	LastCheckedAtMS        int64                `json:"last_checked_at_ms"`
	LastSuccessAtMS        int64                `json:"last_success_at_ms"`
	LastError              string               `json:"last_error"`
	CreatedAtMS            int64                `json:"created_at_ms"`
	UpdatedAtMS            int64                `json:"updated_at_ms"`
	Binding                *SubscriptionBinding `json:"binding,omitempty"`
}

type SubscriptionBinding struct {
	ID              int64  `json:"id"`
	UpstreamGroupID string `json:"upstream_group_id"`
	Priority        int    `json:"priority"`
	createdAtMS     int64
	updatedAtMS     int64
}

type SubscriptionInput struct {
	Category                        string  `json:"category"`
	Action                          string  `json:"action"`
	Name                            string  `json:"name"`
	Format                          string  `json:"format,omitempty"`
	DATCode                         string  `json:"dat_code,omitempty"`
	ManagedDataset                  string  `json:"managed_dataset,omitempty"`
	SourceURL                       string  `json:"source_url"`
	RefreshIntervalSeconds          int     `json:"refresh_interval_seconds"`
	Enabled                         bool    `json:"enabled"`
	UpstreamGroupID                 string  `json:"upstream_group_id,omitempty"`
	Priority                        *int    `json:"priority,omitempty"`
	ExpectedUpstreamRegistryVersion *uint64 `json:"expected_upstream_registry_version,omitempty"`
}

type BindingInput struct {
	UpstreamGroupID                 string `json:"upstream_group_id"`
	Priority                        int    `json:"priority"`
	ExpectedUpstreamRegistryVersion uint64 `json:"expected_upstream_registry_version"`
}

func (s *Service) Subscriptions(ctx context.Context, category, action string) ([]Subscription, error) {
	query := `SELECT s.id,s.category,s.action,s.kind,s.format,s.dat_code,s.managed_dataset,s.name,s.source_url,s.refresh_interval_seconds,s.enabled,s.rule_count,s.last_checked_at_ms,s.last_success_at_ms,s.last_error,s.created_at_ms,s.updated_at_ms,b.id,COALESCE(b.upstream_group_id,''),COALESCE(b.priority,0),COALESCE(b.created_at_ms,0),COALESCE(b.updated_at_ms,0) FROM rule_subscriptions s LEFT JOIN subscription_bindings b ON b.subscription_id=s.id`
	args := []any{}
	if category != "" || action != "" {
		if !validAction(category, action) {
			return nil, errors.New("invalid category/action")
		}
		query += ` WHERE s.category=? AND s.action=?`
		args = append(args, category, action)
	}
	query += ` ORDER BY s.created_at_ms,s.id`
	rows, err := s.store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Subscription{}
	for rows.Next() {
		var item Subscription
		var bindingID sql.NullInt64
		var group string
		var priority int
		var bindingCreatedAtMS, bindingUpdatedAtMS int64
		if err := rows.Scan(&item.ID, &item.Category, &item.Action, &item.Kind, &item.Format, &item.DATCode, &item.ManagedDataset, &item.Name, &item.SourceURL, &item.RefreshIntervalSeconds, &item.Enabled, &item.RuleCount, &item.LastCheckedAtMS, &item.LastSuccessAtMS, &item.LastError, &item.CreatedAtMS, &item.UpdatedAtMS, &bindingID, &group, &priority, &bindingCreatedAtMS, &bindingUpdatedAtMS); err != nil {
			return nil, err
		}
		if bindingID.Valid {
			item.Binding = &SubscriptionBinding{ID: bindingID.Int64, UpstreamGroupID: group, Priority: priority, createdAtMS: bindingCreatedAtMS, updatedAtMS: bindingUpdatedAtMS}
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Service) CreateURLSubscription(ctx context.Context, input SubscriptionInput, adminID int64, requestID, ip string) (Subscription, Version, error) {
	if normalizedFormat(input.Format) == "dat" && input.Category != "route" {
		return Subscription{}, Version{}, errors.New("V2Ray geosite.dat 仅支持路由规则订阅")
	}
	if input.RefreshIntervalSeconds == 0 {
		input.RefreshIntervalSeconds = int((24 * time.Hour).Seconds())
	}
	if err := validateSubscriptionInput(input, "url"); err != nil {
		return Subscription{}, Version{}, err
	}
	body, normalizedURL, err := s.downloadSubscription(ctx, input.SourceURL)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	input.SourceURL = normalizedURL
	return s.createSubscription(ctx, input, "url", body, adminID, requestID, ip)
}

func (s *Service) CreateUploadSubscription(ctx context.Context, input SubscriptionInput, filename string, body []byte, adminID int64, requestID, ip string) (Subscription, Version, error) {
	if input.RefreshIntervalSeconds == 0 {
		input.RefreshIntervalSeconds = int((24 * time.Hour).Seconds())
	}
	format := normalizedFormat(input.Format)
	lowerName := strings.ToLower(strings.TrimSpace(filename))
	switch format {
	case "dat":
		if !strings.HasSuffix(lowerName, ".dat") {
			return Subscription{}, Version{}, errors.New("DAT subscription upload must be a .dat file")
		}
		if strings.TrimSpace(input.DATCode) == "" {
			return Subscription{}, Version{}, errors.New("dat_code is required for DAT subscriptions")
		}
	default:
		if !strings.HasSuffix(lowerName, ".txt") {
			return Subscription{}, Version{}, errors.New("subscription upload must be a .txt file")
		}
	}
	input.Format = format
	if input.Name == "" {
		input.Name = filename
	}
	if err := validateSubscriptionInput(input, "upload"); err != nil {
		return Subscription{}, Version{}, err
	}
	return s.createSubscription(ctx, input, "upload", body, adminID, requestID, ip)
}

func (s *Service) createSubscription(ctx context.Context, input SubscriptionInput, kind string, body []byte, adminID int64, requestID, ip string) (Subscription, Version, error) {
	patterns, err := parseSubscriptionBody(body, input.Format, input.DATCode)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	return s.createSubscriptionWithPatterns(ctx, input, kind, body, patterns, adminID, requestID, ip)
}

func (s *Service) createSubscriptionWithPatterns(ctx context.Context, input SubscriptionInput, kind string, body []byte, patterns []string, adminID int64, requestID, ip string) (Subscription, Version, error) {
	if normalizedFormat(input.Format) == "dat" && input.Category != "route" {
		return Subscription{}, Version{}, errors.New("V2Ray geosite.dat 仅支持路由规则订阅")
	}
	// Clients may omit the display name; derive one instead of failing validation.
	if strings.TrimSpace(input.Name) == "" {
		input.Name = fallbackSubscriptionName(input)
	}
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateSubscriptionBinding(ctx, input); err != nil {
		return Subscription{}, Version{}, err
	}
	now := time.Now().UnixMilli()
	domains, err := json.Marshal(patterns)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	tx, err := s.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO rule_subscriptions(category,action,kind,format,dat_code,managed_dataset,name,source_url,refresh_interval_seconds,enabled,content_checksum,rule_count,last_checked_at_ms,last_success_at_ms,last_error,created_at_ms,updated_at_ms,domains_json) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, input.Category, input.Action, kind, normalizedFormat(input.Format), strings.TrimSpace(input.DATCode), strings.TrimSpace(input.ManagedDataset), strings.TrimSpace(input.Name), input.SourceURL, input.RefreshIntervalSeconds, input.Enabled, checksum(body), len(patterns), now, now, "", now, now, domains)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return Subscription{}, Version{}, err
	}
	if input.Category == "route" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO subscription_bindings(subscription_id,upstream_group_id,priority,created_at_ms,updated_at_ms) VALUES(?,?,?,?,?)`, id, strings.TrimSpace(input.UpstreamGroupID), *input.Priority, now, now); err != nil {
			return Subscription{}, Version{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Subscription{}, Version{}, err
	}
	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `DELETE FROM rule_subscriptions WHERE id=?`, id)
		return restoreErr
	}
	all, err := s.allRules(ctx)
	var version Version
	if err == nil {
		version, err = s.publish(ctx, all, adminID, requestID, ip, 0)
	}
	if err != nil {
		mutationErr := s.restoreSubscriptionMutation(ctx, version, err, restore)
		if errors.Is(mutationErr, mosdnsclient.ErrUnknown) {
			item, getErr := s.subscription(ctx, id)
			return item, version, errors.Join(mutationErr, getErr)
		}
		return Subscription{}, version, mutationErr
	}
	item, err := s.subscription(ctx, id)
	return item, version, err
}

// CreateManagedSubscription creates a route subscription whose domains are
// extracted from the controller-managed geosite.dat database. It is refreshed
// automatically after the database is updated.
func fallbackSubscriptionName(input SubscriptionInput) string {
	name := strings.TrimSpace(input.SourceURL)
	if name == "" {
		name = "subscription-" + normalizedFormat(input.Format)
	}
	return truncateRunes(name, 128)
}

func truncateRunes(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

func (s *Service) CreateManagedSubscription(ctx context.Context, input SubscriptionInput, dataset string, patterns []string, adminID int64, requestID, ip string) (Subscription, Version, error) {
	if dataset != "geosite" {
		return Subscription{}, Version{}, errors.New("unsupported managed dataset")
	}
	if input.Category != "route" || input.Action != "upstream" {
		return Subscription{}, Version{}, errors.New("V2Ray geosite.dat 仅支持路由规则订阅")
	}
	if len(patterns) == 0 {
		return Subscription{}, Version{}, errors.New("selected geosite categories contain no usable domains")
	}
	if input.RefreshIntervalSeconds == 0 {
		input.RefreshIntervalSeconds = int((24 * time.Hour).Seconds())
	}
	input.Format = "dat"
	input.ManagedDataset = dataset
	input.SourceURL = ""
	if strings.TrimSpace(input.Name) == "" {
		if code := strings.TrimSpace(input.DATCode); code != "" {
			input.Name = "geosite:" + code
		} else {
			input.Name = "geosite"
		}
	}
	input.Name = truncateRunes(input.Name, 128)
	if err := validateSubscriptionInput(input, "upload"); err != nil {
		return Subscription{}, Version{}, err
	}
	body, err := json.Marshal(patterns)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	return s.createSubscriptionWithPatterns(ctx, input, "upload", body, patterns, adminID, requestID, ip)
}

// UpdateManagedSubscriptionDomains replaces the domains of a managed
// subscription after its dataset is refreshed and republishes the snapshot.
func (s *Service) UpdateManagedSubscriptionDomains(ctx context.Context, id int64, patterns []string, adminID int64, requestID, ip string) (Version, error) {
	if len(patterns) == 0 {
		return Version{}, errors.New("managed subscription domains must not be empty")
	}
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.subscription(ctx, id)
	if err != nil {
		return Version{}, err
	}
	if item.ManagedDataset == "" {
		return Version{}, errors.New("subscription is not managed by a dataset")
	}
	var previous []byte
	if err := s.store.DB().QueryRowContext(ctx, `SELECT domains_json FROM rule_subscriptions WHERE id=?`, id).Scan(&previous); err != nil {
		return Version{}, err
	}
	domains, err := json.Marshal(patterns)
	if err != nil {
		return Version{}, err
	}
	now := time.Now().UnixMilli()
	if _, err := s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET content_checksum=?,rule_count=?,last_checked_at_ms=?,last_success_at_ms=?,last_error='',updated_at_ms=?,domains_json=? WHERE id=?`, checksum(domains), len(patterns), now, now, now, domains, id); err != nil {
		return Version{}, err
	}
	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET domains_json=?,rule_count=?,updated_at_ms=? WHERE id=?`, previous, item.RuleCount, item.UpdatedAtMS, id)
		return restoreErr
	}
	all, err := s.allRules(ctx)
	if err != nil {
		return Version{}, s.restoreSubscriptionMutation(ctx, Version{}, err, restore)
	}
	return s.publish(ctx, all, adminID, requestID, ip, 0)
}

// ManagedSubscriptions returns subscriptions backed by the managed dataset.
func (s *Service) ManagedSubscriptions(ctx context.Context, dataset string) ([]Subscription, error) {
	items, err := s.Subscriptions(ctx, "", "")
	if err != nil {
		return nil, err
	}
	out := make([]Subscription, 0)
	for _, item := range items {
		if item.ManagedDataset == dataset {
			out = append(out, item)
		}
	}
	return out, nil
}

// SubscriptionUpdateInput is the editable metadata/content of a subscription.
type SubscriptionUpdateInput struct {
	Name                            string `json:"name"`
	SourceURL                       string `json:"source_url"`
	DATCode                         string `json:"dat_code"`
	RefreshIntervalSeconds          int    `json:"refresh_interval_seconds"`
	Enabled                         *bool  `json:"enabled,omitempty"`
	UpstreamGroupID                 string `json:"upstream_group_id,omitempty"`
	Priority                        *int   `json:"priority,omitempty"`
	ExpectedUpstreamRegistryVersion uint64 `json:"expected_upstream_registry_version,omitempty"`
}

// GetSubscription returns one subscription by id.
func (s *Service) GetSubscription(ctx context.Context, id int64) (Subscription, error) {
	return s.subscription(ctx, id)
}

// UpdateSubscription edits an existing subscription in place. URL subscriptions
// re-download when the URL changes; uploaded subscriptions replace content when
// fileBody is provided; managed GeoSet subscriptions use the patterns extracted
// from the saved database. The route binding can be edited at the same time.
func (s *Service) UpdateSubscription(ctx context.Context, id int64, input SubscriptionUpdateInput, fileBody []byte, patterns []string, adminID int64, requestID, ip string) (Subscription, Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.subscription(ctx, id)
	if err != nil {
		return Subscription{}, Version{}, err
	}

	name := truncateRunes(input.Name, 128)
	if name == "" {
		name = current.Name
	}
	if name == "" {
		return Subscription{}, Version{}, errors.New("subscription name must contain 1..128 characters")
	}
	interval := input.RefreshIntervalSeconds
	if interval <= 0 {
		interval = current.RefreshIntervalSeconds
	}
	enabled := current.Enabled
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	datCode := strings.TrimSpace(input.DATCode)
	if datCode == "" {
		datCode = current.DATCode
	}
	sourceURL := current.SourceURL
	contentChecksum := ""
	ruleCount := current.RuleCount
	lastChecked := current.LastCheckedAtMS
	lastSuccess := current.LastSuccessAtMS
	lastError := current.LastError
	var domainsJSON []byte
	if err := s.store.DB().QueryRowContext(ctx, `SELECT content_checksum,domains_json,source_url FROM rule_subscriptions WHERE id=?`, id).Scan(&contentChecksum, &domainsJSON, &sourceURL); err != nil {
		return Subscription{}, Version{}, err
	}

	now := time.Now().UnixMilli()
	if now <= current.UpdatedAtMS {
		now = current.UpdatedAtMS + 1
	}

	// Resolve new content.
	switch {
	case current.ManagedDataset == "geosite":
		if len(patterns) == 0 {
			return Subscription{}, Version{}, errors.New("selected geosite categories contain no usable domains")
		}
		data, err := json.Marshal(patterns)
		if err != nil {
			return Subscription{}, Version{}, err
		}
		domainsJSON = data
		contentChecksum = checksum(data)
		ruleCount = len(patterns)
		lastChecked, lastSuccess, lastError = now, now, ""
	case current.Kind == "url":
		newURL := strings.TrimSpace(input.SourceURL)
		if newURL == "" {
			newURL = current.SourceURL
		}
		if newURL != current.SourceURL {
			body, normalizedURL, err := s.downloadSubscription(ctx, newURL)
			if err != nil {
				return Subscription{}, Version{}, err
			}
			parsed, err := parseSubscriptionBody(body, current.Format, datCode)
			if err != nil {
				return Subscription{}, Version{}, err
			}
			sourceURL = normalizedURL
			domainsJSON, err = json.Marshal(parsed)
			if err != nil {
				return Subscription{}, Version{}, err
			}
			contentChecksum = checksum(body)
			ruleCount = len(parsed)
			lastChecked, lastSuccess, lastError = now, now, ""
		}
	case current.Kind == "upload":
		if len(fileBody) > 0 {
			parsed, err := parseSubscriptionBody(fileBody, current.Format, datCode)
			if err != nil {
				return Subscription{}, Version{}, err
			}
			domainsJSON, err = json.Marshal(parsed)
			if err != nil {
				return Subscription{}, Version{}, err
			}
			contentChecksum = checksum(fileBody)
			ruleCount = len(parsed)
			lastChecked, lastSuccess, lastError = now, now, ""
		}
	}

	// Validate the route binding, ignoring this subscription's old priority.
	groupID := strings.TrimSpace(input.UpstreamGroupID)
	priority := 0
	if input.Priority != nil {
		priority = *input.Priority
	} else if current.Binding != nil {
		priority = current.Binding.Priority
	}
	if current.Category == "route" {
		if groupID == "" && current.Binding != nil {
			groupID = current.Binding.UpstreamGroupID
		}
		if groupID == "" {
			return Subscription{}, Version{}, errors.New("upstream_group_id is required for route subscriptions")
		}
		if err := s.validateBinding(ctx, groupID, priority, input.ExpectedUpstreamRegistryVersion, id); err != nil {
			return Subscription{}, Version{}, err
		}
	}

	var previousChecksum string
	var previousDomains []byte
	var previousSourceURL, previousName, previousDATCode string
	var previousInterval int
	var previousEnabled bool
	var previousRuleCount int
	var previousLastChecked, previousLastSuccess int64
	var previousLastError string
	if err := s.store.DB().QueryRowContext(ctx, `SELECT content_checksum,domains_json,source_url,name,dat_code,refresh_interval_seconds,enabled,rule_count,last_checked_at_ms,last_success_at_ms,last_error FROM rule_subscriptions WHERE id=?`, id).Scan(&previousChecksum, &previousDomains, &previousSourceURL, &previousName, &previousDATCode, &previousInterval, &previousEnabled, &previousRuleCount, &previousLastChecked, &previousLastSuccess, &previousLastError); err != nil {
		return Subscription{}, Version{}, err
	}
	var previousBinding *SubscriptionBinding
	var bindingID int64
	var bindingGroup string
	var bindingPriority int
	var bindingCreated, bindingUpdated int64
	err = s.store.DB().QueryRowContext(ctx, `SELECT id,upstream_group_id,priority,created_at_ms,updated_at_ms FROM subscription_bindings WHERE subscription_id=?`, id).Scan(&bindingID, &bindingGroup, &bindingPriority, &bindingCreated, &bindingUpdated)
	if err == nil {
		previousBinding = &SubscriptionBinding{ID: bindingID, UpstreamGroupID: bindingGroup, Priority: bindingPriority, createdAtMS: bindingCreated, updatedAtMS: bindingUpdated}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, Version{}, err
	}

	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET name=?,source_url=?,dat_code=?,refresh_interval_seconds=?,enabled=?,content_checksum=?,rule_count=?,last_checked_at_ms=?,last_success_at_ms=?,last_error=?,updated_at_ms=?,domains_json=? WHERE id=?`, previousName, previousSourceURL, previousDATCode, previousInterval, previousEnabled, previousChecksum, previousRuleCount, previousLastChecked, previousLastSuccess, previousLastError, current.UpdatedAtMS, previousDomains, id)
		if restoreErr != nil {
			return restoreErr
		}
		_, restoreErr = s.store.DB().ExecContext(ctx, `DELETE FROM subscription_bindings WHERE subscription_id=?`, id)
		if restoreErr != nil || previousBinding == nil {
			return restoreErr
		}
		_, restoreErr = s.store.DB().ExecContext(ctx, `INSERT INTO subscription_bindings(id,subscription_id,upstream_group_id,priority,created_at_ms,updated_at_ms) VALUES(?,?,?,?,?,?)`, previousBinding.ID, id, previousBinding.UpstreamGroupID, previousBinding.Priority, previousBinding.createdAtMS, previousBinding.updatedAtMS)
		return restoreErr
	}

	if _, err := s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET name=?,source_url=?,dat_code=?,refresh_interval_seconds=?,enabled=?,content_checksum=?,rule_count=?,last_checked_at_ms=?,last_success_at_ms=?,last_error=?,updated_at_ms=?,domains_json=? WHERE id=?`, name, sourceURL, datCode, interval, enabled, contentChecksum, ruleCount, lastChecked, lastSuccess, lastError, now, domainsJSON, id); err != nil {
		return Subscription{}, Version{}, err
	}
	if current.Category == "route" {
		if previousBinding != nil {
			if _, err := s.store.DB().ExecContext(ctx, `UPDATE subscription_bindings SET upstream_group_id=?,priority=?,updated_at_ms=? WHERE subscription_id=?`, groupID, priority, now, id); err != nil {
				_ = restore()
				return Subscription{}, Version{}, err
			}
		} else if _, err := s.store.DB().ExecContext(ctx, `INSERT INTO subscription_bindings(subscription_id,upstream_group_id,priority,created_at_ms,updated_at_ms) VALUES(?,?,?,?,?)`, id, groupID, priority, now, now); err != nil {
			_ = restore()
			return Subscription{}, Version{}, err
		}
	}

	all, err := s.allRules(ctx)
	if err != nil {
		return Subscription{}, Version{}, s.restoreSubscriptionMutation(ctx, Version{}, err, restore)
	}
	version, err := s.publish(ctx, all, adminID, requestID, ip, 0)
	if err != nil {
		mutationErr := s.restoreSubscriptionMutation(ctx, version, err, restore)
		if errors.Is(mutationErr, mosdnsclient.ErrUnknown) {
			item, getErr := s.subscription(ctx, id)
			return item, version, errors.Join(mutationErr, getErr)
		}
		return Subscription{}, version, mutationErr
	}
	item, err := s.subscription(ctx, id)
	return item, version, err
}
func (s *Service) RefreshSubscription(ctx context.Context, id int64, adminID int64, requestID, ip string) (Subscription, *Version, error) {
	item, err := s.subscription(ctx, id)
	if err != nil {
		return Subscription{}, nil, err
	}
	if item.Kind != "url" {
		return Subscription{}, nil, errors.New("uploaded subscriptions cannot be refreshed")
	}
	body, normalizedURL, err := s.downloadSubscription(ctx, item.SourceURL)
	if err != nil {
		return Subscription{}, nil, s.subscriptionFailure(ctx, item, err)
	}
	patterns, err := parseSubscriptionBody(body, item.Format, item.DATCode)
	if err != nil {
		return Subscription{}, nil, s.subscriptionFailure(ctx, item, err)
	}
	domains, err := json.Marshal(patterns)
	if err != nil {
		return Subscription{}, nil, s.subscriptionFailure(ctx, item, err)
	}

	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.subscription(ctx, id)
	if err != nil {
		return Subscription{}, nil, err
	}
	if current.UpdatedAtMS != item.UpdatedAtMS {
		return current, nil, mosdnsclient.ErrConflict
	}
	item = current
	now := time.Now().UnixMilli()
	if now <= item.UpdatedAtMS {
		now = item.UpdatedAtMS + 1
	}
	if checksum(body) == sourceChecksum(ctx, s, item.ID) {
		_, err = s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET source_url=?,last_checked_at_ms=?,last_error='',updated_at_ms=? WHERE id=?`, normalizedURL, now, now, item.ID)
		updated, getErr := s.subscription(ctx, item.ID)
		return updated, nil, errors.Join(err, getErr)
	}
	var previousDomains []byte
	if err = s.store.DB().QueryRowContext(ctx, `SELECT domains_json FROM rule_subscriptions WHERE id=?`, item.ID).Scan(&previousDomains); err != nil {
		return Subscription{}, nil, err
	}
	previousChecksum := sourceChecksum(ctx, s, item.ID)
	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET source_url=?,content_checksum=?,rule_count=?,last_checked_at_ms=?,last_success_at_ms=?,last_error=?,updated_at_ms=?,domains_json=? WHERE id=?`, item.SourceURL, previousChecksum, item.RuleCount, item.LastCheckedAtMS, item.LastSuccessAtMS, item.LastError, item.UpdatedAtMS, previousDomains, item.ID)
		return restoreErr
	}
	_, err = s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET source_url=?,content_checksum=?,rule_count=?,last_checked_at_ms=?,last_success_at_ms=?,last_error='',updated_at_ms=?,domains_json=? WHERE id=?`, normalizedURL, checksum(body), len(patterns), now, now, now, domains, item.ID)
	if err != nil {
		return Subscription{}, nil, err
	}
	all, err := s.allRules(ctx)
	if err != nil {
		return Subscription{}, nil, s.restoreSubscriptionMutation(ctx, Version{}, err, restore)
	}
	version, err := s.publish(ctx, all, adminID, requestID, ip, 0)
	if err != nil {
		mutationErr := s.restoreSubscriptionMutation(ctx, version, err, restore)
		if errors.Is(mutationErr, mosdnsclient.ErrUnknown) {
			updated, getErr := s.subscription(ctx, item.ID)
			return updated, &version, errors.Join(mutationErr, getErr)
		}
		return Subscription{}, &version, mutationErr
	}
	updated, getErr := s.subscription(ctx, item.ID)
	return updated, &version, getErr
}

func (s *Service) SetSubscriptionEnabled(ctx context.Context, id int64, enabled bool, adminID int64, requestID, ip string) (Subscription, Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.subscription(ctx, id)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	if item.Enabled == enabled {
		return item, Version{}, nil
	}
	now := time.Now().UnixMilli()
	if now <= item.UpdatedAtMS {
		now = item.UpdatedAtMS + 1
	}
	_, err = s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET enabled=?,updated_at_ms=? WHERE id=?`, enabled, now, id)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET enabled=?,updated_at_ms=? WHERE id=?`, item.Enabled, item.UpdatedAtMS, id)
		return restoreErr
	}
	all, err := s.allRules(ctx)
	if err != nil {
		return Subscription{}, Version{}, s.restoreSubscriptionMutation(ctx, Version{}, err, restore)
	}
	version, err := s.publish(ctx, all, adminID, requestID, ip, 0)
	if err != nil {
		mutationErr := s.restoreSubscriptionMutation(ctx, version, err, restore)
		if errors.Is(mutationErr, mosdnsclient.ErrUnknown) {
			updated, getErr := s.subscription(ctx, id)
			return updated, version, errors.Join(mutationErr, getErr)
		}
		return Subscription{}, version, mutationErr
	}
	updated, getErr := s.subscription(ctx, id)
	return updated, version, errors.Join(err, getErr)
}

func (s *Service) DeleteSubscription(ctx context.Context, id int64, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.subscription(ctx, id)
	if err != nil {
		return Version{}, err
	}
	var domains []byte
	if err = s.store.DB().QueryRowContext(ctx, `SELECT domains_json FROM rule_subscriptions WHERE id=?`, id).Scan(&domains); err != nil {
		return Version{}, err
	}
	var contentChecksum string
	if err = s.store.DB().QueryRowContext(ctx, `SELECT content_checksum FROM rule_subscriptions WHERE id=?`, id).Scan(&contentChecksum); err != nil {
		return Version{}, err
	}
	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `INSERT INTO rule_subscriptions(id,category,action,kind,format,dat_code,managed_dataset,name,source_url,refresh_interval_seconds,enabled,content_checksum,rule_count,last_checked_at_ms,last_success_at_ms,last_error,created_at_ms,updated_at_ms,domains_json) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, item.ID, item.Category, item.Action, item.Kind, item.Format, item.DATCode, item.ManagedDataset, item.Name, item.SourceURL, item.RefreshIntervalSeconds, item.Enabled, contentChecksum, item.RuleCount, item.LastCheckedAtMS, item.LastSuccessAtMS, item.LastError, item.CreatedAtMS, item.UpdatedAtMS, domains)
		if restoreErr == nil && item.Binding != nil {
			_, restoreErr = s.store.DB().ExecContext(ctx, `INSERT INTO subscription_bindings(id,subscription_id,upstream_group_id,priority,created_at_ms,updated_at_ms) VALUES(?,?,?,?,?,?)`, item.Binding.ID, item.ID, item.Binding.UpstreamGroupID, item.Binding.Priority, item.Binding.createdAtMS, item.Binding.updatedAtMS)
		}
		return restoreErr
	}
	_, err = s.store.DB().ExecContext(ctx, `DELETE FROM rule_subscriptions WHERE id=?`, id)
	if err != nil {
		return Version{}, err
	}
	all, err := s.allRules(ctx)
	if err != nil {
		return Version{}, s.restoreSubscriptionMutation(ctx, Version{}, err, restore)
	}
	version, err := s.publish(ctx, all, adminID, requestID, ip, 0)
	if err != nil {
		return version, s.restoreSubscriptionMutation(ctx, version, err, restore)
	}
	return version, nil
}

func (s *Service) RefreshDue(ctx context.Context) {
	items, err := s.Subscriptions(ctx, "", "")
	if err != nil {
		return
	}
	now := time.Now().UnixMilli()
	for _, item := range items {
		if item.Kind == "url" && item.Enabled && now-item.LastCheckedAtMS >= int64(item.RefreshIntervalSeconds)*1000 {
			_, _, _ = s.RefreshSubscription(ctx, item.ID, 0, "subscription_refresh", "")
		}
	}
}

func (s *Service) subscriptionSets(ctx context.Context) ([]mosdnsclient.SubscriptionSet, error) {
	rows, err := s.store.DB().QueryContext(ctx, `SELECT s.id,s.name,s.category,s.action,s.enabled,s.domains_json,b.id,COALESCE(b.upstream_group_id,''),COALESCE(b.priority,100) FROM rule_subscriptions s LEFT JOIN subscription_bindings b ON b.subscription_id=s.id ORDER BY COALESCE(b.priority,100),s.id`)
	if err != nil {
		return nil, err
	}
	type sourceRow struct {
		id                     int64
		name, category, action string
		enabled                bool
		raw                    []byte
		bindingID              sql.NullInt64
		upstreamGroupID        string
		priority               int
	}
	sources := make([]sourceRow, 0)
	for rows.Next() {
		var source sourceRow
		if err := rows.Scan(&source.id, &source.name, &source.category, &source.action, &source.enabled, &source.raw, &source.bindingID, &source.upstreamGroupID, &source.priority); err != nil {
			_ = rows.Close()
			return nil, err
		}
		sources = append(sources, source)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	sets := make([]mosdnsclient.SubscriptionSet, 0, len(sources))
	for _, source := range sources {
		if !source.enabled {
			continue
		}
		if source.category == "route" && !source.bindingID.Valid {
			return nil, errors.New("route subscription has no binding")
		}
		var domains []string
		if err := json.Unmarshal(source.raw, &domains); err != nil {
			return nil, errors.New("subscription domains are invalid")
		}
		if len(domains) == 0 {
			continue
		}
		sort.Strings(domains)
		set := mosdnsclient.SubscriptionSet{SourceID: source.id, SourceName: source.name, Category: source.category, Action: source.action, Priority: 100, Domains: domains}
		if source.category == "route" {
			set.BindingID = source.bindingID.Int64
			set.UpstreamGroupID = source.upstreamGroupID
			set.Priority = source.priority
		}
		sets = append(sets, set)
	}
	return sets, nil
}

func (s *Service) subscription(ctx context.Context, id int64) (Subscription, error) {
	var item Subscription
	var bindingID sql.NullInt64
	var group string
	var priority int
	var bindingCreatedAtMS, bindingUpdatedAtMS int64
	err := s.store.DB().QueryRowContext(ctx, `SELECT s.id,s.category,s.action,s.kind,s.format,s.dat_code,s.managed_dataset,s.name,s.source_url,s.refresh_interval_seconds,s.enabled,s.rule_count,s.last_checked_at_ms,s.last_success_at_ms,s.last_error,s.created_at_ms,s.updated_at_ms,b.id,COALESCE(b.upstream_group_id,''),COALESCE(b.priority,0),COALESCE(b.created_at_ms,0),COALESCE(b.updated_at_ms,0) FROM rule_subscriptions s LEFT JOIN subscription_bindings b ON b.subscription_id=s.id WHERE s.id=?`, id).Scan(&item.ID, &item.Category, &item.Action, &item.Kind, &item.Format, &item.DATCode, &item.ManagedDataset, &item.Name, &item.SourceURL, &item.RefreshIntervalSeconds, &item.Enabled, &item.RuleCount, &item.LastCheckedAtMS, &item.LastSuccessAtMS, &item.LastError, &item.CreatedAtMS, &item.UpdatedAtMS, &bindingID, &group, &priority, &bindingCreatedAtMS, &bindingUpdatedAtMS)
	if err == nil && bindingID.Valid {
		item.Binding = &SubscriptionBinding{ID: bindingID.Int64, UpstreamGroupID: group, Priority: priority, createdAtMS: bindingCreatedAtMS, updatedAtMS: bindingUpdatedAtMS}
	}
	return item, err
}

func (s *Service) UpdateSubscriptionBinding(ctx context.Context, id int64, input BindingInput, adminID int64, requestID, ip string) (Subscription, Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	item, err := s.subscription(ctx, id)
	if err != nil {
		return Subscription{}, Version{}, err
	}
	if item.Category != "route" || item.Binding == nil {
		return Subscription{}, Version{}, errors.New("subscription is not a route subscription")
	}
	if err := s.validateBinding(ctx, input.UpstreamGroupID, input.Priority, input.ExpectedUpstreamRegistryVersion, item.ID); err != nil {
		return Subscription{}, Version{}, err
	}
	if item.Binding.UpstreamGroupID == strings.TrimSpace(input.UpstreamGroupID) && item.Binding.Priority == input.Priority {
		return item, Version{}, nil
	}
	now := time.Now().UnixMilli()
	if _, err = s.store.DB().ExecContext(ctx, `UPDATE subscription_bindings SET upstream_group_id=?,priority=?,updated_at_ms=? WHERE subscription_id=?`, strings.TrimSpace(input.UpstreamGroupID), input.Priority, now, id); err != nil {
		return Subscription{}, Version{}, err
	}
	restore := func() error {
		_, restoreErr := s.store.DB().ExecContext(ctx, `UPDATE subscription_bindings SET upstream_group_id=?,priority=?,updated_at_ms=? WHERE subscription_id=?`, item.Binding.UpstreamGroupID, item.Binding.Priority, item.Binding.updatedAtMS, id)
		return restoreErr
	}
	all, err := s.allRules(ctx)
	var version Version
	if err == nil {
		version, err = s.publish(ctx, all, adminID, requestID, ip, 0)
	}
	if err != nil {
		mutationErr := s.restoreSubscriptionMutation(ctx, version, err, restore)
		if errors.Is(mutationErr, mosdnsclient.ErrUnknown) {
			updated, getErr := s.subscription(ctx, id)
			return updated, version, errors.Join(mutationErr, getErr)
		}
		return Subscription{}, version, mutationErr
	}
	updated, getErr := s.subscription(ctx, id)
	return updated, version, getErr
}

// restoreSubscriptionMutation compensates source-table writes only when the
// runtime is known not to have adopted the candidate. Ambiguous outcomes keep
// the desired source state so reconcile can converge forward without a split.
func (s *Service) restoreSubscriptionMutation(ctx context.Context, candidate Version, cause error, restore func() error) error {
	if candidate.Version == 0 {
		return errors.Join(cause, restore())
	}
	var checksum, status, errorCode string
	var previous sql.NullInt64
	rowErr := s.store.DB().QueryRowContext(ctx, `SELECT checksum,status,COALESCE(error_code,''),previous_version FROM rule_versions WHERE version=?`, candidate.Version).Scan(&checksum, &status, &errorCode, &previous)
	if rowErr != nil {
		return errors.Join(cause, mosdnsclient.ErrUnknown)
	}
	failedBeforeApply := status == statusFailed && (errorCode == "VALIDATION_FAILED" || errorCode == "CHECKSUM_MISMATCH" || errorCode == "APPLY_FAILED" || errorCode == "APPLY_TIMEOUT_NOT_APPLIED")
	runtime, statusErr := s.mosdns.Status(ctx)
	if statusErr == nil && runtime.SnapshotVersion == candidate.Version && runtime.Checksum == checksum {
		return errors.Join(cause, mosdnsclient.ErrUnknown)
	}
	if failedBeforeApply || (statusErr == nil && previous.Valid && runtime.SnapshotVersion == uint64(previous.Int64)) {
		return errors.Join(cause, restore())
	}
	return errors.Join(cause, mosdnsclient.ErrUnknown)
}

func (s *Service) validateSubscriptionBinding(ctx context.Context, input SubscriptionInput) error {
	if input.Category == "access" {
		if strings.TrimSpace(input.UpstreamGroupID) != "" || input.Priority != nil || input.ExpectedUpstreamRegistryVersion != nil {
			return errors.New("access subscriptions must not include a binding")
		}
		return nil
	}
	if input.Priority == nil || input.ExpectedUpstreamRegistryVersion == nil || strings.TrimSpace(input.UpstreamGroupID) == "" {
		return errors.New("route subscriptions require upstream_group_id, priority, and expected_upstream_registry_version")
	}
	return s.validateBinding(ctx, input.UpstreamGroupID, *input.Priority, *input.ExpectedUpstreamRegistryVersion, 0)
}

func (s *Service) validateBinding(ctx context.Context, groupID string, priority int, expectedVersion uint64, excludeSubscriptionID int64) error {
	if priority < 0 || priority > 1000 {
		return errors.New("priority must be between 0 and 1000")
	}
	registry, err := s.mosdns.RegistryStatus(ctx)
	if err != nil {
		return err
	}
	if registry.Version != expectedVersion {
		return mosdnsclient.ErrConflict
	}
	groupID = strings.TrimSpace(groupID)
	groupOK := false
	for _, group := range registry.Groups {
		if group.ID == groupID && group.Enabled {
			groupOK = true
			break
		}
	}
	if !groupOK {
		return errors.New("upstream group must exist and be enabled")
	}
	// Execution order must be unique across manual route rules and subscription
	// bindings; otherwise config order falls back to database IDs.
	used := make(map[int]string)
	rows, err := s.store.DB().QueryContext(ctx, `SELECT priority,pattern FROM domain_rules WHERE category='route' AND action='upstream'`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var usedPriority int
		var pattern string
		if err := rows.Scan(&usedPriority, &pattern); err != nil {
			rows.Close()
			return err
		}
		used[usedPriority] = "路由规则 " + pattern
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	subRows, err := s.store.DB().QueryContext(ctx, `SELECT b.priority,s.name FROM subscription_bindings b JOIN rule_subscriptions s ON s.id=b.subscription_id WHERE s.category='route' AND s.action='upstream' AND b.subscription_id<>?`, excludeSubscriptionID)
	if err != nil {
		return err
	}
	for subRows.Next() {
		var usedPriority int
		var name string
		if err := subRows.Scan(&usedPriority, &name); err != nil {
			subRows.Close()
			return err
		}
		used[usedPriority] = "订阅源 " + name
	}
	if err := subRows.Err(); err != nil {
		subRows.Close()
		return err
	}
	subRows.Close()
	if owner, exists := used[priority]; exists {
		return fmt.Errorf("执行顺序 %d 已被%s使用；路由规则和订阅源的执行顺序必须唯一", priority, owner)
	}
	return nil
}

func (s *Service) subscriptionFailure(ctx context.Context, item Subscription, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.subscription(ctx, item.ID)
	if err != nil {
		return errors.Join(cause, err)
	}
	if current.UpdatedAtMS != item.UpdatedAtMS {
		return errors.Join(cause, mosdnsclient.ErrConflict)
	}
	now := time.Now().UnixMilli()
	if now <= item.UpdatedAtMS {
		now = item.UpdatedAtMS + 1
	}
	_, err = s.store.DB().ExecContext(ctx, `UPDATE rule_subscriptions SET last_checked_at_ms=?,last_error=?,updated_at_ms=? WHERE id=?`, now, truncateError(cause), now, item.ID)
	return errors.Join(cause, err)
}

func validateSubscriptionInput(input SubscriptionInput, kind string) error {
	if !validAction(input.Category, input.Action) || input.Category == "logging" {
		return errors.New("invalid subscription category/action")
	}
	if strings.TrimSpace(input.Name) == "" || len([]rune(input.Name)) > 128 {
		return errors.New("subscription name must contain 1..128 characters")
	}
	if kind == "url" && strings.TrimSpace(input.SourceURL) == "" {
		return errors.New("subscription source_url is required")
	}
	format := normalizedFormat(input.Format)
	if format != "text" && format != "dat" {
		return errors.New("subscription format must be text or dat")
	}
	if format == "dat" && len(splitDATCodes(input.DATCode)) == 0 {
		return errors.New("dat_code is required for DAT subscriptions (e.g. cn, geolocation-!cn)")
	}
	if time.Duration(input.RefreshIntervalSeconds)*time.Second < minRefreshInterval || time.Duration(input.RefreshIntervalSeconds)*time.Second > maxRefreshInterval {
		return errors.New("refresh_interval_seconds must be between 900 and 2592000")
	}
	return nil
}

// normalizedFormat returns the effective subscription format.
func normalizedFormat(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "dat":
		return "dat"
	default:
		return "text"
	}
}

// splitDATCodes accepts comma/space separated geosite category codes.
func splitDATCodes(spec string) []string {
	fields := strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ' ' || r == ';' || r == '\t' || r == '\n' })
	out := make([]string, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		code := strings.TrimSpace(field)
		if code == "" {
			continue
		}
		if _, dup := seen[code]; dup {
			continue
		}
		seen[code] = struct{}{}
		out = append(out, code)
	}
	return out
}

// parseSubscriptionBody parses a text domain list or a v2ray geosite .dat file.
func parseSubscriptionBody(body []byte, format, datCode string) ([]string, error) {
	if normalizedFormat(format) == "dat" {
		codes := splitDATCodes(datCode)
		if len(codes) == 0 {
			return nil, errors.New("dat_code is required for DAT subscriptions")
		}
		return parseGeoSiteDAT(body, codes)
	}
	return parseTextSubscription(body)
}

func parseTextSubscription(body []byte) ([]string, error) {
	if len(body) == 0 || len(body) > maxSubscriptionSize {
		return nil, errors.New("subscription file must contain 1..20971520 bytes")
	}
	lines := strings.Split(string(body), "\n")
	flexible := false
	for _, raw := range lines {
		if isFlexibleSubscriptionLine(raw) {
			flexible = true
			break
		}
	}
	seen := map[string]bool{}
	patterns := []string{}
	for lineNo, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") || strings.HasPrefix(line, "//") {
			continue
		}
		candidates := extractDomainPatterns(line)
		if len(candidates) == 0 {
			if flexible {
				continue
			}
			pattern, err := normalize(line, "domain")
			if err != nil {
				return nil, fmt.Errorf("invalid subscription domain at line %d: %w", lineNo+1, err)
			}
			candidates = []string{pattern}
		}
		for _, candidate := range candidates {
			pattern, err := normalize(candidate, "domain")
			if err != nil {
				if flexible {
					continue
				}
				return nil, fmt.Errorf("invalid subscription domain at line %d: %w", lineNo+1, err)
			}
			if !seen[pattern] {
				seen[pattern] = true
				patterns = append(patterns, pattern)
			}
		}
	}
	if len(patterns) == 0 {
		return nil, errors.New("subscription file contains no domains")
	}
	return patterns, nil
}

// isFlexibleSubscriptionLine detects hosts files and Adblock-style filter lists,
// which need per-line extraction instead of strict "one domain per line" mode.
func isFlexibleSubscriptionLine(line string) bool {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
		return false
	}
	if strings.HasPrefix(line, "||") || strings.HasPrefix(line, "|") || strings.HasPrefix(line, "@@") {
		return true
	}
	if strings.Contains(line, "##") || strings.Contains(line, "#@#") {
		return true
	}
	fields := strings.Fields(line)
	if len(fields) >= 2 {
		if _, err := netip.ParseAddr(fields[0]); err == nil {
			return true
		}
	}
	return false
}

// extractDomainPatterns extracts domain candidates from hosts/Adblock lines.
func extractDomainPatterns(line string) []string {
	if index := strings.IndexByte(line, '#'); index >= 0 {
		line = strings.TrimSpace(line[:index])
	}
	if line == "" || strings.HasPrefix(line, "!") || strings.HasPrefix(line, "@@") {
		return nil
	}
	if strings.Contains(line, "##") || strings.Contains(line, "#@#") || strings.HasPrefix(line, "/") {
		return nil
	}
	fields := strings.Fields(line)
	if len(fields) >= 2 {
		if _, err := netip.ParseAddr(fields[0]); err == nil {
			out := make([]string, 0, len(fields)-1)
			for _, domain := range fields[1:] {
				out = append(out, domain)
			}
			return out
		}
	}
	value := strings.TrimSpace(line)
	if index := strings.IndexByte(value, '$'); index >= 0 {
		value = value[:index]
	}
	value = strings.TrimPrefix(value, "||")
	value = strings.TrimPrefix(value, "|")
	value = strings.TrimSuffix(value, "^")
	value = strings.TrimSuffix(value, "|")
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "*|/") || strings.Contains(value, "^") {
		return nil
	}
	return []string{value}
}

func (s *Service) downloadSubscription(ctx context.Context, sourceURL string) ([]byte, string, error) {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(sourceURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return nil, "", errors.New("subscription source_url must be an HTTP(S) URL without credentials")
	}
	transport := &http.Transport{
		DialContext:            s.safeSubscriptionDialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  10 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		ForceAttemptHTTP2:      true,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{
		Timeout:   20 * time.Second,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("subscription redirect limit exceeded")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return errors.New("unsupported subscription redirect scheme")
			}
			if req.URL.User != nil {
				return errors.New("subscription redirect must not contain credentials")
			}
			if req.URL.Scheme == "http" && len(via) > 0 && via[len(via)-1].URL.Scheme == "https" {
				return errors.New("subscription redirect downgraded to http")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "text/plain")
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("download subscription: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("download subscription: HTTP %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSubscriptionSize+1))
	if err != nil {
		return nil, "", fmt.Errorf("read subscription: %w", err)
	}
	if len(body) == 0 || len(body) > maxSubscriptionSize {
		return nil, "", errors.New("subscription file must contain 1..20971520 bytes")
	}
	return body, resp.Request.URL.String(), nil
}

// safeSubscriptionDialContext 在拨号前解析目标地址并拒绝回环/私网/链路本地/元数据地址，
// 防止管理员可控的订阅 URL 变成访问 controller 内网服务的 SSRF 入口。
func (s *Service) safeSubscriptionDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("split subscription address: %w", err)
	}
	if !s.AllowPrivateSubscriptions && port != "80" && port != "443" {
		return nil, fmt.Errorf("subscription port %s is not allowed", port)
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve subscription host: %w", err)
	}
	var lastErr error
	for _, addr := range addrs {
		if !s.AllowPrivateSubscriptions && !isPublicSubscriptionAddr(addr) {
			lastErr = fmt.Errorf("subscription host %s resolves to a blocked address", host)
			continue
		}
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
		if dialErr == nil {
			return connection, nil
		}
		lastErr = dialErr
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("subscription host %s has no usable address", host)
	}
	return nil, lastErr
}

// isPublicSubscriptionAddr 判断地址是否可作为默认订阅源目标（非内网/回环/链路本地/保留段）。
func isPublicSubscriptionAddr(addr netip.Addr) bool {
	if !addr.IsValid() || addr.IsUnspecified() || addr.IsLoopback() || addr.IsMulticast() ||
		addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsPrivate() {
		return false
	}
	if addr.Is4() {
		octets := addr.As4()
		// 100.64.0.0/10 (CGNAT / 云主机内部地址段)
		if octets[0] == 100 && octets[1]&0xC0 == 64 {
			return false
		}
	}
	return true
}

func checksum(value []byte) string {
	sum := sha256.Sum256(value)
	return "sha256:" + hex.EncodeToString(sum[:])
}
func sourceChecksum(ctx context.Context, s *Service, id int64) string {
	var value string
	_ = s.store.DB().QueryRowContext(ctx, `SELECT content_checksum FROM rule_subscriptions WHERE id=?`, id).Scan(&value)
	return value
}
func subscriptionSource(id int64) string { return fmt.Sprintf("subscription:%d", id) }
func truncateError(err error) string {
	value := err.Error()
	runes := []rune(value)
	if len(runes) > 500 {
		return string(runes[:500])
	}
	return value
}
