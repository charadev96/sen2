package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"

	"github.com/goccy/go-yaml"
)

// Config holds the sen2 launcher, opponent, and LLM agent configuration.
type Config struct {
	Opponents []string       `yaml:"opponents"`
	LLM       LLMConfig      `yaml:"llm"`
	Actor     ActorConfig    `yaml:"actor"`
	Narrator  NarratorConfig `yaml:"narrator"`
}

// LLMConfig configures OpenRouter credentials and reusable model profiles.
type LLMConfig struct {
	APIKey string        `yaml:"api_key"`
	Models []ModelConfig `yaml:"models"`
}

// ModelConfig configures an OpenRouter model ID, reasoning effort, and pricing tier.
type ModelConfig struct {
	ID    string `yaml:"id"`
	Think string `yaml:"think,omitempty"`
	Tier  string `yaml:"tier,omitempty"`
}

// PostPrompt configures optional trailing messages appended at the end of
// conversation history in fixed order: system, user, assistant.
type PostPrompt struct {
	System    string `yaml:"system,omitempty"`
	User      string `yaml:"user,omitempty"`
	Assistant string `yaml:"assistant,omitempty"`
}

// ActorConfig configures the optional actor agent that picks actions for
// agent-controlled sides. When disabled, agent-controlled modes are unavailable
// (only human vs human). Defaults to enabled if omitted from config.
type ActorConfig struct {
	Enabled bool         `yaml:"enabled"`
	Model   string       `yaml:"model"`
	Context ActorContext `yaml:"context"`
}

// ActorContext configures the mechanical context window for the actor.
type ActorContext struct {
	System string     `yaml:"system"`
	Deltas int        `yaml:"deltas"`
	Post   PostPrompt `yaml:"post,omitempty"`
}

// NarratorConfig configures the optional combat narrator agent.
type NarratorConfig struct {
	Enabled bool            `yaml:"enabled"`
	Opening bool            `yaml:"opening"`
	Model   string          `yaml:"model"`
	Context NarratorContext `yaml:"context"`
}

// NarratorContext configures the multi-turn context window for the narrator.
type NarratorContext struct {
	System   string     `yaml:"system"`
	Opening  string     `yaml:"opening,omitempty"`
	Messages int        `yaml:"messages"`
	Deltas   int        `yaml:"deltas"`
	Post     PostPrompt `yaml:"post,omitempty"`
}

// Load parses a YAML config file at path. An empty file returns a default Config.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, fmt.Errorf("config %q: %w", path, err)
		}
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	cfg := Config{
		Actor: ActorConfig{
			Enabled: true,
		},
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			return Config{}, fmt.Errorf("parse config %q: %w", path, err)
		}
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

	if cfg.Actor.Context.Deltas <= 0 {
		cfg.Actor.Context.Deltas = 5
	}
	if cfg.Narrator.Context.Messages <= 0 {
		cfg.Narrator.Context.Messages = 20
	}
	if cfg.Narrator.Context.Deltas <= 0 {
		cfg.Narrator.Context.Deltas = 5
	}

	return cfg, nil
}

// ResolveAPIKey returns the configured OpenRouter API key or falls back to
// the OPENROUTER_API_KEY environment variable.
func (c Config) ResolveAPIKey() string {
	if key := strings.TrimSpace(c.LLM.APIKey); key != "" {
		return key
	}
	return strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY"))
}

// RuntimeEqual reports whether two configs have identical non-opponent runtime
// settings (LLM, Actor, and Narrator).
func RuntimeEqual(a, b Config) bool {
	return reflect.DeepEqual(a.LLM, b.LLM) &&
		reflect.DeepEqual(a.Actor, b.Actor) &&
		reflect.DeepEqual(a.Narrator, b.Narrator)
}

// ResolveModel returns the ModelConfig matching id, or a bare ModelConfig
// with ID set to id if not explicitly listed under llm.models.
func (c Config) ResolveModel(id string) ModelConfig {
	id = strings.TrimSpace(id)
	for _, m := range c.LLM.Models {
		if strings.TrimSpace(m.ID) == id {
			m.ID = id
			m.Think = strings.TrimSpace(m.Think)
			m.Tier = strings.TrimSpace(m.Tier)
			return m
		}
	}
	return ModelConfig{ID: id}
}

// AvailableModels returns all unique configured models from llm.models along
// with any default actor/narrator models not already listed.
func (c Config) AvailableModels() []ModelConfig {
	seen := make(map[string]struct{}, len(c.LLM.Models)+2)
	out := make([]ModelConfig, 0, len(c.LLM.Models)+2)

	for _, m := range c.LLM.Models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, ModelConfig{
			ID:    id,
			Think: strings.TrimSpace(m.Think),
			Tier:  strings.TrimSpace(m.Tier),
		})
	}

	for _, extra := range []string{c.Actor.Model, c.Narrator.Model} {
		id := strings.TrimSpace(extra)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, ModelConfig{ID: id})
	}

	return out
}
