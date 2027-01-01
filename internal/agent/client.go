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

// Override holds optional save-local overrides for an agent's enabled state
// and model ID. Nil Enabled or empty Model falls back to global config.
type Override struct {
	Enabled *bool
	Model   string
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

// Config returns a snapshot of the active global configuration.
func (c *Client) Config() config.Config {
	if c == nil {
		return config.Config{}
	}
	cfg, _ := c.snapshot()
	return cfg
}

func (c *Client) snapshot() (config.Config, string) {
	c.mu.RLock()
	cfg, key := c.cfg, c.apiKey
	c.mu.RUnlock()
	return cfg, key
}

func resolveEnabled(base bool, ov *bool) bool {
	if ov != nil {
		return *ov
	}
	return base
}

func resolveModelID(base, ov string) string {
	if m := strings.TrimSpace(ov); m != "" {
		return m
	}
	return strings.TrimSpace(base)
}

// ActorEnabled reports whether the LLM actor agent is enabled after applying ov.
func (c *Client) ActorEnabled(ov Override) bool {
	if c == nil {
		return false
	}
	cfg, _ := c.snapshot()
	return resolveEnabled(cfg.Actor.Enabled, ov.Enabled)
}

// NarratorEnabled reports whether turn narration is enabled after applying ov.
func (c *Client) NarratorEnabled(ov Override) bool {
	if c == nil {
		return false
	}
	cfg, _ := c.snapshot()
	return resolveEnabled(cfg.Narrator.Enabled, ov.Enabled)
}

// OpeningEnabled reports whether Turn 0 opening narration is enabled after applying ov.
func (c *Client) OpeningEnabled(ov Override) bool {
	if c == nil {
		return false
	}
	cfg, _ := c.snapshot()
	return resolveEnabled(cfg.Narrator.Enabled, ov.Enabled) && cfg.Narrator.Opening
}

// ChooseAction asks the actor model to select a legal combat.Choice for side.
// If the model returns an illegal move, it retries once with the validation error.
func (c *Client) ChooseAction(ctx context.Context, m *combat.Match, side combat.Side, ov Override) (combat.Choice, error) {
	if c == nil {
		return combat.Choice{}, errors.New("actor agent not configured")
	}
	cfg, apiKey := c.snapshot()
	if !resolveEnabled(cfg.Actor.Enabled, ov.Enabled) {
		return combat.Choice{}, errors.New("actor agent is disabled")
	}

	if choice, ok := forcedChoice(m, side); ok {
		log.Infof("agent: actor %s skipped, chose %s", side, formatChoice(choice))
		return choice, nil
	}

	modelCfg := cfg.ResolveModel(resolveModelID(cfg.Actor.Model, ov.Model))
	model, opts, err := modelAndOptions(apiKey, modelCfg)
	if err != nil {
		return combat.Choice{}, fmt.Errorf("actor config: %w", err)
	}

	sys := buildActorSystem(cfg.Actor.Context.System)
	userPrompt := buildActorUserPrompt(m, side, cfg.Actor.Context.Deltas)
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
	valErr := m.ValidateChoice(side, choice)
	if valErr == nil {
		log.Infof("agent: actor %s (%s) chose %s in %s", side, modelCfg.ID, formatChoice(choice), formatDuration(time.Since(start)))
		return choice, nil
	}

	log.Warnf("agent: actor %s (%s) invalid choice %s (%v), retrying", side, modelCfg.ID, formatChoice(choice), valErr)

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
	if err := m.ValidateChoice(side, choice); err != nil {
		return combat.Choice{}, fmt.Errorf("actor invalid choice: %w", err)
	}
	log.Infof("agent: actor %s (%s) retry chose %s in %s", side, modelCfg.ID, formatChoice(choice), formatDuration(time.Since(start)))
	return choice, nil
}

// NarrateOpening generates an optional Turn 0 opening scene for a new match.
// userPrompt is an optional user-supplied scene outline, included only if non-empty.
func (c *Client) NarrateOpening(ctx context.Context, m *combat.Match, playerID, foeID, userPrompt string, ov Override) (string, error) {
	if c == nil {
		return "", nil
	}
	cfg, apiKey := c.snapshot()
	if !resolveEnabled(cfg.Narrator.Enabled, ov.Enabled) {
		return "", nil
	}
	modelCfg := cfg.ResolveModel(resolveModelID(cfg.Narrator.Model, ov.Model))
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
	ov Override,
) (string, error) {
	if c == nil {
		return "", nil
	}
	cfg, apiKey := c.snapshot()
	if !resolveEnabled(cfg.Narrator.Enabled, ov.Enabled) {
		return "", nil
	}
	if turnNum < 1 || turnNum > len(m.History) {
		return "", fmt.Errorf("invalid turn %d for narration", turnNum)
	}

	modelCfg := cfg.ResolveModel(resolveModelID(cfg.Narrator.Model, ov.Model))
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

func forcedChoice(m *combat.Match, side combat.Side) (combat.Choice, bool) {
	if m == nil || m.Outcome != combat.OutcomeOngoing {
		return combat.Choice{}, false
	}
	usable := m.UsableActions(side)
	if len(usable) != 1 {
		return combat.Choice{}, false
	}

	action := usable[0]
	mode := action.Target
	var choice combat.Choice

	if !mode.NeedsChoice() {
		choice = combat.Choice{Action: action.ID}
	} else {
		if mode.Min <= 0 || mode.Max < mode.Min {
			return combat.Choice{}, false
		}
		var usableIDs []string
		for _, t := range m.ActionTargets(side, action) {
			if !t.Disabled {
				usableIDs = append(usableIDs, t.ID)
			}
		}

		minWant, maxWant := mode.Min, mode.Max
		if len(usableIDs) == 0 {
			minWant, maxWant = 0, 0
		} else if !mode.Duplicates {
			minWant = min(minWant, len(usableIDs))
			maxWant = min(maxWant, len(usableIDs))
		}

		switch {
		case len(usableIDs) == 0:
			choice = combat.Choice{Action: action.ID}
		case len(usableIDs) == 1 && minWant == maxWant:
			targets := make([]string, minWant)
			for i := range minWant {
				targets[i] = usableIDs[0]
			}
			choice = combat.Choice{Action: action.ID, Targets: targets}
		default:
			return combat.Choice{}, false
		}
	}

	if m.ValidateChoice(side, choice) != nil {
		return combat.Choice{}, false
	}
	return choice, true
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
