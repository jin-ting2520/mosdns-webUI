// Package mosdnsconfig manages the complete mosdns configuration document
// (top-level + all plugins) through the mosdns config_manager internal API.
// It keeps a version history in the controller SQLite database and maps
// listener-changing updates to an explicit "restart required" error.
package mosdnsconfig

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/managed-dns/controller/internal/mosdnsclient"
)

const maxConfigBytes = 8 << 20

var (
	ErrServerRestartRequired = errors.New("server/listener plugin configuration changed; a full mosdns restart is required")
	ErrConfigConflict        = errors.New("mosdns config changed since it was loaded; refresh and retry")
	ErrVersionNotFound       = errors.New("config version not found")
)

// InvalidConfigError means mosdns rejected the YAML itself (parse/plugin init).
type InvalidConfigError struct{ Message string }

func (e *InvalidConfigError) Error() string { return e.Message }

// Client is the subset of mosdnsclient used by this service (test seam).
type Client interface {
	ConfigSchema(context.Context) ([]byte, error)
	ConfigStatus(context.Context) (mosdnsclient.ConfigStatus, error)
	ConfigCurrent(context.Context) (mosdnsclient.ConfigFile, error)
	ConfigValidate(context.Context, []byte) (mosdnsclient.ConfigValidation, error)
	ConfigApply(context.Context, []byte) (mosdnsclient.ConfigApplyResult, error)
	ConfigWrite(context.Context, []byte) (mosdnsclient.ConfigWriteResult, error)
}

type Version struct {
	ID           int64  `json:"id"`
	ConfigSHA256 string `json:"config_sha256"`
	Status       string `json:"status"`
	CreatedBy    int64  `json:"created_by,omitempty"`
	CreatedAtMS  int64  `json:"created_at_ms"`
	AppliedAtMS  int64  `json:"applied_at_ms,omitempty"`
	ErrorMessage string `json:"error_message,omitempty"`
}

type Snapshot struct {
	Status  mosdnsclient.ConfigStatus `json:"status"`
	Current mosdnsclient.ConfigFile   `json:"current"`
	Active  *Version                  `json:"active_version,omitempty"`
}

type ApplyInput struct {
	Content        string `json:"content"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
}

type ApplyResult struct {
	Version    Version                       `json:"version"`
	Validation mosdnsclient.ConfigValidation `json:"validation"`
	Reload     mosdnsclient.ConfigReload     `json:"reload"`
}

type Service struct {
	db     *sql.DB
	client Client
}

func New(db *sql.DB, client Client) *Service {
	return &Service{db: db, client: client}
}

func (s *Service) Schema(ctx context.Context) ([]byte, error) {
	return s.client.ConfigSchema(ctx)
}

// Snapshot returns the live runtime config plus the controller's version view.
func (s *Service) Snapshot(ctx context.Context) (Snapshot, error) {
	status, err := s.client.ConfigStatus(ctx)
	if err != nil {
		return Snapshot{}, classify(err)
	}
	current, err := s.client.ConfigCurrent(ctx)
	if err != nil {
		return Snapshot{}, classify(err)
	}
	if err := s.ensureBaseline(ctx, current); err != nil {
		return Snapshot{}, err
	}
	active, err := s.activeVersion(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Status: status, Current: current, Active: active}, nil
}

// Validate checks a candidate YAML document without applying it.
func (s *Service) Validate(ctx context.Context, content string) (mosdnsclient.ConfigValidation, error) {
	data, err := configBytes(content)
	if err != nil {
		return mosdnsclient.ConfigValidation{}, err
	}
	validation, err := s.client.ConfigValidate(ctx, data)
	if err != nil {
		return mosdnsclient.ConfigValidation{}, classify(err)
	}
	return validation, nil
}

// Apply validates content, hot-reloads mosdns and records a new active version.
func (s *Service) Apply(ctx context.Context, input ApplyInput, adminID int64) (ApplyResult, error) {
	data, err := configBytes(input.Content)
	if err != nil {
		return ApplyResult{}, err
	}
	if expected := strings.TrimSpace(input.ExpectedSHA256); expected != "" {
		status, err := s.client.ConfigStatus(ctx)
		if err != nil {
			return ApplyResult{}, classify(err)
		}
		if status.ConfigSHA256 != "" && status.ConfigSHA256 != expected {
			return ApplyResult{}, ErrConfigConflict
		}
	}
	validation, err := s.client.ConfigValidate(ctx, data)
	if err != nil {
		return ApplyResult{}, classify(err)
	}
	applied, err := s.client.ConfigApply(ctx, data)
	if err != nil {
		return ApplyResult{}, classify(err)
	}
	version, err := s.recordActiveVersion(ctx, applied.Reload.ConfigSHA256, input.Content, adminID)
	if err != nil {
		return ApplyResult{}, err
	}
	return ApplyResult{Version: version, Validation: validation, Reload: applied.Reload}, nil
}

// Rollback re-applies the stored content of a historical version.
func (s *Service) Rollback(ctx context.Context, versionID int64, adminID int64) (ApplyResult, error) {
	version, content, err := s.versionContent(ctx, versionID)
	if err != nil {
		return ApplyResult{}, err
	}
	applied, err := s.client.ConfigApply(ctx, []byte(content))
	if err != nil {
		return ApplyResult{}, classify(err)
	}
	now := time.Now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ApplyResult{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE mosdns_config_versions SET status='superseded' WHERE status='active' AND id<>?`, version.ID); err != nil {
		return ApplyResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mosdns_config_versions SET status='active',applied_at_ms=?,error_message='' WHERE id=?`, now, version.ID); err != nil {
		return ApplyResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ApplyResult{}, err
	}
	version.Status = "active"
	version.AppliedAtMS = now
	return ApplyResult{Version: version, Validation: applied.Validation, Reload: applied.Reload}, nil
}

func (s *Service) Versions(ctx context.Context, limit int) ([]Version, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,config_sha256,status,COALESCE(created_by,0),created_at_ms,COALESCE(applied_at_ms,0),error_message FROM mosdns_config_versions ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := make([]Version, 0)
	for rows.Next() {
		var v Version
		if err := rows.Scan(&v.ID, &v.ConfigSHA256, &v.Status, &v.CreatedBy, &v.CreatedAtMS, &v.AppliedAtMS, &v.ErrorMessage); err != nil {
			return nil, err
		}
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

func (s *Service) ensureBaseline(ctx context.Context, current mosdnsclient.ConfigFile) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM mosdns_config_versions`).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return nil
	}
	if strings.TrimSpace(current.Content) == "" || current.ConfigSHA256 == "" {
		return nil
	}
	_, err := s.recordActiveVersion(ctx, current.ConfigSHA256, current.Content, 0)
	return err
}

func (s *Service) recordActiveVersion(ctx context.Context, sha, content string, adminID int64) (Version, error) {
	now := time.Now().UnixMilli()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback()
	var id int64
	var createdBy sql.NullInt64
	scanErr := tx.QueryRowContext(ctx, `SELECT id,created_by FROM mosdns_config_versions WHERE config_sha256=?`, sha).Scan(&id, &createdBy)
	switch {
	case scanErr == nil:
		if _, err := tx.ExecContext(ctx, `UPDATE mosdns_config_versions SET status='superseded' WHERE status='active' AND id<>?`, id); err != nil {
			return Version{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE mosdns_config_versions SET status='active',applied_at_ms=?,error_message='' WHERE id=?`, now, id); err != nil {
			return Version{}, err
		}
	case errors.Is(scanErr, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, `UPDATE mosdns_config_versions SET status='superseded' WHERE status='active'`); err != nil {
			return Version{}, err
		}
		var createdByValue any
		if adminID > 0 {
			createdByValue = adminID
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO mosdns_config_versions(config_sha256,content,status,created_by,created_at_ms,applied_at_ms) VALUES(?,?,'active',?,?,?)`, sha, content, createdByValue, now, now)
		if err != nil {
			return Version{}, err
		}
		id, err = result.LastInsertId()
		if err != nil {
			return Version{}, err
		}
	default:
		return Version{}, scanErr
	}
	if err := tx.Commit(); err != nil {
		return Version{}, err
	}
	version := Version{ID: id, ConfigSHA256: sha, Status: "active", CreatedBy: adminID, CreatedAtMS: now, AppliedAtMS: now}
	if createdBy.Valid {
		version.CreatedBy = createdBy.Int64
	} else if adminID == 0 && !createdBy.Valid {
		version.CreatedBy = 0
	}
	return version, nil
}

func (s *Service) activeVersion(ctx context.Context) (*Version, error) {
	var v Version
	err := s.db.QueryRowContext(ctx, `SELECT id,config_sha256,status,COALESCE(created_by,0),created_at_ms,COALESCE(applied_at_ms,0),error_message FROM mosdns_config_versions WHERE status='active'`).Scan(&v.ID, &v.ConfigSHA256, &v.Status, &v.CreatedBy, &v.CreatedAtMS, &v.AppliedAtMS, &v.ErrorMessage)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Service) versionContent(ctx context.Context, id int64) (Version, string, error) {
	var v Version
	var content string
	err := s.db.QueryRowContext(ctx, `SELECT id,config_sha256,status,COALESCE(created_by,0),created_at_ms,COALESCE(applied_at_ms,0),error_message,content FROM mosdns_config_versions WHERE id=?`, id).Scan(&v.ID, &v.ConfigSHA256, &v.Status, &v.CreatedBy, &v.CreatedAtMS, &v.AppliedAtMS, &v.ErrorMessage, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return Version{}, "", ErrVersionNotFound
	}
	if err != nil {
		return Version{}, "", err
	}
	return v, content, nil
}

func configBytes(content string) ([]byte, error) {
	if strings.TrimSpace(content) == "" {
		return nil, &InvalidConfigError{Message: "config content must not be empty"}
	}
	if len(content) > maxConfigBytes {
		return nil, &InvalidConfigError{Message: "config content exceeds 8388608 bytes"}
	}
	return []byte(content), nil
}

func classify(err error) error {
	var configErr *mosdnsclient.ConfigError
	if !errors.As(err, &configErr) {
		return err
	}
	switch configErr.Code {
	case "SERVER_CONFIG_CHANGED":
		return ErrServerRestartRequired
	case "CONFIG_INVALID", "LIMIT_EXCEEDED":
		return &InvalidConfigError{Message: configErr.Message}
	default:
		return fmt.Errorf("mosdns config api: %s (HTTP %d)", configErr.Message, configErr.Status)
	}
}
