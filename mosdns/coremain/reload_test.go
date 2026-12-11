package coremain_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/IrineSistiana/mosdns/v5/coremain"
	"github.com/IrineSistiana/mosdns/v5/pkg/query_context"
	_ "github.com/IrineSistiana/mosdns/v5/plugin"
)

type testCounterArgs struct {
	Value string `yaml:"value"`
}

var (
	testCounterMu     sync.Mutex
	testCounterClosed = map[string]*atomic.Int32{}
)

func closedCounter(value string) *atomic.Int32 {
	testCounterMu.Lock()
	defer testCounterMu.Unlock()
	c, ok := testCounterClosed[value]
	if !ok {
		c = new(atomic.Int32)
		testCounterClosed[value] = c
	}
	return c
}

type testCounterPlugin struct{ value string }

func (p *testCounterPlugin) Exec(context.Context, *query_context.Context) error { return nil }
func (p *testCounterPlugin) Close() error {
	closedCounter(p.value).Add(1)
	return nil
}

func init() {
	coremain.RegNewPluginFunc("test_counter", func(_ *coremain.BP, raw any) (any, error) {
		args := raw.(*testCounterArgs)
		return &testCounterPlugin{value: args.Value}, nil
	}, func() any { return new(testCounterArgs) })
}

func writeConfig(t *testing.T, path, listen, value string) {
	t.Helper()
	cfg := `log:
  level: error
plugins:
  - tag: entry
    type: test_counter
    args:
      value: "` + value + `"
  - tag: udp
    type: udp_server
    args:
      entry: entry
      listen: "` + listen + `"
`
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReloadRebuildsPluginGraphAndRejectsServerChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeConfig(t, path, "127.0.0.1:0", "one")

	cfg, _, err := coremain.LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := coremain.NewMosdns(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.CloseWithErr(nil)
		_ = m.GetSafeClose().WaitClosed()
	})
	firstGen := m.GenerationInfo().Generation
	if p, ok := m.GetPlugin("entry").(*testCounterPlugin); !ok || p.value != "one" {
		t.Fatalf("initial entry plugin = %#v", m.GetPlugin("entry"))
	}

	// Reload with a changed non-server plugin must swap the generation and close
	// the old plugin instance.
	writeConfig(t, path, "127.0.0.1:0", "two")
	result, err := m.ReloadFromFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Applied || result.Generation <= firstGen {
		t.Fatalf("unexpected reload result: %+v", result)
	}
	if p, ok := m.GetPlugin("entry").(*testCounterPlugin); !ok || p.value != "two" {
		t.Fatalf("reloaded entry plugin = %#v", m.GetPlugin("entry"))
	}
	deadline := time.Now().Add(3 * time.Second)
	for closedCounter("one").Load() != 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := closedCounter("one").Load(); got != 1 {
		t.Fatalf("old generation plugin closed %d times, want 1", got)
	}
	if got := closedCounter("two").Load(); got != 0 {
		t.Fatalf("new generation plugin was closed")
	}

	// Changing a listener is rejected and keeps the active generation.
	writeConfig(t, path, "127.0.0.1:1", "three")
	_, err = m.ReloadFromFile(path)
	var changed *coremain.ServerConfigChangedError
	if !errors.As(err, &changed) {
		t.Fatalf("reload error = %v, want ServerConfigChangedError", err)
	}
	if !strings.Contains(err.Error(), "udp") {
		t.Fatalf("changed server tags = %v", err)
	}
	if p, ok := m.GetPlugin("entry").(*testCounterPlugin); !ok || p.value != "two" {
		t.Fatalf("rejected reload changed the active generation: %#v", m.GetPlugin("entry"))
	}
}

func TestValidateConfigDoesNotPublish(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeConfig(t, path, "127.0.0.1:0", "validate-a")
	cfg, _, err := coremain.LoadConfigFile(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := coremain.NewMosdns(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.CloseWithErr(nil)
		_ = m.GetSafeClose().WaitClosed()
	})
	gen := m.GenerationInfo().Generation

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Validate a different plugin instance (same listener config) so we can
	// prove that only the throwaway generation was closed.
	valid := strings.ReplaceAll(string(data), `value: "validate-a"`, `value: "validate-b"`)
	result, err := m.ValidateConfigBytes([]byte(valid), dir)
	if err != nil || !result.Valid {
		t.Fatalf("validate valid config: %+v %v", result, err)
	}
	if m.GenerationInfo().Generation != gen {
		t.Fatal("validation published a new generation")
	}
	if p, ok := m.GetPlugin("entry").(*testCounterPlugin); !ok || p.value != "validate-a" {
		t.Fatalf("validation changed active plugins")
	}
	if got := closedCounter("validate-a").Load(); got != 0 {
		t.Fatal("validation closed the active plugin")
	}
	if got := closedCounter("validate-b").Load(); got != 1 {
		t.Fatalf("validation did not close its throwaway plugin (closed=%d)", got)
	}

	// Invalid plugin type must be rejected.
	bad := []byte("plugins:\n  - tag: x\n    type: not_a_real_plugin\n")
	if _, err := m.ValidateConfigBytes(bad, dir); err == nil {
		t.Fatal("expected invalid plugin type error")
	}

	// Listener change is not hot-reloadable, validation reports it.
	changed := strings.ReplaceAll(string(data), "127.0.0.1:0", "127.0.0.1:1")
	if _, err := m.ValidateConfigBytes([]byte(changed), dir); err == nil {
		t.Fatal("expected server config changed error")
	} else {
		var changedErr *coremain.ServerConfigChangedError
		if !errors.As(err, &changedErr) {
			t.Fatalf("error = %v, want ServerConfigChangedError", err)
		}
	}
}

func TestConfigSchemaJSONIncludesPluginTypes(t *testing.T) {
	data, err := coremain.ConfigSchemaJSON()
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		TopLevel    []map[string]any `json:"top_level"`
		PluginTypes []struct {
			Type   string           `json:"type"`
			Fields []map[string]any `json:"fields"`
		} `json:"plugin_types"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	if len(schema.TopLevel) < 3 {
		t.Fatalf("top level schema too small: %d", len(schema.TopLevel))
	}
	found := map[string]bool{}
	for _, plugin := range schema.PluginTypes {
		found[plugin.Type] = true
	}
	for _, want := range []string{"udp_server", "sequence", "dynamic_rule_engine", "config_manager"} {
		if !found[want] {
			t.Fatalf("schema missing plugin type %s", want)
		}
	}
	if !strings.Contains(string(data), `"yaml": "entry"`) {
		t.Fatal("udp_server entry field missing from schema")
	}
}
