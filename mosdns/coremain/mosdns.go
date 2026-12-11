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
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/IrineSistiana/mosdns/v5/mlog"
	"github.com/IrineSistiana/mosdns/v5/pkg/safe_close"
	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/zap"
)

// Mosdns is a running mosdns instance. Its plugin graph is a generation that
// can be rebuilt atomically at runtime via Reload; DNS servers keep their
// listeners and dispatch each query to the currently active generation.
type Mosdns struct {
	logger *zap.Logger

	// current is the active generation. building is non-nil only while a new
	// generation is being constructed, so plugin Init code can resolve tags and
	// metrics against the being-built graph.
	current  atomic.Pointer[generation]
	building atomic.Pointer[generation]
	nextID   atomic.Uint64
	reloadMu sync.Mutex

	sc *safe_close.SafeClose

	// configPath is the last config file used by NewServer/ReloadFromFile.
	configPath atomic.Value // string
	started    time.Time
}

// NewMosdns initializes a mosdns instance and its plugin graph (generation 1).
func NewMosdns(cfg *Config) (*Mosdns, error) {
	lg, err := mlog.NewLogger(cfg.Log)
	if err != nil {
		return nil, fmt.Errorf("failed to init logger: %w", err)
	}

	m := &Mosdns{
		logger:  lg,
		sc:      safe_close.NewSafeClose(),
		started: time.Now(),
	}
	// The initial generation owns the DNS servers/listeners.
	gen, err := m.buildGeneration(cfg, "", nil, true)
	if err != nil {
		m.sc.SendCloseSignal(err)
		_ = m.sc.WaitClosed()
		return nil, err
	}
	m.current.Store(gen)
	m.logger.Info("main plugin generation loaded", zap.Uint64("generation", gen.id), zap.Int("plugins", len(gen.plugins)))

	// Start the internal API http server. Its handler follows the active
	// generation, so plugin APIs from a reloaded generation are served too.
	if httpAddr := cfg.API.HTTP; len(httpAddr) > 0 {
		httpServer := &http.Server{
			Addr:    httpAddr,
			Handler: http.HandlerFunc(m.serveAPI),
		}
		m.sc.Attach(func(done func(), closeSignal <-chan struct{}) {
			defer done()
			errChan := make(chan error, 1)
			go func() {
				m.logger.Info("starting api http server", zap.String("addr", httpAddr))
				errChan <- httpServer.ListenAndServe()
			}()
			select {
			case err := <-errChan:
				m.sc.SendCloseSignal(err)
			case <-closeSignal:
				_ = httpServer.Close()
			}
		})
	}

	// Close plugins on shutdown.
	m.sc.Attach(func(done func(), closeSignal <-chan struct{}) {
		go func() {
			defer done()
			<-closeSignal
			m.logger.Info("starting shutdown sequences")
			if current := m.current.Load(); current != nil {
				current.shutdown(m.logger)
			}
			m.logger.Info("all plugins were closed")
		}()
	})

	return m, nil
}

// NewTestMosdnsWithPlugins returns a mosdns instance for testing.
func NewTestMosdnsWithPlugins(p map[string]any) *Mosdns {
	m := &Mosdns{
		logger:  mlog.Nop(),
		sc:      safe_close.NewSafeClose(),
		started: time.Now(),
	}
	gen := newGeneration(m.nextID.Add(1))
	if p == nil {
		p = make(map[string]any)
	}
	// Tests may add plugins to the map after constructing the Mosdns instance.
	gen.plugins = p
	m.current.Store(gen)
	return m
}

func (m *Mosdns) GetSafeClose() *safe_close.SafeClose { return m.sc }

// CloseWithErr is a shortcut for m.sc.SendCloseSignal.
func (m *Mosdns) CloseWithErr(err error) { m.sc.SendCloseSignal(err) }

// Logger returns a non-nil logger.
func (m *Mosdns) Logger() *zap.Logger { return m.logger }

// GetPlugin returns a plugin of the currently active generation. During a
// reload build it resolves against the being-built generation.
func (m *Mosdns) GetPlugin(tag string) any {
	if building := m.building.Load(); building != nil {
		return building.plugins[tag]
	}
	if current := m.current.Load(); current != nil {
		return current.plugins[tag]
	}
	return nil
}

// EntryExists reports whether tag exists in the active (or being-built)
// generation. Server plugins use it during Init to fail fast instead of
// discovering a bad entry on the first query.
func (m *Mosdns) EntryExists(tag string) bool {
	if building := m.building.Load(); building != nil {
		_, ok := building.plugins[tag]
		return ok
	}
	if current := m.current.Load(); current != nil {
		_, ok := current.plugins[tag]
		return ok
	}
	return false
}

// GetMetricsReg returns a prometheus.Registerer with a prefix of "mosdns_"
// bound to the being-built or active generation.
func (m *Mosdns) GetMetricsReg() prometheus.Registerer {
	if building := m.building.Load(); building != nil {
		return prometheus.WrapRegistererWithPrefix("mosdns_", building.metricsReg)
	}
	if current := m.current.Load(); current != nil {
		return prometheus.WrapRegistererWithPrefix("mosdns_", current.metricsReg)
	}
	return prometheus.WrapRegistererWithPrefix("mosdns_", prometheus.NewRegistry())
}

// GetAPIRouter returns the API router of the active generation. Mutating it
// after the generation was published is not supported.
func (m *Mosdns) GetAPIRouter() *chi.Mux {
	if building := m.building.Load(); building != nil {
		return building.mux
	}
	if current := m.current.Load(); current != nil {
		return current.mux
	}
	return chi.NewRouter()
}

// RegPluginAPI mounts a plugin API into the generation currently being built
// (plugin Init time) or the active generation as a fallback.
func (m *Mosdns) RegPluginAPI(tag string, mux *chi.Mux) {
	if building := m.building.Load(); building != nil {
		building.mux.Mount("/plugins/"+tag, mux)
		return
	}
	if current := m.current.Load(); current != nil {
		current.mux.Mount("/plugins/"+tag, mux)
	}
}

// serveAPI dispatches API requests to the active generation while holding its
// read lock so a reload cannot close plugin API handlers mid-request.
func (m *Mosdns) serveAPI(w http.ResponseWriter, r *http.Request) {
	for attempt := 0; attempt < 3; attempt++ {
		gen := m.current.Load()
		if gen == nil {
			http.Error(w, "mosdns is not ready", http.StatusServiceUnavailable)
			return
		}
		gen.mu.RLock()
		if gen.closed {
			gen.mu.RUnlock()
			continue
		}
		gen.mux.ServeHTTP(w, r)
		gen.mu.RUnlock()
		return
	}
	http.Error(w, "mosdns is reloading", http.StatusServiceUnavailable)
}

// EntryHandle pins the active generation for the duration of one DNS query.
// DNS server handlers get the entry plugin from it. It must be released.
type EntryHandle struct {
	m   *Mosdns
	gen *generation
}

func (m *Mosdns) AcquireEntry() *EntryHandle { return &EntryHandle{m: m} }

// Get returns the entry plugin. It retries if the generation was retired
// between the pointer load and the lock acquisition.
func (h *EntryHandle) Get(tag string) any {
	for attempt := 0; attempt < 3; attempt++ {
		gen := h.m.current.Load()
		if gen == nil {
			return nil
		}
		gen.mu.RLock()
		if gen.closed {
			gen.mu.RUnlock()
			continue
		}
		h.gen = gen
		return gen.plugins[tag]
	}
	return nil
}

// Release releases the generation read lock.
func (h *EntryHandle) Release() {
	if h.gen != nil {
		h.gen.mu.RUnlock()
		h.gen = nil
	}
}

// GenerationInfo is a read-only snapshot of the active generation.
type GenerationInfo struct {
	Generation       uint64 `json:"generation"`
	PluginCount      int    `json:"plugin_count"`
	ServerCount      int    `json:"server_count"`
	CreatedAtUnixMS  int64  `json:"created_at_unix_ms"`
	LastReloadUnixMS int64  `json:"last_reload_unix_ms"`
}

// GenerationInfo returns the active generation metadata.
func (m *Mosdns) GenerationInfo() GenerationInfo {
	gen := m.current.Load()
	if gen == nil {
		return GenerationInfo{}
	}
	gen.mu.RLock()
	defer gen.mu.RUnlock()
	return GenerationInfo{
		Generation:       gen.id,
		PluginCount:      len(gen.plugins) - len(gen.serverTags) - len(gen.presetTags),
		ServerCount:      len(gen.serverTags),
		CreatedAtUnixMS:  gen.createdAt.UnixMilli(),
		LastReloadUnixMS: gen.createdAt.UnixMilli(),
	}
}

// ConfigPath returns the last config file path successfully loaded/reloaded.
func (m *Mosdns) ConfigPath() string {
	value, _ := m.configPath.Load().(string)
	return value
}

func (m *Mosdns) setConfigPath(path string) { m.configPath.Store(path) }

// MosdnsBase is the upstream mosdns commit this build is based on. It is set
// via -ldflags so plugin status endpoints do not hard-code a stale version.
var MosdnsBase = "unknown"
