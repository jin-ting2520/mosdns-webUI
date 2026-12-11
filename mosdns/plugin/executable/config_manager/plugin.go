// Package config_manager exposes authenticated administration APIs for the
// mosdns config file: schema discovery, dry-run validation and hot reload.
//
// Hot reload rebuilds the plugin graph in-process while keeping DNS listeners
// bound; server (listener) configuration changes require a full restart and are
// rejected by the validation/reload endpoints.
package config_manager

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/IrineSistiana/mosdns/v5/coremain"
	"github.com/go-chi/chi/v5"
)

const PluginType = "config_manager"

func init() {
	coremain.RegNewPluginFunc(PluginType, Init, func() any { return new(Args) })
}

type Args struct {
	// ConfigFile is the mosdns YAML config file that reload reads.
	ConfigFile string `yaml:"config_file"`
	// AuthTokenFile is the shared controller/mosdns bearer token file.
	AuthTokenFile string `yaml:"auth_token_file"`
}

type Plugin struct {
	bp    *coremain.BP
	token []byte
	args  Args

	mu         sync.Mutex
	lastReload *coremain.ReloadResult
	lastError  string
}

func Init(bp *coremain.BP, raw any) (any, error) {
	args, ok := raw.(*Args)
	if !ok {
		return nil, fmt.Errorf("invalid config_manager arguments %T", raw)
	}
	if strings.TrimSpace(args.ConfigFile) == "" || strings.TrimSpace(args.AuthTokenFile) == "" {
		return nil, errors.New("config_file and auth_token_file are required")
	}
	token, err := os.ReadFile(args.AuthTokenFile)
	if err != nil {
		return nil, fmt.Errorf("read auth_token_file: %w", err)
	}
	token = []byte(strings.TrimSpace(string(token)))
	if len(token) == 0 {
		return nil, errors.New("auth_token_file is empty")
	}
	p := &Plugin{bp: bp, token: token, args: *args}
	bp.RegAPI(p.router())
	return p, nil
}

func (p *Plugin) router() *chi.Mux {
	r := chi.NewRouter()
	r.Use(p.authorize)
	r.Get("/status", p.handleStatus)
	r.Get("/schema", p.handleSchema)
	r.Get("/current", p.handleCurrent)
	r.Post("/validate", p.handleValidate)
	r.Post("/apply", p.handleApply)
	r.Post("/write", p.handleWrite)
	r.Post("/reload", p.handleReload)
	return r
}

func (p *Plugin) authorize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const prefix = "Bearer "
		value := r.Header.Get("Authorization")
		provided := []byte(strings.TrimSpace(strings.TrimPrefix(value, prefix)))
		if !strings.HasPrefix(value, prefix) || len(provided) != len(p.token) || subtle.ConstantTimeCompare(provided, p.token) != 1 {
			http.Error(w, "authorization required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": message, "code": code})
}

type statusResponse struct {
	Generation      uint64 `json:"generation"`
	PluginCount     int    `json:"plugin_count"`
	ServerCount     int    `json:"server_count"`
	ConfigFile      string `json:"config_file"`
	ConfigSHA256    string `json:"config_sha256,omitempty"`
	ConfigReadable  bool   `json:"config_readable"`
	LastReloadMS    int64  `json:"last_reload_duration_ms,omitempty"`
	LastReloadGen   uint64 `json:"last_reload_generation,omitempty"`
	LastReloadAtMS  int64  `json:"last_reload_at_unix_ms,omitempty"`
	LastReloadError string `json:"last_reload_error,omitempty"`
}

func (p *Plugin) handleStatus(w http.ResponseWriter, _ *http.Request) {
	info := p.bp.M().GenerationInfo()
	resp := statusResponse{
		Generation:  info.Generation,
		PluginCount: info.PluginCount,
		ServerCount: info.ServerCount,
		ConfigFile:  p.args.ConfigFile,
	}
	if data, err := os.ReadFile(p.args.ConfigFile); err == nil {
		resp.ConfigReadable = true
		resp.ConfigSHA256 = sha256Hex(data)
	}
	p.mu.Lock()
	if p.lastReload != nil {
		resp.LastReloadMS = p.lastReload.DurationMS
		resp.LastReloadGen = p.lastReload.Generation
	}
	resp.LastReloadError = p.lastError
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

func (p *Plugin) handleSchema(w http.ResponseWriter, _ *http.Request) {
	data, err := coremain.ConfigSchemaJSON()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "SCHEMA_UNAVAILABLE", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(data)
}

func (p *Plugin) handleCurrent(w http.ResponseWriter, _ *http.Request) {
	data, err := os.ReadFile(p.args.ConfigFile)
	if err != nil {
		writeError(w, http.StatusNotFound, "CONFIG_UNAVAILABLE", "config file is not readable: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config_file":   p.args.ConfigFile,
		"config_sha256": sha256Hex(data),
		"content":       string(data),
	})
}

const maxConfigBytes = 8 << 20

func (p *Plugin) handleValidate(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxConfigBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "read config body: "+err.Error())
		return
	}
	if len(data) == 0 || len(data) > maxConfigBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "LIMIT_EXCEEDED", "config body must be 1..8388608 bytes")
		return
	}
	result, err := p.bp.M().ValidateConfigBytes(data, filepath.Dir(p.args.ConfigFile))
	if err != nil {
		status, code := reloadErrorStatus(err)
		writeError(w, status, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (p *Plugin) handleReload(w http.ResponseWriter, r *http.Request) {
	expectedSHA := strings.TrimSpace(r.URL.Query().Get("expected_sha256"))
	result, err := p.bp.M().ReloadFromFile(p.args.ConfigFile)
	p.mu.Lock()
	if err != nil {
		p.lastError = err.Error()
	} else {
		p.lastReload = result
		p.lastError = ""
	}
	p.mu.Unlock()
	if err != nil {
		status, code := reloadErrorStatus(err)
		writeError(w, status, code, err.Error())
		return
	}
	if expectedSHA != "" && expectedSHA != result.ConfigSHA256 {
		writeError(w, http.StatusConflict, "CONFIG_CHANGED", "config file changed between write and reload; refresh and retry")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// handleApply validates a complete config body, writes it to the managed file
// atomically and hot-reloads the plugin graph. mosdns owns the config file so
// the controller does not need write access to it.
func (p *Plugin) handleApply(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxConfigBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "read config body: "+err.Error())
		return
	}
	if len(data) == 0 || len(data) > maxConfigBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "LIMIT_EXCEEDED", "config body must be 1..8388608 bytes")
		return
	}
	validation, err := p.bp.M().ValidateConfigBytes(data, filepath.Dir(p.args.ConfigFile))
	if err != nil {
		status, code := reloadErrorStatus(err)
		writeError(w, status, code, err.Error())
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	previous, previousErr := os.ReadFile(p.args.ConfigFile)
	mode := os.FileMode(0o640)
	if info, statErr := os.Stat(p.args.ConfigFile); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := writeFileAtomic(p.args.ConfigFile, data, mode); err != nil {
		p.lastError = err.Error()
		writeError(w, http.StatusInternalServerError, "CONFIG_WRITE_FAILED", err.Error())
		return
	}
	if previousErr == nil {
		_ = writeFileAtomic(p.args.ConfigFile+".bak", previous, mode)
	}
	result, err := p.bp.M().ReloadFromFile(p.args.ConfigFile)
	if err != nil {
		// Validation succeeded, so this should be a transient/race failure.
		// Restore the previous file and reload it to keep runtime and file aligned.
		if previousErr == nil {
			_ = writeFileAtomic(p.args.ConfigFile, previous, mode)
			_, _ = p.bp.M().ReloadFromFile(p.args.ConfigFile)
		}
		p.lastError = err.Error()
		status, code := reloadErrorStatus(err)
		writeError(w, status, code, "config was rolled back after reload failure: "+err.Error())
		return
	}
	p.lastReload = result
	p.lastError = ""
	writeJSON(w, http.StatusOK, map[string]any{"validation": validation, "reload": result})
}

// handleWrite writes a config file without reloading. It is used for
// server/listener changes that need a full mosdns restart; validation cannot
// accept those changes because they are intentionally rejected by hot reload.
func (p *Plugin) handleWrite(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(io.LimitReader(r.Body, maxConfigBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_REQUEST", "read config body: "+err.Error())
		return
	}
	if len(data) == 0 || len(data) > maxConfigBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "LIMIT_EXCEEDED", "config body must be 1..8388608 bytes")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	previous, previousErr := os.ReadFile(p.args.ConfigFile)
	mode := os.FileMode(0o640)
	if info, statErr := os.Stat(p.args.ConfigFile); statErr == nil {
		mode = info.Mode().Perm()
	}
	if err := writeFileAtomic(p.args.ConfigFile, data, mode); err != nil {
		writeError(w, http.StatusInternalServerError, "CONFIG_WRITE_FAILED", err.Error())
		return
	}
	if previousErr == nil {
		_ = writeFileAtomic(p.args.ConfigFile+".bak", previous, mode)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{
		"config_file":      p.args.ConfigFile,
		"config_sha256":    sha256Hex(data),
		"restart_required": true,
	})
}

// writeFileAtomic writes data to a temp file in the same directory, fsyncs it
// and renames it over path.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".mosdns-config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("fsync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func reloadErrorStatus(err error) (int, string) {
	var serverChanged *coremain.ServerConfigChangedError
	switch {
	case errors.As(err, &serverChanged):
		return http.StatusConflict, "SERVER_CONFIG_CHANGED"
	case strings.Contains(err.Error(), "parse config") || strings.Contains(err.Error(), "failed to init plugin") || strings.Contains(err.Error(), "plugin type"):
		return http.StatusBadRequest, "CONFIG_INVALID"
	default:
		return http.StatusInternalServerError, "RELOAD_FAILED"
	}
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
