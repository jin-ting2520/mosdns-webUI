// Package rules owns complete snapshot generation. It never applies runtime patches.
package rules

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/managed-dns/controller/internal/coordination"
	"github.com/managed-dns/controller/internal/mosdnsclient"
	"github.com/managed-dns/controller/internal/storage"
	"golang.org/x/net/idna"
)

const (
	statusPending    = "pending"
	statusUnknown    = "unknown"
	statusActive     = "active"
	statusSuperseded = "superseded"
	statusFailed     = "failed"
)

var ErrRuleConflict = errors.New("rule changed since it was loaded")

type Rule struct {
	ID                              int64    `json:"id"`
	Category                        string   `json:"category"`
	Action                          string   `json:"action"`
	UpstreamGroupID                 string   `json:"upstream_group_id,omitempty"`
	MatchType                       string   `json:"match_type"`
	Pattern                         string   `json:"pattern"`
	Priority                        int      `json:"priority"`
	Source                          string   `json:"source"`
	Comment                         string   `json:"comment"`
	Enabled                         bool     `json:"enabled"`
	CreatedAtMS                     int64    `json:"created_at_ms"`
	UpdatedAtMS                     int64    `json:"updated_at_ms"`
	ExpectedUpstreamRegistryVersion *uint64  `json:"expected_upstream_registry_version,omitempty"`
	IPv4Addresses                   []string `json:"ipv4_addresses,omitempty"`
	IPv6Addresses                   []string `json:"ipv6_addresses,omitempty"`
	TTL                             uint32   `json:"ttl,omitempty"`
}
type Version struct {
	Version     uint64 `json:"version"`
	Checksum    string `json:"checksum"`
	Status      string `json:"status"`
	RuleCount   int    `json:"rule_count"`
	CreatedAtMS int64  `json:"created_at_ms"`
	ErrorCode   string `json:"error_code,omitempty"`
}
type Service struct {
	store    *storage.Store
	mosdns   mosdnsclient.Client
	mu       sync.Mutex
	bindings *coordination.UpstreamBindings
	// AllowPrivateSubscriptions 允许订阅 URL 解析到私网/回环地址。
	// 默认关闭：controller 位于内网，必须避免管理员可控 URL 造成 SSRF。
	AllowPrivateSubscriptions bool
}

func New(store *storage.Store, client mosdnsclient.Client, locks ...*coordination.UpstreamBindings) *Service {
	bindings := &coordination.UpstreamBindings{}
	if len(locks) > 0 && locks[0] != nil {
		bindings = locks[0]
	}
	return &Service{store: store, mosdns: client, bindings: bindings}
}
func (s *Service) List(ctx context.Context) ([]Rule, error) {
	return s.list(ctx, ` WHERE source NOT LIKE 'subscription:%'`)
}
func (s *Service) allRules(ctx context.Context) ([]Rule, error) {
	return s.list(ctx, ` WHERE source NOT LIKE 'subscription:%'`)
}
func (s *Service) list(ctx context.Context, filter string) ([]Rule, error) {
	rows, err := s.store.DB().QueryContext(ctx, `SELECT id,category,action,COALESCE(upstream_group_id,''),match_type,pattern,priority,source,comment,enabled,created_at_ms,updated_at_ms,ipv4_addresses_json,ipv6_addresses_json,ttl FROM domain_rules`+filter+` ORDER BY category,priority ASC,match_type,normalized_pattern,id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// 列表 API 必须序列化为空数组而非 null，避免客户端无法按数组渲染空状态。
	out := make([]Rule, 0)
	for rows.Next() {
		var r Rule
		var ipv4JSON, ipv6JSON []byte
		if err := rows.Scan(&r.ID, &r.Category, &r.Action, &r.UpstreamGroupID, &r.MatchType, &r.Pattern, &r.Priority, &r.Source, &r.Comment, &r.Enabled, &r.CreatedAtMS, &r.UpdatedAtMS, &ipv4JSON, &ipv6JSON, &r.TTL); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(ipv4JSON, &r.IPv4Addresses); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(ipv6JSON, &r.IPv6Addresses); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
func (s *Service) Create(ctx context.Context, r Rule, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if isSubscriptionRule(r) {
		return Version{}, errors.New("subscription rules must be managed through their source")
	}
	if err := s.validateRouteWrite(ctx, []Rule{r}); err != nil {
		return Version{}, err
	}
	if err := s.validateRoutePriorityUnique(ctx, []Rule{r}, 0); err != nil {
		return Version{}, err
	}
	rules, err := s.allRules(ctx)
	if err != nil {
		return Version{}, err
	}
	id, err := s.nextRuleID(ctx)
	if err != nil {
		return Version{}, err
	}
	r.ID = id
	r.CreatedAtMS = time.Now().UnixMilli()
	r.UpdatedAtMS = r.CreatedAtMS
	if r.Source == "" {
		r.Source = "manual"
	}
	rules = append(rules, r)
	return s.publish(ctx, rules, adminID, requestID, ip, 0)
}
func (s *Service) Update(ctx context.Context, id int64, patch Rule, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	rules, err := s.allRules(ctx)
	if err != nil {
		return Version{}, err
	}
	if err := s.validateRouteWrite(ctx, []Rule{patch}); err != nil {
		return Version{}, err
	}
	if err := s.validateRoutePriorityUnique(ctx, []Rule{patch}, id); err != nil {
		return Version{}, err
	}
	found := false
	for i := range rules {
		if rules[i].ID == id {
			if isSubscriptionRule(rules[i]) {
				return Version{}, errors.New("subscription rules must be managed through their source")
			}
			if patch.UpdatedAtMS == 0 || patch.UpdatedAtMS != rules[i].UpdatedAtMS {
				return Version{}, ErrRuleConflict
			}
			patch.ID = id
			patch.CreatedAtMS = rules[i].CreatedAtMS
			patch.UpdatedAtMS = time.Now().UnixMilli()
			if patch.UpdatedAtMS <= rules[i].UpdatedAtMS {
				patch.UpdatedAtMS = rules[i].UpdatedAtMS + 1
			}
			if patch.Source == "" {
				patch.Source = rules[i].Source
			}
			rules[i] = patch
			found = true
		}
	}
	if !found {
		return Version{}, sql.ErrNoRows
	}
	return s.publish(ctx, rules, adminID, requestID, ip, 0)
}
func (s *Service) Delete(ctx context.Context, id int64, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	rules, err := s.allRules(ctx)
	if err != nil {
		return Version{}, err
	}
	out := rules[:0]
	found := false
	for _, r := range rules {
		if r.ID == id {
			if isSubscriptionRule(r) {
				return Version{}, errors.New("subscription rules must be managed through their source")
			}
			found = true
			continue
		}
		out = append(out, r)
	}
	if !found {
		return Version{}, sql.ErrNoRows
	}
	return s.publish(ctx, out, adminID, requestID, ip, 0)
}
func (s *Service) Rollback(ctx context.Context, from uint64, expectedRegistryVersion *uint64, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	var encodedRules []byte
	if err := s.store.DB().QueryRowContext(ctx, `SELECT rules_json FROM rule_versions WHERE version=?`, from).Scan(&encodedRules); err != nil {
		return Version{}, err
	}
	var rules []Rule
	if err := json.Unmarshal(encodedRules, &rules); err != nil {
		return Version{}, err
	}
	if hasRouteRules(rules) && expectedRegistryVersion == nil {
		return Version{}, errors.New("route rollback requires expected_upstream_registry_version")
	}
	if err := s.validateRouteTargets(ctx, rules, expectedRegistryVersion); err != nil {
		return Version{}, err
	}
	return s.publish(ctx, rules, adminID, requestID, ip, from)
}
func (s *Service) Versions(ctx context.Context) ([]Version, error) {
	rows, err := s.store.DB().QueryContext(ctx, `SELECT version,checksum,status,rule_count,created_at_ms,COALESCE(error_code,'') FROM rule_versions ORDER BY version DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// 与规则列表保持一致：没有发布历史时返回 []，不返回 JSON null。
	out := make([]Version, 0)
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.Version, &v.Checksum, &v.Status, &v.RuleCount, &v.CreatedAtMS, &v.ErrorCode); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
func (s *Service) Test(ctx context.Context, qname string) (any, error) {
	return s.mosdns.Match(ctx, qname)
}
func (s *Service) Version(ctx context.Context, version uint64) (mosdnsclient.Snapshot, error) {
	var raw []byte
	if err := s.store.DB().QueryRowContext(ctx, `SELECT snapshot_json FROM rule_versions WHERE version=?`, version).Scan(&raw); err != nil {
		return mosdnsclient.Snapshot{}, err
	}
	var value mosdnsclient.Snapshot
	return value, json.Unmarshal(raw, &value)
}
func (s *Service) Batch(ctx context.Context, operation string, ids []int64, expectedRegistryVersion *uint64, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) == 0 {
		return Version{}, errors.New("ids must not be empty")
	}
	rules, err := s.allRules(ctx)
	if err != nil {
		return Version{}, err
	}
	selected := map[int64]bool{}
	for _, id := range ids {
		selected[id] = true
	}
	found := 0
	selectedRoutes := make([]Rule, 0)
	out := rules[:0]
	for _, r := range rules {
		if !selected[r.ID] {
			out = append(out, r)
			continue
		}
		if isSubscriptionRule(r) {
			return Version{}, errors.New("subscription rules must be managed through their source")
		}
		found++
		if r.Category == "route" {
			selectedRoutes = append(selectedRoutes, r)
		}
		switch operation {
		case "enable":
			r.Enabled = true
			out = append(out, r)
		case "disable":
			r.Enabled = false
			out = append(out, r)
		case "delete":
		default:
			return Version{}, errors.New("unsupported batch operation")
		}
	}
	if found != len(selected) {
		return Version{}, sql.ErrNoRows
	}
	if len(selectedRoutes) != 0 {
		if expectedRegistryVersion == nil {
			return Version{}, errors.New("route batch operations require expected_upstream_registry_version")
		}
		if err := s.validateRouteTargets(ctx, selectedRoutes, expectedRegistryVersion); err != nil {
			return Version{}, err
		}
	}
	return s.publish(ctx, out, adminID, requestID, ip, 0)
}
func (s *Service) Import(ctx context.Context, incoming []Rule, adminID int64, requestID, ip string) (Version, error) {
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.allRules(ctx)
	if err != nil {
		return Version{}, err
	}
	if err := s.validateRouteWrite(ctx, incoming); err != nil {
		return Version{}, err
	}
	if err := s.validateRoutePriorityUnique(ctx, incoming, 0); err != nil {
		return Version{}, err
	}
	ids, err := s.reserveRuleIDs(ctx, len(incoming))
	if err != nil {
		return Version{}, err
	}
	for i := range incoming {
		if isSubscriptionRule(incoming[i]) {
			return Version{}, errors.New("subscription rules must be managed through their source")
		}
		incoming[i].ID = ids[i]
		now := time.Now().UnixMilli()
		incoming[i].CreatedAtMS = now
		incoming[i].UpdatedAtMS = now
		if incoming[i].Source == "" {
			incoming[i].Source = "import"
		}
		current = append(current, incoming[i])
	}
	return s.publish(ctx, current, adminID, requestID, ip, 0)
}

// Reconcile 只根据运行时 status 收敛 PENDING/UNKNOWN，绝不覆盖未知的更高版本。
// ReplaceSourceRules replaces every rule generated by source with the given set
// and publishes one new snapshot. Manual/imported rules always win over a
// generated answer rule for the same domain (returned in skipped). It is used by
// the IP-preference feature to maintain Cloudflare/GitHub answer rules.
func (s *Service) ReplaceSourceRules(ctx context.Context, source string, generated []Rule, adminID int64, requestID, ip string) (Version, int, []string, error) {
	if strings.TrimSpace(source) == "" {
		return Version{}, 0, nil, errors.New("rule source is required")
	}
	s.bindings.Lock()
	defer s.bindings.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	all, err := s.allRules(ctx)
	if err != nil {
		return Version{}, 0, nil, err
	}
	manualAnswer := make(map[string]struct{})
	kept := make([]Rule, 0, len(all))
	removed := 0
	for _, rule := range all {
		if strings.HasPrefix(rule.Source, source) {
			removed++
			continue
		}
		if rule.Category == "answer" {
			if normalized, normErr := normalize(rule.Pattern, rule.MatchType); normErr == nil {
				manualAnswer[rule.MatchType+"\x00"+normalized] = struct{}{}
			}
		}
		kept = append(kept, rule)
	}

	now := time.Now().UnixMilli()
	applied := 0
	skipped := make([]string, 0)
	seen := make(map[string]struct{})
	for _, rule := range generated {
		rule.Source = source
		if rule.Category != "answer" || rule.Action != "static" || rule.MatchType != "full" {
			return Version{}, applied, skipped, errors.New("generated rules must be full-match static answer rules")
		}
		normalized, normErr := normalize(rule.Pattern, rule.MatchType)
		if normErr != nil {
			skipped = append(skipped, rule.Pattern)
			continue
		}
		key := rule.MatchType + "\x00" + normalized
		if _, conflict := manualAnswer[key]; conflict {
			skipped = append(skipped, rule.Pattern)
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		ids, idErr := s.reserveRuleIDs(ctx, 1)
		if idErr != nil {
			return Version{}, applied, skipped, idErr
		}
		rule.ID = ids[0]
		rule.Pattern = normalized
		rule.CreatedAtMS = now
		rule.UpdatedAtMS = now
		rule.Enabled = true
		kept = append(kept, rule)
		applied++
	}
	if applied == 0 && removed == 0 {
		return Version{}, 0, skipped, nil
	}
	version, err := s.publish(ctx, kept, adminID, requestID, ip, 0)
	return version, applied, skipped, err
}

func (s *Service) Reconcile(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runtime, err := s.mosdns.Status(ctx)
	if err != nil {
		return "", err
	}
	var version uint64
	var checksum, status string
	err = s.store.DB().QueryRowContext(ctx, `SELECT version,checksum,status FROM rule_versions WHERE status IN ('pending','unknown') AND version=?`, runtime.SnapshotVersion).Scan(&version, &checksum, &status)
	if err == nil && checksum == runtime.Checksum {
		sets, err := s.subscriptionSets(ctx)
		if err != nil {
			return "matched_candidate", err
		}
		if err := s.finalize(ctx, version); err != nil {
			return "matched_candidate", err
		}
		candidate, err := s.Version(ctx, version)
		if err != nil {
			return "matched_candidate", err
		}
		if subscriptionSetsEqual(candidate.SubscriptionSets, sets) {
			return "matched_candidate", nil
		}
		current, err := s.allRules(ctx)
		if err != nil {
			return "matched_candidate", err
		}
		_, err = s.publish(ctx, current, 0, "reconcile_candidate_sources", "", 0)
		return "republished", err
	}
	var active uint64
	var activeChecksum string
	err = s.store.DB().QueryRowContext(ctx, `SELECT version,checksum FROM rule_versions WHERE status='active'`).Scan(&active, &activeChecksum)
	if errors.Is(err, sql.ErrNoRows) && runtime.SnapshotVersion == 0 {
		current, ruleErr := s.allRules(ctx)
		if ruleErr != nil {
			return "", ruleErr
		}
		_, publishErr := s.publish(ctx, current, 0, "reconcile_initial", "", 0)
		return "republished", publishErr
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if runtime.SnapshotVersion > active {
		// 运行时被推进到数据库未知或更高的版本：先尝试采纳已知版本（checksum 一致），
		// 否则以 controller 的规则源重新发布，把数据面拉回受控状态。
		var knownChecksum string
		if adoptErr := s.store.DB().QueryRowContext(ctx, `SELECT checksum FROM rule_versions WHERE version=?`, runtime.SnapshotVersion).Scan(&knownChecksum); adoptErr == nil && knownChecksum == runtime.Checksum {
			if finalizeErr := s.finalize(ctx, runtime.SnapshotVersion); finalizeErr != nil {
				return "degraded", finalizeErr
			}
			return "adopted_runtime", nil
		}
		current, ruleErr := s.allRules(ctx)
		if ruleErr != nil {
			return "", ruleErr
		}
		_, publishErr := s.publish(ctx, current, 0, "reconcile_runtime_ahead", "", 0)
		return "republished", publishErr
	}
	if runtime.SnapshotVersion < active {
		// 运行时回退或丢失快照时，以 controller 规则源重发；publish 会用 runtime 版本作为 CAS 期望值。
		current, err := s.allRules(ctx)
		if err != nil {
			return "", err
		}
		_, err = s.publish(ctx, current, 0, "reconcile", "", 0)
		return "republished", err
	}
	if runtime.Checksum != activeChecksum {
		// 同版本但内容不同：以 controller 规则源重新发布，数据面随后切到新版本。
		current, err := s.allRules(ctx)
		if err != nil {
			return "", err
		}
		_, err = s.publish(ctx, current, 0, "reconcile_checksum_mismatch", "", 0)
		return "republished", err
	}
	var raw []byte
	if err := s.store.DB().QueryRowContext(ctx, `SELECT snapshot_json FROM rule_versions WHERE version=?`, active).Scan(&raw); err != nil {
		return "", err
	}
	var activeSnapshot mosdnsclient.Snapshot
	if err := json.Unmarshal(raw, &activeSnapshot); err != nil {
		return "", err
	}
	sets, err := s.subscriptionSets(ctx)
	if err != nil {
		return "", err
	}
	if !subscriptionSetsEqual(activeSnapshot.SubscriptionSets, sets) {
		current, err := s.allRules(ctx)
		if err != nil {
			return "", err
		}
		_, err = s.publish(ctx, current, 0, "reconcile_sources", "", 0)
		return "republished", err
	}
	return "unchanged", nil
}
func (s *Service) publish(ctx context.Context, rules []Rule, adminID int64, requestID, ip string, rollbackFrom uint64) (Version, error) {
	defer func() {
		// Rule versions are only a rollback history: keep the active version plus
		// the nine newest historical versions.
		pruneCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.pruneRuleVersions(pruneCtx)
	}()
	sets, err := s.subscriptionSets(ctx)
	if err != nil {
		return Version{}, err
	}
	if err := validateRules(rules); err != nil {
		return Version{}, err
	}
	if err := s.validateRouteTargets(ctx, rules, nil); err != nil {
		return Version{}, err
	}
	// 以数据面实际版本作为 CAS 期望值：状态卷丢失、从备份恢复或运行时被外部推进后，
	// 控制器必须能从 runtime 版本继续前进，而不是永远拿 DB 的 active 版本去撞 409。
	// Status 暂时不可用时退回 DB active，保持发布链可用；真正冲突时由插件 409 兜底。
	current, statusErr := s.runtimeVersion(ctx)
	if statusErr != nil {
		fallback, err := s.activeVersion(ctx)
		if err != nil {
			return Version{}, err
		}
		current = fallback
	}
	version, err := s.nextVersionAfter(ctx, current)
	if err != nil {
		return Version{}, err
	}
	snapshot := buildSnapshot(version, current, rules, sets)
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return Version{}, err
	}
	persistedRules := append([]Rule(nil), rules...)
	for i := range persistedRules {
		persistedRules[i].ExpectedUpstreamRegistryVersion = nil
	}
	encodedRules, err := json.Marshal(persistedRules)
	if err != nil {
		return Version{}, err
	}
	v := Version{Version: version, Checksum: snapshot.Checksum, Status: statusPending, RuleCount: snapshotRuleCount(snapshot), CreatedAtMS: time.Now().UnixMilli()}
	if _, err = s.store.DB().ExecContext(ctx, `INSERT INTO rule_versions(version,schema_version,checksum,status,previous_version,rollback_from_version,rule_count,regexp_rule_count,snapshot_json,rules_json,created_by,created_at_ms) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, version, 5, snapshot.Checksum, statusPending, current, nullableVersion(rollbackFrom), v.RuleCount, regexpCount(snapshot.Rules), encoded, encodedRules, nullableAdminID(adminID), v.CreatedAtMS); err != nil {
		return Version{}, err
	}
	// Validate 请求不能携带本地计算出的 checksum：两端的 canonical 排序/规范化细节
	// 可能不同，携带本地值会让插件在编译前直接拒绝。留空后由插件返回权威 checksum。
	snapshot.Checksum = ""
	validation, err := s.mosdns.Validate(ctx, snapshot)
	if err == nil && !validation.Valid {
		err = errors.New("mosdns rejected snapshot")
	}
	if err != nil {
		return v, s.fail(ctx, version, "VALIDATION_FAILED", err)
	}
	if validation.Checksum == "" {
		return v, s.fail(ctx, version, "CHECKSUM_MISSING", errors.New("mosdns returned an empty checksum"))
	}
	// 校验和以数据面插件返回的 canonical checksum 为准：两端的规则排序、订阅集合
	// 规范化细节可能不同，控制器不应重复实现一份极易漂移的 canonical 编码。
	snapshot.Checksum = validation.Checksum
	v.Checksum = validation.Checksum
	canonicalSnapshotJSON, err := json.Marshal(snapshot)
	if err != nil {
		return v, s.fail(ctx, version, "PERSIST_CANONICAL_FAILED", err)
	}
	if _, err = s.store.DB().ExecContext(ctx, `UPDATE rule_versions SET checksum=?,snapshot_json=? WHERE version=?`, snapshot.Checksum, canonicalSnapshotJSON, version); err != nil {
		return v, s.fail(ctx, version, "PERSIST_CANONICAL_FAILED", err)
	}
	applied, err := s.mosdns.Apply(ctx, snapshot)
	if errors.Is(err, mosdnsclient.ErrUnknown) {
		_, _ = s.store.DB().ExecContext(ctx, `UPDATE rule_versions SET status='unknown',error_code='PUBLISH_UNKNOWN' WHERE version=?`, version)
		v.Status = statusUnknown
		// 超时后立即查询运行时状态；只有明确仍为旧版本才能最终判定失败。
		runtime, statusErr := s.mosdns.Status(ctx)
		if statusErr == nil && runtime.SnapshotVersion == version && runtime.Checksum == snapshot.Checksum {
			if finalizeErr := s.finalizeWithRules(ctx, version, rules, adminID, requestID, ip); finalizeErr != nil {
				return v, finalizeErr
			}
			v.Status = statusActive
			return v, nil
		}
		if statusErr == nil && runtime.SnapshotVersion == current {
			return v, s.fail(ctx, version, "APPLY_TIMEOUT_NOT_APPLIED", errors.New("mosdns retained previous snapshot"))
		}
		return v, err
	}
	if err != nil {
		return v, s.fail(ctx, version, "APPLY_FAILED", err)
	}
	if !applied.Applied || applied.Version != version || applied.Checksum != snapshot.Checksum {
		return v, s.fail(ctx, version, "APPLY_RESPONSE_INVALID", errors.New("invalid apply response"))
	}
	if err := s.finalizeWithRules(ctx, version, rules, adminID, requestID, ip); err != nil {
		return v, err
	}
	v.Status = statusActive
	return v, nil
}
// pruneRuleVersions keeps the active version and the newest nine historical
// versions (10 total), removing their per-version rule rows first.
func (s *Service) pruneRuleVersions(ctx context.Context) error {
	rows, err := s.store.DB().QueryContext(ctx, `SELECT version FROM rule_versions WHERE status<>'active' ORDER BY version DESC LIMIT -1 OFFSET 9`)
	if err != nil {
		return err
	}
	versions := make([]uint64, 0, 16)
	for rows.Next() {
		var version uint64
		if err := rows.Scan(&version); err != nil {
			rows.Close()
			return err
		}
		versions = append(versions, version)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(versions) == 0 {
		return nil
	}
	tx, err := s.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, version := range versions {
		if _, err := tx.ExecContext(ctx, `DELETE FROM domain_rules WHERE version=?`, version); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM rule_versions WHERE version=? AND status<>'active'`, version); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) finalize(ctx context.Context, version uint64) error {	var raw []byte
	if err := s.store.DB().QueryRowContext(ctx, `SELECT rules_json FROM rule_versions WHERE version=?`, version).Scan(&raw); err != nil {
		return err
	}
	var rules []Rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		return err
	}
	return s.finalizeWithRules(ctx, version, rules, 0, "reconcile", "")
}
func (s *Service) finalizeWithRules(ctx context.Context, version uint64, rules []Rule, adminID int64, requestID, ip string) error {
	tx, err := s.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE rule_versions SET status='superseded' WHERE status='active'`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE rule_versions SET status='active',activated_at_ms=?,error_code=NULL,error_message=NULL WHERE version=?`, time.Now().UnixMilli(), version); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM domain_rules`); err != nil {
		return err
	}
	insertRule, err := tx.PrepareContext(ctx, `INSERT INTO domain_rules(id,version,category,action,upstream_group_id,match_type,pattern,normalized_pattern,priority,source,comment,enabled,created_at_ms,updated_at_ms,ipv4_addresses_json,ipv6_addresses_json,ttl) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
	if err != nil {
		return err
	}
	defer insertRule.Close()
	for _, r := range rules {
		normalized, err := normalize(r.Pattern, r.MatchType)
		if err != nil {
			return err
		}
		ipv4JSON, _ := json.Marshal(r.IPv4Addresses)
		ipv6JSON, _ := json.Marshal(r.IPv6Addresses)
		if _, err = insertRule.ExecContext(ctx, r.ID, version, r.Category, r.Action, nullableGroupID(r), r.MatchType, r.Pattern, normalized, r.Priority, r.Source, r.Comment, r.Enabled, r.CreatedAtMS, r.UpdatedAtMS, ipv4JSON, ipv6JSON, r.TTL); err != nil {
			return err
		}
	}
	if adminID != 0 {
		_, err = tx.ExecContext(ctx, `INSERT INTO admin_audit_logs(admin_id,action,resource_type,request_id,client_ip,result,created_at_ms) VALUES(?,?,?,?,?,?,?)`, adminID, "publish", "rule_version", requestID, ip, "success", time.Now().UnixMilli())
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (s *Service) fail(ctx context.Context, version uint64, code string, cause error) error {
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	_, err := s.store.DB().ExecContext(ctx, `UPDATE rule_versions SET status='failed',error_code=?,error_message=? WHERE version=?`, code, message, version)
	if err != nil {
		return err
	}
	return cause
}
// nextVersionAfter 返回一个既大于数据库历史版本、也大于数据面当前版本的新版本号。
func (s *Service) nextVersionAfter(ctx context.Context, runtimeVersion uint64) (uint64, error) {
	var max uint64
	if err := s.store.DB().QueryRowContext(ctx, `SELECT COALESCE(MAX(version),0) FROM rule_versions`).Scan(&max); err != nil {
		return 0, err
	}
	version := max + 1
	if version <= runtimeVersion {
		version = runtimeVersion + 1
	}
	return version, nil
}

func (s *Service) runtimeVersion(ctx context.Context) (uint64, error) {
	status, err := s.mosdns.Status(ctx)
	if err != nil {
		return 0, err
	}
	return status.SnapshotVersion, nil
}

func (s *Service) activeVersion(ctx context.Context) (uint64, error) {
	var version uint64
	err := s.store.DB().QueryRowContext(ctx, `SELECT version FROM rule_versions WHERE status='active'`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return version, err
}
func (s *Service) nextRuleID(ctx context.Context) (int64, error) {
	ids, err := s.reserveRuleIDs(ctx, 1)
	if err != nil {
		return 0, err
	}
	return ids[0], nil
}
func (s *Service) reserveRuleIDs(ctx context.Context, count int) ([]int64, error) {
	if count < 1 {
		return nil, errors.New("rule ID count must be greater than zero")
	}
	_, err := s.store.DB().ExecContext(ctx, `INSERT OR IGNORE INTO system_state(key,value_json,updated_at_ms) VALUES('next_rule_id','0',?)`, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	var raw string
	if err = s.store.DB().QueryRowContext(ctx, `SELECT value_json FROM system_state WHERE key='next_rule_id'`).Scan(&raw); err != nil {
		return nil, err
	}
	var first int64
	_, err = fmt.Sscan(raw, &first)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, count)
	for i := range ids {
		first++
		ids[i] = first
	}
	_, err = s.store.DB().ExecContext(ctx, `UPDATE system_state SET value_json=?,updated_at_ms=? WHERE key='next_rule_id'`, fmt.Sprint(first), time.Now().UnixMilli())
	return ids, err
}
func buildSnapshot(version, current uint64, rules []Rule, sets []mosdnsclient.SubscriptionSet) mosdnsclient.Snapshot {
	wire := make([]mosdnsclient.Rule, 0, len(rules))
	for _, r := range rules {
		if r.Enabled {
			wire = append(wire, toWire(r))
		}
	}
	sort.Slice(wire, func(i, j int) bool {
		a, b := wire[i], wire[j]
		if a.Category != b.Category {
			return a.Category < b.Category
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		if a.MatchType != b.MatchType {
			return a.MatchType < b.MatchType
		}
		if a.Pattern != b.Pattern {
			return a.Pattern < b.Pattern
		}
		return a.ID < b.ID
	})
	if sets == nil {
		sets = make([]mosdnsclient.SubscriptionSet, 0)
	}
	snap := mosdnsclient.Snapshot{SchemaVersion: 5, Version: version, ExpectedCurrentVersion: current, GeneratedAt: time.Now().UTC(), BlockRCode: 3, Rules: wire, SubscriptionSets: sets}
	data := snapshotCanonicalJSON(snap)
	sum := sha256.Sum256(data)
	snap.Checksum = "sha256:" + hex.EncodeToString(sum[:])
	return snap
}

func snapshotCanonicalJSON(snapshot mosdnsclient.Snapshot) []byte {
	if snapshot.SubscriptionSets == nil {
		snapshot.SubscriptionSets = make([]mosdnsclient.SubscriptionSet, 0)
	}
	canonical := struct {
		SchemaVersion    uint32                         `json:"schema_version"`
		Version          uint64                         `json:"version"`
		Expected         uint64                         `json:"expected_current_version"`
		GeneratedAt      time.Time                      `json:"generated_at"`
		BlockRCode       int                            `json:"block_rcode"`
		Rules            []mosdnsclient.Rule            `json:"rules"`
		SubscriptionSets []mosdnsclient.SubscriptionSet `json:"subscription_sets"`
	}{snapshot.SchemaVersion, snapshot.Version, snapshot.ExpectedCurrentVersion, snapshot.GeneratedAt, snapshot.BlockRCode, snapshot.Rules, snapshot.SubscriptionSets}
	data, _ := json.Marshal(canonical)
	return data
}
func snapshotRuleCount(snapshot mosdnsclient.Snapshot) int {
	count := len(snapshot.Rules)
	for _, set := range snapshot.SubscriptionSets {
		count += len(set.Domains)
	}
	return count
}
func toWire(r Rule) mosdnsclient.Rule {
	return mosdnsclient.Rule{ID: r.ID, Category: r.Category, Action: r.Action, UpstreamGroupID: r.UpstreamGroupID, MatchType: r.MatchType, Pattern: r.Pattern, Priority: r.Priority, Source: r.Source, Comment: r.Comment, IPv4Addresses: r.IPv4Addresses, IPv6Addresses: r.IPv6Addresses, TTL: r.TTL}
}
func fromWire(r mosdnsclient.Rule, enabled bool) Rule {
	return Rule{ID: r.ID, Category: r.Category, Action: r.Action, UpstreamGroupID: r.UpstreamGroupID, MatchType: r.MatchType, Pattern: r.Pattern, Priority: r.Priority, Source: r.Source, Comment: r.Comment, IPv4Addresses: r.IPv4Addresses, IPv6Addresses: r.IPv6Addresses, TTL: r.TTL, Enabled: enabled, CreatedAtMS: time.Now().UnixMilli(), UpdatedAtMS: time.Now().UnixMilli()}
}
func regexpCount(rs []mosdnsclient.Rule) int {
	n := 0
	for _, r := range rs {
		if r.MatchType == "regexp" {
			n++
		}
	}
	return n
}
func nullableVersion(v uint64) any {
	if v == 0 {
		return nil
	}
	return v
}
func nullableAdminID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}
func subscriptionSetsEqual(a, b []mosdnsclient.SubscriptionSet) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	aJSON, _ := json.Marshal(a)
	bJSON, _ := json.Marshal(b)
	return string(aJSON) == string(bJSON)
}
func isSubscriptionRule(r Rule) bool { return strings.HasPrefix(r.Source, "subscription:") }
func validateRules(rules []Rule) error {
	if len(rules) > 200000 {
		return errors.New("rule limit exceeded")
	}
	seen := map[string]bool{}
	regexps := 0
	for i := range rules {
		r := &rules[i]
		if r.Priority < 0 || r.Priority > 1000 {
			return errors.New("priority must be between 0 and 1000")
		}
		if len([]rune(r.Comment)) > 500 {
			return errors.New("comment exceeds 500 characters")
		}
		if !validAction(r.Category, r.Action) {
			return errors.New("invalid category/action")
		}
		if r.Category == "route" {
			r.UpstreamGroupID = strings.TrimSpace(r.UpstreamGroupID)
			if r.UpstreamGroupID == "" {
				return errors.New("route rules require upstream_group_id")
			}
		} else if strings.TrimSpace(r.UpstreamGroupID) != "" {
			return errors.New("only route rules may include upstream_group_id")
		}
		if r.Category == "answer" {
			if r.TTL < 1 || r.TTL > 86400 {
				return errors.New("ttl must be between 1 and 86400")
			}
			var err error
			if r.IPv4Addresses, err = normalizeIPs(r.IPv4Addresses, true); err != nil {
				return err
			}
			if r.IPv6Addresses, err = normalizeIPs(r.IPv6Addresses, false); err != nil {
				return err
			}
			if len(r.IPv4Addresses)+len(r.IPv6Addresses) == 0 {
				return errors.New("static answer requires at least one address")
			}
		} else {
			// 兼容旧客户端：非 answer 类别忽略地址与 TTL 字段，而不是让整次发布失败。
			r.IPv4Addresses = nil
			r.IPv6Addresses = nil
			r.TTL = 0
		}
		n, err := normalize(r.Pattern, r.MatchType)
		if err != nil {
			return err
		}
		r.Pattern = n
		if r.MatchType == "regexp" {
			regexps++
			if len(r.Pattern) > 512 {
				return errors.New("regexp exceeds 512 bytes")
			}
			if _, err := regexp.Compile(r.Pattern); err != nil {
				return err
			}
		}
		key := r.Category + "\x00" + r.MatchType + "\x00" + r.Pattern
		if seen[key] {
			return errors.New("duplicate rule pattern in category")
		}
		seen[key] = true
	}
	if regexps > 500 {
		return errors.New("regexp rule limit exceeded")
	}
	return nil
}
func validAction(category, action string) bool {
	return (category == "access" && (action == "allow" || action == "block")) || (category == "route" && action == "upstream") || (category == "logging" && action == "no_log") || (category == "answer" && action == "static")
}

func normalizeIPs(values []string, want4 bool) ([]string, error) {
	if len(values) > 16 {
		return nil, errors.New("address family exceeds 16 entries")
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		addr, err := netip.ParseAddr(strings.TrimSpace(value))
		if err != nil || addr.Is4() != want4 {
			if want4 {
				return nil, fmt.Errorf("invalid IPv4 address %q", value)
			}
			return nil, fmt.Errorf("invalid IPv6 address %q", value)
		}
		n := addr.String()
		if _, ok := seen[n]; ok {
			continue
		}
		seen[n] = struct{}{}
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

func nullableGroupID(r Rule) any {
	if r.Category != "route" {
		return nil
	}
	return r.UpstreamGroupID
}

func (s *Service) validateRouteWrite(ctx context.Context, rules []Rule) error {
	var expected *uint64
	for _, rule := range rules {
		if rule.Category != "route" {
			continue
		}
		if rule.ExpectedUpstreamRegistryVersion == nil {
			return errors.New("route rules require expected_upstream_registry_version")
		}
		if expected != nil && *expected != *rule.ExpectedUpstreamRegistryVersion {
			return errors.New("route rules must use one expected_upstream_registry_version")
		}
		value := *rule.ExpectedUpstreamRegistryVersion
		expected = &value
	}
	return s.validateRouteTargets(ctx, rules, expected)
}

// validateRoutePriorityUnique enforces a unique execution order across manual
// route rules and route-subscription bindings. Duplicate priorities would make
// the generated config order depend on database IDs, which is not predictable.
func (s *Service) validateRoutePriorityUnique(ctx context.Context, incoming []Rule, excludeRuleID int64) error {
	used := make(map[int]string)
	rows, err := s.store.DB().QueryContext(ctx, `SELECT priority,pattern FROM domain_rules WHERE category='route' AND action='upstream' AND id<>?`, excludeRuleID)
	if err != nil {
		return err
	}
	for rows.Next() {
		var priority int
		var pattern string
		if err := rows.Scan(&priority, &pattern); err != nil {
			rows.Close()
			return err
		}
		used[priority] = "路由规则 " + pattern
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	subRows, err := s.store.DB().QueryContext(ctx, `SELECT b.priority,s.name FROM subscription_bindings b JOIN rule_subscriptions s ON s.id=b.subscription_id WHERE s.category='route' AND s.action='upstream'`)
	if err != nil {
		return err
	}
	for subRows.Next() {
		var priority int
		var name string
		if err := subRows.Scan(&priority, &name); err != nil {
			subRows.Close()
			return err
		}
		used[priority] = "订阅源 " + name
	}
	if err := subRows.Err(); err != nil {
		subRows.Close()
		return err
	}
	subRows.Close()
	seen := make(map[int]struct{}, len(incoming))
	for _, rule := range incoming {
		if rule.Category != "route" || rule.Action != "upstream" {
			continue
		}
		if owner, exists := used[rule.Priority]; exists {
			return fmt.Errorf("执行顺序 %d 已被%s使用；路由规则和订阅源的执行顺序必须唯一", rule.Priority, owner)
		}
		if _, exists := seen[rule.Priority]; exists {
			return fmt.Errorf("本次提交中存在重复的执行顺序 %d；每条路由规则必须使用唯一值", rule.Priority)
		}
		seen[rule.Priority] = struct{}{}
	}
	return nil
}

func (s *Service) validateRouteTargets(ctx context.Context, rules []Rule, expected *uint64) error {
	targets := map[string]struct{}{}
	for _, rule := range rules {
		if rule.Category == "route" {
			targets[strings.TrimSpace(rule.UpstreamGroupID)] = struct{}{}
		}
	}
	if len(targets) == 0 {
		return nil
	}
	registry, err := s.mosdns.RegistryStatus(ctx)
	if err != nil {
		return err
	}
	if expected != nil && registry.Version != *expected {
		return mosdnsclient.ErrConflict
	}
	for _, group := range registry.Groups {
		if group.Enabled {
			delete(targets, group.ID)
		}
	}
	if len(targets) != 0 {
		return errors.New("upstream group must exist and be enabled")
	}
	return nil
}

func hasRouteRules(rules []Rule) bool {
	for _, rule := range rules {
		if rule.Category == "route" {
			return true
		}
	}
	return false
}
func normalize(pattern, matchType string) (string, error) {
	p := strings.TrimSpace(pattern)
	if matchType == "regexp" {
		if p == "" {
			return "", errors.New("regexp is empty")
		}
		return p, nil
	}
	if matchType != "full" && matchType != "domain" {
		return "", errors.New("invalid match type")
	}
	p = strings.TrimSuffix(strings.ToLower(p), ".")
	if p == "" || strings.Contains(p, "*") {
		return "", errors.New("invalid domain pattern")
	}
	ascii, err := idna.Lookup.ToASCII(p)
	if err != nil {
		return "", err
	}
	if len(ascii) > 253 || !utf8.ValidString(ascii) {
		return "", errors.New("invalid domain length")
	}
	for _, l := range strings.Split(ascii, ".") {
		if l == "" || len(l) > 63 {
			return "", errors.New("invalid domain label")
		}
	}
	return strings.ToLower(ascii), nil
}
