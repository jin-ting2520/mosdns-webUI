package ippref

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	generatedBlackholeTag = "ip_pref_blackhole"
	generatedCFSetTag     = "ip_pref_cf_set"
	appliedStateKey       = "ip_pref_applied"
)

type cfPlan struct {
	CIDRs []string
	IPv4  []string
	IPv6  []string
}

type ghPlan struct {
	Domain string
	IPv4   []string
	IPv6   []string
}

// buildManagedConfigContent injects/replaces the ip_set + black_hole plugin
// block in the current mosdns config while preserving all other plugins and
// comments. It also ensures forward_routes invokes the block after the upstream
// response is available (dynamic_upstreams) and before accept.
func buildManagedConfigContent(current string, cf *cfPlan, gh []ghPlan) (string, int, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(current), &root); err != nil {
		return "", 0, fmt.Errorf("parse mosdns config: %w", err)
	}
	if len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return "", 0, errors.New("mosdns config must be a YAML mapping")
	}
	document := root.Content[0]
	plugins := mappingValue(document, "plugins")
	if plugins == nil || plugins.Kind != yaml.SequenceNode {
		return "", 0, errors.New("mosdns config has no plugins list")
	}
	removePlugin(plugins, generatedBlackholeTag)
	removePlugin(plugins, generatedCFSetTag)

	ruleCount := 0
	generated := make([]*yaml.Node, 0, 2)
	if cf != nil {
		ipSetSnippet, count := buildCFSetSnippet(cf)
		if count > 0 {
			ipSetNode, err := parsePluginNode(ipSetSnippet)
			if err != nil {
				return "", 0, err
			}
			generated = append(generated, ipSetNode)
		}
	}
	sequenceSnippet, count := buildBlackholeSnippet(cf, gh)
	sequenceNode, err := parsePluginNode(sequenceSnippet)
	if err != nil {
		return "", 0, err
	}
	generated = append(generated, sequenceNode)
	ruleCount += count
	// Sequence plugins resolve referenced tags while loading, so insert the
	// generated block before forward_routes (which references $ip_pref_blackhole).
	insertAt := len(plugins.Content)
	for index, plugin := range plugins.Content {
		tag := mappingValue(plugin, "tag")
		if tag != nil && tag.Value == "forward_routes" {
			insertAt = index
			break
		}
	}
	plugins.Content = append(plugins.Content, make([]*yaml.Node, len(generated))...)
	copy(plugins.Content[insertAt+len(generated):], plugins.Content[insertAt:len(plugins.Content)-len(generated)])
	copy(plugins.Content[insertAt:], generated)
	if err := ensureForwardHook(document); err != nil {
		return "", 0, err
	}
	var output bytes.Buffer
	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)
	if err := encoder.Encode(&root); err != nil {
		return "", 0, fmt.Errorf("encode mosdns config: %w", err)
	}
	_ = encoder.Close()
	return output.String(), ruleCount, nil
}

func buildCFSetSnippet(cf *cfPlan) (string, int) {
	if cf == nil || len(cf.CIDRs) == 0 {
		return "", 0
	}
	var builder strings.Builder
	builder.WriteString("tag: " + generatedCFSetTag + "\n")
	builder.WriteString("type: ip_set\n")
	builder.WriteString("args:\n")
	builder.WriteString("  ips:\n")
	for _, cidr := range cf.CIDRs {
		builder.WriteString("    - " + cidr + "\n")
	}
	return builder.String(), len(cf.CIDRs)
}

func buildBlackholeSnippet(cf *cfPlan, gh []ghPlan) (string, int) {
	var builder strings.Builder
	builder.WriteString("tag: " + generatedBlackholeTag + "\n")
	builder.WriteString("type: sequence\n")
	args := make([]string, 0)
	for _, plan := range gh {
		ips := append(append([]string(nil), plan.IPv4...), plan.IPv6...)
		if plan.Domain == "" || len(ips) == 0 {
			continue
		}
		args = append(args, fmt.Sprintf("  - matches:\n      - qname full:%s\n    exec: black_hole %s\n", plan.Domain, strings.Join(ips, " ")))
	}
	if cf != nil {
		ips := append(append([]string(nil), cf.IPv4...), cf.IPv6...)
		if len(ips) > 0 && len(cf.CIDRs) > 0 {
			args = append(args, fmt.Sprintf("  - matches:\n      - resp_ip $%s\n    exec: black_hole %s\n", generatedCFSetTag, strings.Join(ips, " ")))
		}
	}
	if len(args) == 0 {
		builder.WriteString("args: []\n")
		return builder.String(), 0
	}
	builder.WriteString("args:\n")
	for _, arg := range args {
		builder.WriteString(arg)
	}
	return builder.String(), len(args)
}

func parsePluginNode(snippet string) (*yaml.Node, error) {
	var node yaml.Node
	if err := yaml.Unmarshal([]byte(snippet), &node); err != nil {
		return nil, fmt.Errorf("build generated plugin: %w", err)
	}
	if len(node.Content) == 0 || node.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("generated plugin is not a YAML mapping")
	}
	return node.Content[0], nil
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}
	return nil
}

func removePlugin(plugins *yaml.Node, tag string) {
	kept := plugins.Content[:0]
	for _, plugin := range plugins.Content {
		if mappingValue(plugin, "tag") != nil && mappingValue(plugin, "tag").Value == tag {
			continue
		}
		kept = append(kept, plugin)
	}
	plugins.Content = kept
}

func pluginByTag(plugins *yaml.Node, tag string) *yaml.Node {
	for _, plugin := range plugins.Content {
		tagNode := mappingValue(plugin, "tag")
		if tagNode != nil && tagNode.Value == tag {
			return plugin
		}
	}
	return nil
}

// ensureForwardHook inserts "- exec: $ip_pref_blackhole" after the
// "$dynamic_upstreams" step of forward_routes (or appends it when the default
// sequence was customized).
func ensureForwardHook(document *yaml.Node) error {
	plugins := mappingValue(document, "plugins")
	forward := pluginByTag(plugins, "forward_routes")
	if forward == nil {
		return errors.New("mosdns config has no forward_routes sequence; cannot install black_hole hook")
	}
	args := mappingValue(forward, "args")
	if args == nil || args.Kind != yaml.SequenceNode {
		return errors.New("forward_routes has no sequence args")
	}
	kept := args.Content[:0]
	for _, item := range args.Content {
		if exec := mappingValue(item, "exec"); exec != nil && exec.Value == "$"+generatedBlackholeTag {
			continue
		}
		kept = append(kept, item)
	}
	args.Content = kept
	hook := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "exec"},
		{Kind: yaml.ScalarNode, Value: "$" + generatedBlackholeTag},
	}}
	insertAt := len(args.Content)
	for index, item := range args.Content {
		if exec := mappingValue(item, "exec"); exec != nil && exec.Value == "$dynamic_upstreams" {
			insertAt = index + 1
			break
		}
	}
	args.Content = append(args.Content, nil)
	copy(args.Content[insertAt+1:], args.Content[insertAt:])
	args.Content[insertAt] = hook
	return nil
}

// extractAppliedStates reads the applied-state JSON from system_state.
func (s *Service) loadAppliedStates(ctx context.Context) (appliedConfig, error) {
	states := appliedConfig{}
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value_json FROM system_state WHERE key=?`, appliedStateKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return states, nil
	}
	if err != nil {
		return states, err
	}
	if err := json.Unmarshal([]byte(raw), &states); err != nil {
		return appliedConfig{}, fmt.Errorf("decode applied ip preference state: %w", err)
	}
	return states, nil
}

func (s *Service) saveAppliedStates(ctx context.Context, states appliedConfig) error {
	data, err := json.Marshal(states)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO system_state(key,value_json,updated_at_ms) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at_ms=excluded.updated_at_ms`, appliedStateKey, string(data), time.Now().UnixMilli())
	return err
}
