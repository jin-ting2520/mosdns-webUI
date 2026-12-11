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
	"bytes"
	"fmt"

	"github.com/IrineSistiana/mosdns/v5/mlog"
	"github.com/go-viper/mapstructure/v2"
	"github.com/spf13/viper"
)

// configDecoderOptions is shared by file loading and runtime reload so both
// paths reject unknown/misspelled fields identically.
func configDecoderOptions(cfg *mapstructure.DecoderConfig) {
	cfg.ErrorUnused = true
	cfg.TagName = "yaml"
	cfg.WeaklyTypedInput = true
}

// ParseConfigBytes parses a mosdns YAML config from memory. Include files are
// not resolved here; callers should use flattenConfig/ValidateConfigBytes or
// ReloadFromFile which pass the config file directory as base.
func ParseConfigBytes(data []byte) (*Config, error) {
	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}
	cfg := new(Config)
	if err := v.Unmarshal(cfg, configDecoderOptions); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config: %w", err)
	}
	return cfg, nil
}

// LoadConfigFile loads a config file using the same strict parsing as startup.
func LoadConfigFile(path string) (*Config, string, error) {
	return loadConfig(path)
}

type Config struct {
	Log     mlog.LogConfig `yaml:"log"`
	Include []string       `yaml:"include"`
	Plugins []PluginConfig `yaml:"plugins"`
	API     APIConfig      `yaml:"api"`
}

// PluginConfig represents a plugin config
type PluginConfig struct {
	// Tag for this plugin. Optional. If omitted, this plugin will
	// be registered with a random tag.
	Tag string `yaml:"tag"`

	// Type, required.
	Type string `yaml:"type"`

	// Args, might be required by some plugins.
	// The type of Args is depended on RegNewPluginFunc.
	// If it's a map[string]any, it will be converted by mapstruct.
	Args any `yaml:"args"`
}

type APIConfig struct {
	HTTP string `yaml:"http"`
}
