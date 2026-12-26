package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/goccy/go-yaml"
)

// Config holds the subset of sen configuration needed by the launcher and
// combat server (LLM settings are intentionally ignored for now).
type Config struct {
	Opponents []string `yaml:"opponents"`
}

// Load parses a YAML config file at path. An empty file returns an empty Config.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("config %q: %w", path, err)
		}
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	if len(bytes.TrimSpace(raw)) == 0 {
		return Config{}, nil
	}

	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %q: %w", path, err)
	}

	seen := make(map[string]struct{}, len(cfg.Opponents))
	clean := make([]string, 0, len(cfg.Opponents))
	for _, entry := range cfg.Opponents {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		if _, dup := seen[entry]; dup {
			continue
		}
		seen[entry] = struct{}{}
		clean = append(clean, entry)
	}
	cfg.Opponents = clean

	return cfg, nil
}
