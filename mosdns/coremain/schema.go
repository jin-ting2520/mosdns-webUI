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
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/IrineSistiana/mosdns/v5/mlog"
)

// SchemaField is a JSON-friendly description of one config field. It is
// generated from the real plugin Args structs via reflection so the WebUI can
// render typed forms for every parameter without duplicating schemas in the
// controller.
type SchemaField struct {
	Name     string        `json:"name"`
	YAML     string        `json:"yaml"`
	Type     string        `json:"type"`
	Kind     string        `json:"kind,omitempty"`
	Fields   []SchemaField `json:"fields,omitempty"`
	Items    *SchemaField  `json:"items,omitempty"`
	Additional *SchemaField `json:"additional_properties,omitempty"`
	Enum     []string      `json:"enum,omitempty"`
}

// PluginSchema describes the args object of one plugin type.
type PluginSchema struct {
	Type   string        `json:"type"`
	Fields []SchemaField `json:"fields"`
}

// ConfigSchema is the full configuration schema served to the controller.
type ConfigSchema struct {
	TopLevel    []SchemaField  `json:"top_level"`
	PluginTypes []PluginSchema `json:"plugin_types"`
}

var schemaEnums = map[string][]string{
	"mode":         {"race", "weighted", "failover"},
	"overload_action": {"servfail", "refused", "drop"},
	"ecs.mode":     {"off", "client_subnet", "fixed_subnet"},
	"address_family_mode": {"dual_stack", "prefer_ipv4", "prefer_ipv6", "ipv4_only", "ipv6_only"},
	"result_class": {"success", "negative_answer", "policy_block", "processing_error"},
	"match_type":   {"full", "domain", "regexp"},
	"category":     {"access", "route", "logging", "answer"},
	"action":       {"allow", "block", "upstream", "no_log", "static"},
}

// ConfigSchemaJSON returns the schema as pretty JSON.
func ConfigSchemaJSON() ([]byte, error) {
	schema := ConfigSchema{
		TopLevel: []SchemaField{
			{Name: "Log", YAML: "log", Type: "object", Kind: "object", Fields: structFields(reflect.TypeOf(mlog.LogConfig{}), 1, map[reflect.Type]bool{})},
			{Name: "Include", YAML: "include", Type: "array", Kind: "array", Items: &SchemaField{Type: "string", Kind: "string"}},
			{Name: "Plugins", YAML: "plugins", Type: "array", Kind: "array", Items: &SchemaField{Type: "object", Kind: "object", Fields: []SchemaField{
				{Name: "Tag", YAML: "tag", Type: "string", Kind: "string"},
				{Name: "Type", YAML: "type", Type: "string", Kind: "string"},
				{Name: "Args", YAML: "args", Type: "any", Kind: "any"},
			}}},
			{Name: "API", YAML: "api", Type: "object", Kind: "object", Fields: []SchemaField{
				{Name: "HTTP", YAML: "http", Type: "string", Kind: "string"},
			}},
		},
	}
	types := GetAllPluginTypes()
	sort.Strings(types)
	for _, typ := range types {
		typeInfo, ok := GetPluginType(typ)
		if !ok || typeInfo.NewArgs == nil {
			continue
		}
		args := typeInfo.NewArgs()
		t := reflect.TypeOf(args)
		schema.PluginTypes = append(schema.PluginTypes, PluginSchema{Type: typ, Fields: structFields(t, 0, map[reflect.Type]bool{})})
	}
	return json.MarshalIndent(schema, "", "  ")
}

func structFields(t reflect.Type, depth int, seen map[reflect.Type]bool) []SchemaField {
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || depth > 8 {
		return nil
	}
	if seen[t] {
		return nil
	}
	seen[t] = true
	defer delete(seen, t)
	fields := make([]SchemaField, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // unexported
			continue
		}
		yamlName := strings.Split(f.Tag.Get("yaml"), ",")[0]
		if yamlName == "-" {
			continue
		}
		if yamlName == "" {
			yamlName = strings.ToLower(f.Name)
		}
		field := schemaForType(f.Type, depth+1, seen)
		field.Name = f.Name
		field.YAML = yamlName
		if enum, ok := schemaEnums[yamlName]; ok {
			field.Enum = enum
		}
		fields = append(fields, field)
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].YAML < fields[j].YAML })
	return fields
}

func schemaForType(t reflect.Type, depth int, seen map[reflect.Type]bool) SchemaField {
	if t == nil {
		return SchemaField{Type: "any", Kind: "any"}
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == reflect.TypeOf(time.Time{}) || t == reflect.TypeOf(time.Duration(0)) {
		return SchemaField{Type: "string", Kind: "string"}
	}
	switch t.Kind() {
	case reflect.String:
		return SchemaField{Type: "string", Kind: "string"}
	case reflect.Bool:
		return SchemaField{Type: "boolean", Kind: "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return SchemaField{Type: "integer", Kind: "integer"}
	case reflect.Float32, reflect.Float64:
		return SchemaField{Type: "number", Kind: "number"}
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return SchemaField{Type: "string", Kind: "string"}
		}
		item := schemaForType(t.Elem(), depth+1, seen)
		return SchemaField{Type: "array", Kind: "array", Items: &item}
	case reflect.Map:
		additional := schemaForType(t.Elem(), depth+1, seen)
		return SchemaField{Type: "object", Kind: "object", Additional: &additional}
	case reflect.Struct:
		return SchemaField{Type: "object", Kind: "object", Fields: structFields(t, depth+1, seen)}
	case reflect.Interface:
		return SchemaField{Type: "any", Kind: "any"}
	default:
		return SchemaField{Type: "string", Kind: "string"}
	}
}
