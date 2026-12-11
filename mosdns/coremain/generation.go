/*
 * Copyright (C) 2020-2022, IrineSistiana
 *
 * This file is part of mosdns.
 *
 * mosdns is free software: you can redistribute it and/or modify
 * it under the terms of the GNU General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * mosdns is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
 * GNU General Public License for more details.
 *
 * You should have received a copy of the GNU General Public License
 * along with this program.  If not, see <https://www.gnu.org/licenses/>.
 */

package coremain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/pprof"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
)

// serverPluginTypes are the plugins that own a listener or API endpoint. Their
// configuration cannot be hot-reloaded: changing a listener requires a full
// process restart. Reload validates that these configs are unchanged.
var serverPluginTypes = map[string]struct{}{
	"udp_server":  {},
	"tcp_server":  {},
	"http_server": {},
	"quic_server": {},
}

func isServerPluginType(typ string) bool {
	_, ok := serverPluginTypes[typ]
	return ok
}

// generation is one complete, immutable plugin graph plus its API router and
// metrics registry. DNS servers dispatch every query to the active generation.
type generation struct {
	id uint64

	plugins    map[string]any
	serverTags map[string]struct{}
	presetTags map[string]struct{}

	mux        *chi.Mux
	metricsReg *prometheus.Registry

	serverConfigs []PluginConfig
	createdTags   []string
	createdAt     time.Time

	// mu guards plugin lifetime: readers hold RLock while executing a query or
	// serving a plugin API request; retirement waits for them and then closes
	// the generation's plugins.
	mu     sync.RWMutex
	closed bool
}

func newGeneration(id uint64) *generation {
	gen := &generation{
		id:         id,
		plugins:    make(map[string]any),
		serverTags: make(map[string]struct{}),
		presetTags: make(map[string]struct{}),
		mux:        chi.NewRouter(),
		metricsReg: newMetricsReg(),
		createdAt:  time.Now(),
	}
	gen.initHTTPMux()
	return gen
}

func newMetricsReg() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	reg.MustRegister(collectors.NewGoCollector())
	return reg
}

// initHTTPMux mounts core API routes for this generation.
func (g *generation) initHTTPMux() {
	g.mux.Method(http.MethodGet, "/metrics", promhttp.HandlerFor(g.metricsReg, promhttp.HandlerOpts{}))

	g.mux.Route("/debug/pprof", func(r chi.Router) {
		r.Get("/*", pprof.Index)
		r.Get("/cmdline", pprof.Cmdline)
		r.Get("/profile", pprof.Profile)
		r.Get("/symbol", pprof.Symbol)
		r.Get("/trace", pprof.Trace)
	})

	invalidAPI := func(w http.ResponseWriter, req *http.Request) {
		var b strings.Builder
		fmt.Fprintf(&b, "Invalid request %s %s\n\n", req.Method, req.RequestURI)
		b.WriteString("Available api urls:\n")
		_ = chi.Walk(g.mux, func(method string, route string, handler http.Handler, middlewares ...func(http.Handler) http.Handler) error {
			b.WriteString(method)
			b.WriteByte(' ')
			b.WriteString(route)
			b.WriteByte('\n')
			return nil
		})
		_, _ = io.WriteString(w, b.String())
	}
	g.mux.NotFound(invalidAPI)
	g.mux.MethodNotAllowed(invalidAPI)
}

func closePlugin(p any) {
	if closer, ok := p.(io.Closer); ok {
		_ = closer.Close()
	}
}

// closeCreated closes every plugin instantiated by this generation (used when
// a build fails and on retirement). Server and preset plugins are kept for
// retirement because they are shared with earlier/future generations.
func (g *generation) closeCreated(skipServersAndPresets bool) {
	for _, tag := range g.createdTags {
		if skipServersAndPresets {
			if _, server := g.serverTags[tag]; server {
				continue
			}
			if _, preset := g.presetTags[tag]; preset {
				continue
			}
		}
		if p, ok := g.plugins[tag]; ok {
			closePlugin(p)
			delete(g.plugins, tag)
		}
	}
	g.createdTags = nil
}

// retire stops serving this generation and closes its non-shared plugins. It
// blocks until all in-flight queries/API requests using this generation finish.
func (g *generation) retire(logger *zap.Logger) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	g.closeCreated(true)
	logger.Info("retired plugin generation", zap.Uint64("generation", g.id), zap.Int("plugins", len(g.plugins)))
}

// shutdown closes all plugins including servers and presets (process shutdown).
func (g *generation) shutdown(logger *zap.Logger) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	tags := make([]string, 0, len(g.plugins))
	for tag := range g.plugins {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		logger.Info("closing plugin", zap.String("tag", tag))
		closePlugin(g.plugins[tag])
	}
	g.plugins = make(map[string]any)
	g.createdTags = nil
}

// discard closes a generation that was built for validation only.
func (g *generation) discard() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return
	}
	g.closed = true
	g.closeCreated(true)
}

// buildGeneration loads a full plugin graph. If initial is false the DNS
// servers are inherited from current (their configs must be identical) and
// only non-server plugins are rebuilt.
func (m *Mosdns) buildGeneration(cfg *Config, baseDir string, current *generation, initial bool) (*generation, error) {
	flat, err := flattenConfig(cfg, baseDir)
	if err != nil {
		return nil, err
	}

	gen := newGeneration(m.nextID.Add(1))
	if !initial {
		if current == nil {
			return nil, errors.New("no active generation to reload from")
		}
		gen.serverConfigs = serverConfigsOf(flat)
		changed, err := changedServerConfigs(current.serverConfigs, gen.serverConfigs)
		if err != nil {
			return nil, err
		}
		if len(changed) > 0 {
			return nil, &ServerConfigChangedError{Tags: changed}
		}
		// Inherit the live server plugins and their tags.
		current.mu.RLock()
		for tag := range current.serverTags {
			gen.plugins[tag] = current.plugins[tag]
			gen.serverTags[tag] = struct{}{}
		}
		current.mu.RUnlock()
	} else {
		gen.serverConfigs = serverConfigsOf(flat)
	}

	m.building.Store(gen)
	defer m.building.Store(nil)

	// Preset plugins are cheap and stateless; recreate them for every generation.
	for tag, factory := range LoadNewPersetPluginFuncs() {
		p, err := factory(newBPForGeneration(tag, m, gen))
		if err != nil {
			gen.closeCreated(false)
			return nil, fmt.Errorf("failed to init preset plugin %s: %w", tag, err)
		}
		if _, dup := gen.plugins[tag]; dup {
			closePlugin(p)
			gen.closeCreated(false)
			return nil, fmt.Errorf("duplicated plugin tag %s", tag)
		}
		gen.plugins[tag] = p
		gen.presetTags[tag] = struct{}{}
	}

	// Load plugins in config order.
	for i, pc := range flat.Plugins {
		isServer := isServerPluginType(pc.Type)
		if isServer && !initial {
			continue // inherited above
		}
		tag, err := m.newPlugin(gen, pc)
		if err != nil {
			gen.closeCreated(false)
			return nil, fmt.Errorf("failed to init plugin #%d %s: %w", i, pc.Tag, err)
		}
		if isServer {
			gen.serverTags[tag] = struct{}{}
		}
	}

	if err := validateServerEntries(gen); err != nil {
		gen.closeCreated(false)
		return nil, err
	}
	return gen, nil
}

func serverConfigsOf(cfg *Config) []PluginConfig {
	out := make([]PluginConfig, 0, len(cfg.Plugins))
	for _, pc := range cfg.Plugins {
		if isServerPluginType(pc.Type) {
			out = append(out, pc)
		}
	}
	return out
}

// changedServerConfigs returns the tags of server plugins whose config changed.
// Server configuration is order-insensitive but content-sensitive.
func changedServerConfigs(old, next []PluginConfig) ([]string, error) {
	oldByTag := make(map[string]string, len(old))
	for _, pc := range old {
		key, err := canonicalPluginConfig(pc)
		if err != nil {
			return nil, err
		}
		oldByTag[pluginConfigTag(pc)] = key
	}
	seen := make(map[string]struct{}, len(next))
	var changed []string
	for _, pc := range next {
		tag := pluginConfigTag(pc)
		if tag == "" {
			return nil, errors.New("server plugin requires an explicit tag")
		}
		seen[tag] = struct{}{}
		key, err := canonicalPluginConfig(pc)
		if err != nil {
			return nil, err
		}
		if oldKey, ok := oldByTag[tag]; !ok || oldKey != key {
			changed = append(changed, tag)
		}
	}
	for tag := range oldByTag {
		if _, ok := seen[tag]; !ok {
			changed = append(changed, tag)
		}
	}
	sort.Strings(changed)
	return changed, nil
}

func pluginConfigTag(pc PluginConfig) string { return strings.TrimSpace(pc.Tag) }

func canonicalPluginConfig(pc PluginConfig) (string, error) {
	type canonical struct {
		Tag  string          `json:"tag"`
		Type string          `json:"type"`
		Args json.RawMessage `json:"args,omitempty"`
	}
	c := canonical{Tag: pluginConfigTag(pc), Type: pc.Type}
	if pc.Args != nil {
		data, err := json.Marshal(pc.Args)
		if err != nil {
			return "", fmt.Errorf("marshal args of plugin %s: %w", pc.Tag, err)
		}
		c.Args = data
	}
	data, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// entryTagsFromArgs extracts entry/exec plugin tags from a server plugin's args.
func entryTagsFromArgs(args any) []string {
	seen := make(map[string]struct{})
	var out []string
	var visit func(v reflect.Value, depth int)
	visit = func(v reflect.Value, depth int) {
		if depth > 6 || !v.IsValid() {
			return
		}
		for v.Kind() == reflect.Ptr || v.Kind() == reflect.Interface {
			if v.IsNil() {
				return
			}
			v = v.Elem()
		}
		switch v.Kind() {
		case reflect.Map:
			if v.Type().Key().Kind() != reflect.String {
				return
			}
			for _, key := range v.MapKeys() {
				name := strings.ToLower(key.String())
				value := v.MapIndex(key)
				if name == "entry" || name == "exec" {
					if s, ok := value.Interface().(string); ok && strings.TrimSpace(s) != "" {
						if _, dup := seen[s]; !dup {
							seen[s] = struct{}{}
							out = append(out, s)
						}
					}
					continue
				}
				visit(value, depth+1)
			}
		case reflect.Slice, reflect.Array:
			for i := 0; i < v.Len(); i++ {
				visit(v.Index(i), depth+1)
			}
		case reflect.Struct:
			t := v.Type()
			for i := 0; i < v.NumField(); i++ {
				field := t.Field(i)
				if field.PkgPath != "" {
					continue
				}
				name := strings.ToLower(strings.Split(field.Tag.Get("yaml"), ",")[0])
				if name == "entry" || name == "exec" {
					if s, ok := v.Field(i).Interface().(string); ok && strings.TrimSpace(s) != "" {
						if _, dup := seen[s]; !dup {
							seen[s] = struct{}{}
							out = append(out, s)
						}
					}
					continue
				}
				visit(v.Field(i), depth+1)
			}
		}
	}
	visit(reflect.ValueOf(args), 0)
	return out
}

func validateServerEntries(gen *generation) error {
	for _, pc := range gen.serverConfigs {
		if pc.Type == "http_server" {
			// http_server resolves entries lazily; make sure they exist.
			if len(entryTagsFromArgs(pc.Args)) == 0 {
				continue
			}
		}
		for _, entry := range entryTagsFromArgs(pc.Args) {
			if _, ok := gen.plugins[entry]; !ok {
				return fmt.Errorf("server plugin %s references unknown entry plugin %s", pc.Tag, entry)
			}
		}
	}
	return nil
}

// ServerConfigChangedError means the reload only changed DNS listener/server
// configuration, which needs a process restart to take effect.
type ServerConfigChangedError struct {
	Tags []string
}

func (e *ServerConfigChangedError) Error() string {
	return fmt.Sprintf("server/listener plugin configuration changed (%s); a process restart is required for those changes", strings.Join(e.Tags, ", "))
}

// ReloadResult describes a successful hot reload.
type ReloadResult struct {
	Applied      bool   `json:"applied"`
	Generation   uint64 `json:"generation"`
	PluginCount  int    `json:"plugin_count"`
	ConfigFile   string `json:"config_file"`
	ConfigSHA256 string `json:"config_sha256"`
	DurationMS   int64  `json:"duration_ms"`
}

// ValidationResult describes a successful config validation.
type ValidationResult struct {
	Valid        bool     `json:"valid"`
	PluginCount  int      `json:"plugin_count"`
	Warnings     []string `json:"warnings"`
	ConfigSHA256 string   `json:"config_sha256"`
	ServerConfig int      `json:"server_config_count"`
}

func configSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ReloadFromFile parses path (including its include files), builds a new plugin
// generation and atomically activates it. DNS listeners are preserved.
func (m *Mosdns) ReloadFromFile(path string) (*ReloadResult, error) {
	data, err := osReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}
	cfg, err := ParseConfigBytes(data)
	if err != nil {
		return nil, fmt.Errorf("parse config file: %w", err)
	}
	started := time.Now()

	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	current := m.current.Load()
	next, err := m.buildGeneration(cfg, filepath.Dir(path), current, false)
	if err != nil {
		return nil, err
	}
	old := m.current.Swap(next)
	m.setConfigPath(path)
	// Retirement must not block the reload request itself: the request runs
	// inside the previous generation's API handler, which holds a read lock on
	// that generation. Wait for in-flight queries in the background instead.
	if old != nil {
		go old.retire(m.logger)
	}
	oldID := uint64(0)
	if old != nil {
		oldID = old.id
	}
	m.logger.Info("plugin generation reloaded",
		zap.Uint64("oldGeneration", oldID),
		zap.Uint64("generation", next.id),
		zap.String("config", path),
		zap.Duration("duration", time.Since(started)),
	)
	return &ReloadResult{
		Applied:      true,
		Generation:   next.id,
		PluginCount:  len(next.plugins) - len(next.serverTags) - len(next.presetTags),
		ConfigFile:   path,
		ConfigSHA256: configSHA256(data),
		DurationMS:   time.Since(started).Milliseconds(),
	}, nil
}

// ValidateConfigBytes builds a throwaway generation from data without touching
// the active one. Server/listener changes are reported as an error.
func (m *Mosdns) ValidateConfigBytes(data []byte, baseDir string) (*ValidationResult, error) {
	cfg, err := ParseConfigBytes(data)
	if err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	m.reloadMu.Lock()
	defer m.reloadMu.Unlock()
	current := m.current.Load()
	next, err := m.buildGeneration(cfg, baseDir, current, false)
	if err != nil {
		return nil, err
	}
	defer next.discard()
	return &ValidationResult{
		Valid:        true,
		PluginCount:  len(next.plugins) - len(next.serverTags) - len(next.presetTags),
		Warnings:     []string{},
		ConfigSHA256: configSHA256(data),
		ServerConfig: len(next.serverConfigs),
	}, nil
}

// ValidateConfigFile is ValidateConfigBytes for a file path.
func (m *Mosdns) ValidateConfigFile(path string) (*ValidationResult, error) {
	data, err := osReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}
	return m.ValidateConfigBytes(data, filepath.Dir(path))
}

// flattenConfig resolves include files relative to baseDir and returns a single
// plugin list in the same order the original loader used (includes first).
func flattenConfig(cfg *Config, baseDir string) (*Config, error) {
	out := &Config{Log: cfg.Log, API: cfg.API}
	if err := flattenInto(out, cfg, baseDir, 0); err != nil {
		return nil, err
	}
	return out, nil
}

func flattenInto(out *Config, cfg *Config, baseDir string, depth int) error {
	const maxIncludeDepth = 8
	if depth > maxIncludeDepth {
		return errors.New("maximum include depth reached")
	}
	for _, include := range cfg.Include {
		path := include
		if !filepath.IsAbs(path) {
			path = filepath.Join(baseDir, path)
		}
		data, err := osReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read include config %s: %w", include, err)
		}
		sub, err := ParseConfigBytes(data)
		if err != nil {
			return fmt.Errorf("failed to parse include config %s: %w", include, err)
		}
		if err := flattenInto(out, sub, filepath.Dir(path), depth+1); err != nil {
			return err
		}
	}
	out.Plugins = append(out.Plugins, cfg.Plugins...)
	return nil
}

// RefreshConfigPath records the config file used at startup so the
// config_manager plugin can reload it later.
func (m *Mosdns) RefreshConfigPath(path string) { m.setConfigPath(path) }

func osReadFile(path string) ([]byte, error) { return os.ReadFile(path) }
