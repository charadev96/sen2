package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/zendev-sh/goai"
	"github.com/zendev-sh/goai/provider"
	"github.com/zendev-sh/goai/provider/openrouter"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/config"
	"github.com/charadev96/sen2/internal/log"
	"github.com/charadev96/sen2/sen"
)

const defaultTimeout = 90 * time.Second

type actorDecision struct {
	Action  string   `json:"action" jsonschema:"description=The ID of the chosen usable action"`
	Targets []string `json:"targets,omitempty" jsonschema:"description=Chosen target IDs when target.kind is choose; empty otherwise"`
}

// Client manages the OpenRouter-backed actor and narrator agents via goai.
type Client struct {
	mu     sync.RWMutex
	cfg    config.Config
	apiKey string
}

// New constructs an agent Client from cfg.
func New(cfg config.Config) *Client {
	return &Client{
		cfg:    cfg,
		apiKey: cfg.ResolveAPIKey(),
	}
}

// UpdateConfig replaces the active LLM, actor, and narrator settings.
func (c *Client) UpdateConfig(cfg config.Config) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.cfg = cfg
	c.apiKey = cfg.ResolveAPIKey()
	c.mu.Unlock()
}

func (c *Client) snapshot() (config.Config, string) {
	c.mu.RLock()
	cfg, key := c.cfg, c.apiKey
	c.mu.RUnlock()
	return cfg, key
}

// NarratorEnabled reports whether turn narration is enabled in config.
func (c *Client) NarratorEnabled() bool {
	if c == nil {
		return false
	}
	cfg, _ := c.snapshot()
	return cfg.Narrator.Enabled
}

// OpeningEnabled reports whether Turn 0 opening narration is enabled in config.
func (c *Client) OpeningEnabled() bool {
	if c == nil {
		return false
	}
	cfg, _ := c.snapshot()
	return cfg.Narrator.Enabled && cfg.Narrator.Opening
}

// ChooseAction asks the actor model to select a legal combat.Choice for the foe.
// If the model returns an illegal move, it retries once with the validation error.
func (c *Client) ChooseAction(ctx context.Context, m *combat.Match) (combat.Choice, error) {
	if c == nil {
		return combat.Choice{}, errors.New("actor agent not configured")
	}
	cfg, apiKey := c.snapshot()
	modelCfg := cfg.ResolveModel(cfg.Actor.Model)
	model, opts, err := modelAndOptions(apiKey, modelCfg)
	if err != nil {
		return combat.Choice{}, fmt.Errorf("actor config: %w", err)
	}

	sys := buildActorSystem(cfg.Actor.Context.System)
	userPrompt := buildActorUserPrompt(m, cfg.Actor.Context.Deltas)
	msgs := appendPostMessages([]provider.Message{goai.UserMessage(userPrompt)}, cfg.Actor.Context.Post)

	callOpts := append([]goai.Option{
		goai.WithSystem(sys),
		goai.WithMessages(msgs...),
		goai.WithSchemaName("actor_choice"),
	}, opts...)

	start := time.Now()
	res, err := goai.GenerateObject[actorDecision](ctx, model, callOpts...)
	if err != nil {
		return combat.Choice{}, fmt.Errorf("actor request: %w", err)
	}

	choice := combat.Choice{
		Action:  strings.TrimSpace(res.Object.Action),
		Targets: cleanTargets(res.Object.Targets),
	}
	valErr := m.ValidateChoice(combat.SideFoe, choice)
	if valErr == nil {
		log.Infof("agent: actor (%s) chose %s in %s", modelCfg.ID, formatChoice(choice), formatDuration(time.Since(start)))
		return choice, nil
	}

	log.Warnf("agent: actor (%s) invalid choice %s (%v), retrying", modelCfg.ID, formatChoice(choice), valErr)

	// Single correction retry with exact validation error.
	retryMsgs := appendPostMessages([]provider.Message{
		goai.UserMessage(userPrompt),
		goai.AssistantMessage(mustJSON(choice)),
		goai.UserMessage(fmt.Sprintf("Invalid choice (%v). Return a valid choice from the listed actions and targets.", valErr)),
	}, cfg.Actor.Context.Post)
	retryOpts := append([]goai.Option{
		goai.WithSystem(sys),
		goai.WithMessages(retryMsgs...),
		goai.WithSchemaName("actor_choice"),
	}, opts...)

	retryRes, err := goai.GenerateObject[actorDecision](ctx, model, retryOpts...)
	if err != nil {
		return combat.Choice{}, fmt.Errorf("actor retry request: %w", err)
	}

	choice = combat.Choice{
		Action:  strings.TrimSpace(retryRes.Object.Action),
		Targets: cleanTargets(retryRes.Object.Targets),
	}
	if err := m.ValidateChoice(combat.SideFoe, choice); err != nil {
		return combat.Choice{}, fmt.Errorf("actor invalid choice: %w", err)
	}
	log.Infof("agent: actor (%s) retry chose %s in %s", modelCfg.ID, formatChoice(choice), formatDuration(time.Since(start)))
	return choice, nil
}

// NarrateOpening generates an optional Turn 0 opening scene for a new match.
// userPrompt is an optional user-supplied scene outline, included only if non-empty.
func (c *Client) NarrateOpening(ctx context.Context, m *combat.Match, playerID, foeID, userPrompt string) (string, error) {
	if c == nil {
		return "", nil
	}
	cfg, apiKey := c.snapshot()
	if !cfg.Narrator.Enabled {
		return "", nil
	}
	modelCfg := cfg.ResolveModel(cfg.Narrator.Model)
	model, opts, err := modelAndOptions(apiKey, modelCfg)
	if err != nil {
		return "", fmt.Errorf("narrator config: %w", err)
	}

	sys := buildOpeningSystem(cfg.Narrator.Context.System, cfg.Narrator.Context.Opening)
	msgs := appendPostMessages(buildOpeningMessages(m, playerID, foeID, userPrompt), cfg.Narrator.Context.Post)

	callOpts := append([]goai.Option{
		goai.WithSystem(sys),
		goai.WithMessages(msgs...),
	}, opts...)

	start := time.Now()
	res, err := goai.GenerateText(ctx, model, callOpts...)
	if err != nil {
		return "", fmt.Errorf("narrator opening request: %w", err)
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		return "", errors.New("narrator returned empty opening")
	}
	log.Infof("agent: narrator (%s) opening in %s", modelCfg.ID, formatDuration(time.Since(start)))
	return text, nil
}

// NarrateTurn generates narration prose for 1-indexed turnNum using multi-turn
// history up to turnNum-1. postPlayer and postFoe may be provided when rewriting
// an older turn so the narrator sees the exact post-turn meters for that turn.
func (c *Client) NarrateTurn(
	ctx context.Context,
	m *combat.Match,
	playerID, foeID string,
	opening, openingPrompt string,
	turnNum int,
	postPlayer, postFoe sen.Opponent,
) (string, error) {
	if c == nil {
		return "", nil
	}
	cfg, apiKey := c.snapshot()
	if !cfg.Narrator.Enabled {
		return "", nil
	}
	if turnNum < 1 || turnNum > len(m.History) {
		return "", fmt.Errorf("invalid turn %d for narration", turnNum)
	}

	modelCfg := cfg.ResolveModel(cfg.Narrator.Model)
	model, opts, err := modelAndOptions(apiKey, modelCfg)
	if err != nil {
		return "", fmt.Errorf("narrator config: %w", err)
	}

	sys := buildNarratorSystem(cfg.Narrator.Context.System)
	msgs := appendPostMessages(buildNarratorMessages(
		m,
		playerID,
		foeID,
		opening,
		openingPrompt,
		turnNum,
		cfg.Narrator.Context.Messages,
		cfg.Narrator.Context.Deltas,
		postPlayer,
		postFoe,
	), cfg.Narrator.Context.Post)

	callOpts := append([]goai.Option{
		goai.WithSystem(sys),
		goai.WithMessages(msgs...),
	}, opts...)

	start := time.Now()
	res, err := goai.GenerateText(ctx, model, callOpts...)
	if err != nil {
		return "", fmt.Errorf("narrator turn %d request: %w", turnNum, err)
	}
	text := strings.TrimSpace(res.Text)
	if text == "" {
		return "", fmt.Errorf("narrator returned empty text for turn %d", turnNum)
	}
	log.Infof("agent: narrator (%s) turn %d in %s", modelCfg.ID, turnNum, formatDuration(time.Since(start)))
	return text, nil
}

func modelAndOptions(apiKey string, m config.ModelConfig) (provider.LanguageModel, []goai.Option, error) {
	if apiKey == "" {
		return nil, nil, errors.New("missing OpenRouter API key (set llm.api_key or OPENROUTER_API_KEY)")
	}
	if m.ID == "" {
		return nil, nil, errors.New("missing model id")
	}

	lm := openrouter.Chat(
		m.ID,
		openrouter.WithAPIKey(apiKey),
		openrouter.WithHeaders(map[string]string{
			"X-Title": "sen2",
		}),
	)

	opts := []goai.Option{
		goai.WithTimeout(defaultTimeout),
		goai.WithMaxRetries(1),
	}

	provOpts := make(map[string]any)
	if m.Think != "" {
		provOpts["reasoning"] = map[string]any{
			"effort": m.Think,
		}
	}
	if m.Tier != "" {
		provOpts["serviceTier"] = m.Tier
	}
	if len(provOpts) > 0 {
		opts = append(opts, goai.WithProviderOptions(provOpts))
	}

	return lm, opts, nil
}

func cleanTargets(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func formatChoice(c combat.Choice) string {
	if len(c.Targets) == 0 {
		return c.Action
	}
	return fmt.Sprintf("%s -> %v", c.Action, c.Targets)
}

func formatDuration(d time.Duration) string {
	switch {
	case d >= time.Second:
		return d.Round(10 * time.Millisecond).String()
	case d >= time.Millisecond:
		return d.Round(time.Millisecond).String()
	default:
		return d.Round(time.Microsecond).String()
	}
}
