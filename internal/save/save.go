package save

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/log"
	"github.com/charadev96/sen2/internal/registry"
	"github.com/charadev96/sen2/internal/state"
)

// ControllerMode determines how Player and Foe actions are selected.
type ControllerMode string

const (
	ControllerHumanVsAgent ControllerMode = "human_vs_agent"
	ControllerHumanVsHuman ControllerMode = "human_vs_human"
	ControllerAgentVsAgent ControllerMode = "agent_vs_agent"
)

// ParseController normalizes a raw controller string, defaulting to Human vs Agent.
func ParseController(raw string) ControllerMode {
	switch ControllerMode(strings.TrimSpace(raw)) {
	case ControllerHumanVsHuman:
		return ControllerHumanVsHuman
	case ControllerAgentVsAgent:
		return ControllerAgentVsAgent
	default:
		return ControllerHumanVsAgent
	}
}

// AgentOptions holds save-local overrides for an LLM agent (actor or narrator).
// A nil Enabled pointer or empty Model inherits the global config setting.
type AgentOptions struct {
	Enabled *bool  `yaml:"enabled,omitempty"`
	Model   string `yaml:"model,omitempty"`
}

// Options holds save-local match settings that override global defaults.
type Options struct {
	Controller ControllerMode `yaml:"controller,omitempty"`
	Actor      *AgentOptions  `yaml:"actor,omitempty"`
	Narrator   *AgentOptions  `yaml:"narrator,omitempty"`
}

// EffectiveController returns the match controller mode, defaulting to Human vs Agent.
func (o Options) EffectiveController() ControllerMode {
	return ParseController(string(o.Controller))
}

// Normalize returns a trimmed copy of o suitable for YAML persistence, or nil
// when all fields match defaults.
func (o Options) Normalize() *Options {
	var actor *AgentOptions
	if o.Actor != nil {
		m := strings.TrimSpace(o.Actor.Model)
		if o.Actor.Enabled != nil || m != "" {
			var en *bool
			if o.Actor.Enabled != nil {
				v := *o.Actor.Enabled
				en = &v
			}
			actor = &AgentOptions{
				Enabled: en,
				Model:   m,
			}
		}
	}
	var narrator *AgentOptions
	if o.Narrator != nil {
		m := strings.TrimSpace(o.Narrator.Model)
		if o.Narrator.Enabled != nil || m != "" {
			var en *bool
			if o.Narrator.Enabled != nil {
				v := *o.Narrator.Enabled
				en = &v
			}
			narrator = &AgentOptions{
				Enabled: en,
				Model:   m,
			}
		}
	}
	ctrl := o.EffectiveController()
	if ctrl == ControllerHumanVsAgent && actor == nil && narrator == nil {
		return nil
	}
	return &Options{
		Controller: ctrl,
		Actor:      actor,
		Narrator:   narrator,
	}
}

// FailureKind classifies a persisted agent failure awaiting user recovery.
type FailureKind string

const (
	FailureActor    FailureKind = "actor"
	FailureNarrator FailureKind = "narrator"
	FailureOpening  FailureKind = "opening"
	FailureRewrite  FailureKind = "rewrite"
)

// PendingFailure records an unresolved agent failure so the match stays in a
// recoverable state across refreshes or restarts until the user chooses an action.
type PendingFailure struct {
	Kind             FailureKind    `yaml:"kind"`
	Side             combat.Side    `yaml:"side,omitempty"`
	Error            string         `yaml:"error"`
	PlayerChoice     *combat.Choice `yaml:"player_choice,omitempty"`
	Turn             int            `yaml:"turn,omitempty"`
	RewriteFrom      int            `yaml:"rewrite_from,omitempty"`
	BackupOpening    string         `yaml:"backup_opening,omitempty"`
	BackupNarrations []string       `yaml:"backup_narrations,omitempty"`
}

// Sides stores raw YAML mappings (including opponent "id") for both combatants.
type Sides struct {
	Player yaml.RawMessage `yaml:"player"`
	Foe    yaml.RawMessage `yaml:"foe"`
}

// Record is the on-disk YAML representation of a saved match.
type Record struct {
	Date          time.Time          `yaml:"date"`
	Seed          uint64             `yaml:"seed"`
	Options       *Options           `yaml:"options,omitempty"`
	Opening       string             `yaml:"opening,omitempty"`
	OpeningPrompt string             `yaml:"opening_prompt,omitempty"`
	Initial       Sides              `yaml:"initial"`
	Current       *Sides             `yaml:"current,omitempty"`
	States        []Sides            `yaml:"states,omitempty"`
	Turns         []combat.TurnDelta `yaml:"turns,omitempty"`
	StagedChoice  *combat.Choice     `yaml:"staged_choice,omitempty"`
	Pending       *PendingFailure    `yaml:"pending,omitempty"`
}

// Loaded binds a live combat.Match to its save file identity, snapshots, and
// any persisted failure state.
type Loaded struct {
	ID            string
	Date          time.Time
	Options       Options
	Opening       string
	OpeningPrompt string
	PlayerID      string
	FoeID         string
	Initial       Sides
	States        []Sides
	StagedChoice  *combat.Choice
	Pending       *PendingFailure
	Match         *combat.Match
}

// Summary is a lightweight overview of a saved match for the match list screen.
type Summary struct {
	ID             string
	Date           time.Time
	Options        Options
	PlayerID       string
	PlayerName     string
	PlayerPortrait string
	FoeID          string
	FoeName        string
	FoePortrait    string
	Turn           int
	Outcome        combat.Outcome
	HasPending     bool
}

// MissingOpponentsError reports that a save references one or more opponent IDs
// that are not registered in the current server build.
type MissingOpponentsError struct {
	SaveID    string
	Opponents []string
}

func (e *MissingOpponentsError) Error() string {
	return fmt.Sprintf("save %q: missing opponent plugins %v", e.SaveID, e.Opponents)
}

// ListResult holds loaded match summaries along with details about saves
// ignored because required opponent plugins are not loaded.
type ListResult struct {
	Matches        []Summary
	SkippedSaves   int
	MissingPlugins []string
}

// Store persists and loads match saves in a local directory.
type Store struct {
	dir string
	reg *registry.Registry
}

// NewStore creates a Store rooted at dir.
func NewStore(dir string, reg *registry.Registry) *Store {
	return &Store{
		dir: dir,
		reg: reg,
	}
}

// List returns summaries for all valid saved matches, sorted newest first,
// along with counts and plugin IDs for saves skipped due to missing opponents.
// Unreadable files are logged and skipped.
func (s *Store) List() (ListResult, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return ListResult{}, nil
		}
		return ListResult{}, fmt.Errorf("save list: %w", err)
	}

	var (
		res         ListResult
		missingSeen = make(map[string]struct{})
	)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimSuffix(name, ".yaml"), ".yml")
		lm, err := s.Load(id)
		if err != nil {
			var missingErr *MissingOpponentsError
			if errors.As(err, &missingErr) {
				res.SkippedSaves++
				for _, oppID := range missingErr.Opponents {
					missingSeen[oppID] = struct{}{}
				}
			} else {
				log.Warnf("save: skipped %s: %v", id, err)
			}
			continue
		}
		res.Matches = append(res.Matches, Summary{
			ID:             lm.ID,
			Date:           lm.Date,
			Options:        lm.Options,
			PlayerID:       lm.PlayerID,
			PlayerName:     lm.Match.Player.Name(),
			PlayerPortrait: lm.Match.Portrait(combat.SidePlayer),
			FoeID:          lm.FoeID,
			FoeName:        lm.Match.Foe.Name(),
			FoePortrait:    lm.Match.Portrait(combat.SideFoe),
			Turn:           lm.Match.Turn,
			Outcome:        lm.Match.Outcome,
			HasPending:     lm.Pending != nil,
		})
	}

	sort.Slice(res.Matches, func(i, j int) bool {
		if res.Matches[i].Date.Equal(res.Matches[j].Date) {
			return res.Matches[i].ID > res.Matches[j].ID
		}
		return res.Matches[i].Date.After(res.Matches[j].Date)
	})

	if len(missingSeen) > 0 {
		res.MissingPlugins = make([]string, 0, len(missingSeen))
		for id := range missingSeen {
			res.MissingPlugins = append(res.MissingPlugins, id)
		}
		sort.Strings(res.MissingPlugins)
		log.Warnf("save: ignored %d save(s), missing plugins %v", res.SkippedSaves, res.MissingPlugins)
	}
	return res, nil
}

// Create starts a new match between playerID and foeID with the given save-local
// options and writes it to disk.
func (s *Store) Create(playerID, foeID string, opts Options) (*Loaded, error) {
	player, err := s.reg.Create(playerID)
	if err != nil {
		return nil, fmt.Errorf("create match player: %w", err)
	}
	foe, err := s.reg.Create(foeID)
	if err != nil {
		return nil, fmt.Errorf("create match foe: %w", err)
	}

	pRaw, err := state.EncodeWithID(playerID, player)
	if err != nil {
		return nil, fmt.Errorf("encode initial player: %w", err)
	}
	fRaw, err := state.EncodeWithID(foeID, foe)
	if err != nil {
		return nil, fmt.Errorf("encode initial foe: %w", err)
	}

	now := time.Now().UTC()
	id := newMatchID(now)
	seed := randomSeed()

	opts.Controller = opts.EffectiveController()
	lm := &Loaded{
		ID:       id,
		Date:     now,
		Options:  opts,
		PlayerID: playerID,
		FoeID:    foeID,
		Initial: Sides{
			Player: yaml.RawMessage(pRaw),
			Foe:    yaml.RawMessage(fRaw),
		},
		Match: combat.NewMatch(player, foe, seed),
	}

	if err := s.Save(lm); err != nil {
		return nil, err
	}
	return lm, nil
}

// Load reads save id from disk and reconstructs the live combat.Match.
func (s *Store) Load(id string) (*Loaded, error) {
	path, err := s.resolvePath(id)
	if err != nil {
		return nil, err
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read save %q: %w", id, err)
	}

	var rec Record
	if err := yaml.Unmarshal(raw, &rec); err != nil {
		return nil, fmt.Errorf("parse save %q: %w", id, err)
	}

	sides := rec.Initial
	if rec.Current != nil && len(rec.Current.Player) > 0 && len(rec.Current.Foe) > 0 {
		sides = *rec.Current
	}

	var missing []string
	if pid, err := state.ExtractID(sides.Player); err == nil && !s.reg.Has(pid) {
		missing = append(missing, pid)
	}
	if fid, err := state.ExtractID(sides.Foe); err == nil && !s.reg.Has(fid) {
		if !slices.Contains(missing, fid) {
			missing = append(missing, fid)
		}
	}
	if len(missing) > 0 {
		return nil, &MissingOpponentsError{SaveID: id, Opponents: missing}
	}

	playerID, player, err := s.reg.Load(sides.Player)
	if err != nil {
		return nil, fmt.Errorf("load save %q player: %w", id, err)
	}
	foeID, foe, err := s.reg.Load(sides.Foe)
	if err != nil {
		return nil, fmt.Errorf("load save %q foe: %w", id, err)
	}

	m := combat.NewMatch(player, foe, rec.Seed)
	m.Restore(player, foe, len(rec.Turns), rec.Turns)

	var opts Options
	if rec.Options != nil {
		opts = *rec.Options
	}
	opts.Controller = opts.EffectiveController()

	return &Loaded{
		ID:            id,
		Date:          rec.Date,
		Options:       opts,
		Opening:       rec.Opening,
		OpeningPrompt: rec.OpeningPrompt,
		PlayerID:      playerID,
		FoeID:         foeID,
		Initial:       rec.Initial,
		States:        rec.States,
		StagedChoice:  rec.StagedChoice,
		Pending:       rec.Pending,
		Match:         m,
	}, nil
}

// RecordTurnState captures the current player/foe state as the snapshot for the
// most recently stepped turn.
func (s *Store) RecordTurnState(lm *Loaded) error {
	pCur, err := state.EncodeWithID(lm.PlayerID, lm.Match.Player)
	if err != nil {
		return fmt.Errorf("encode player snapshot: %w", err)
	}
	fCur, err := state.EncodeWithID(lm.FoeID, lm.Match.Foe)
	if err != nil {
		return fmt.Errorf("encode foe snapshot: %w", err)
	}
	lm.States = append(lm.States, Sides{
		Player: yaml.RawMessage(pCur),
		Foe:    yaml.RawMessage(fCur),
	})
	return nil
}

// RevertToTurn restores lm to the exact state at the end of turn (0 = initial
// match state), truncating subsequent turns and clearing any pending failure.
func (s *Store) RevertToTurn(lm *Loaded, turn int) error {
	if turn < 0 || turn > len(lm.Match.History) {
		return fmt.Errorf("invalid revert turn %d (have %d)", turn, len(lm.Match.History))
	}

	var target Sides
	if turn == 0 {
		target = lm.Initial
	} else {
		if turn > len(lm.States) {
			return fmt.Errorf("save %q has no snapshot for turn %d", lm.ID, turn)
		}
		target = lm.States[turn-1]
	}

	playerID, player, err := s.reg.Load(target.Player)
	if err != nil {
		return fmt.Errorf("revert turn %d player: %w", turn, err)
	}
	foeID, foe, err := s.reg.Load(target.Foe)
	if err != nil {
		return fmt.Errorf("revert turn %d foe: %w", turn, err)
	}

	history := make([]combat.TurnDelta, turn)
	copy(history, lm.Match.History[:turn])

	if turn < len(lm.States) {
		states := make([]Sides, turn)
		copy(states, lm.States[:turn])
		lm.States = states
	} else if turn == 0 {
		lm.States = nil
	}

	lm.PlayerID = playerID
	lm.FoeID = foeID
	lm.StagedChoice = nil
	lm.Pending = nil
	lm.Match.Restore(player, foe, turn, history)

	return s.Save(lm)
}

// Save writes the current state, snapshots, turn history, and pending failure
// of lm back to disk atomically.
func (s *Store) Save(lm *Loaded) error {
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("mkdir saves %q: %w", s.dir, err)
	}

	path, err := s.pathForWrite(lm.ID)
	if err != nil {
		return err
	}

	pCur, err := state.EncodeWithID(lm.PlayerID, lm.Match.Player)
	if err != nil {
		return fmt.Errorf("encode player: %w", err)
	}
	fCur, err := state.EncodeWithID(lm.FoeID, lm.Match.Foe)
	if err != nil {
		return fmt.Errorf("encode foe: %w", err)
	}

	rec := Record{
		Date:          lm.Date,
		Seed:          lm.Match.Seed,
		Options:       lm.Options.Normalize(),
		Opening:       lm.Opening,
		OpeningPrompt: lm.OpeningPrompt,
		Initial:       lm.Initial,
		Current: &Sides{
			Player: yaml.RawMessage(pCur),
			Foe:    yaml.RawMessage(fCur),
		},
		States:       lm.States,
		Turns:        lm.Match.History,
		StagedChoice: lm.StagedChoice,
		Pending:      lm.Pending,
	}

	out, err := yaml.Marshal(rec)
	if err != nil {
		return fmt.Errorf("marshal save %q: %w", lm.ID, err)
	}

	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, out, 0o644); err != nil {
		return fmt.Errorf("write save %q: %w", lm.ID, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("commit save %q: %w", lm.ID, err)
	}
	return nil
}

// Delete removes save id from disk.
func (s *Store) Delete(id string) error {
	path, err := s.resolvePath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("delete save %q: %w", id, err)
	}
	return nil
}

func (s *Store) resolvePath(id string) (string, error) {
	if err := validateID(id); err != nil {
		return "", err
	}
	for _, ext := range []string{".yaml", ".yml"} {
		p := filepath.Join(s.dir, id+ext)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("save %q: %w", id, os.ErrNotExist)
}

func (s *Store) pathForWrite(id string) (string, error) {
	if err := validateID(id); err != nil {
		return "", err
	}
	return filepath.Join(s.dir, id+".yaml"), nil
}

func validateID(id string) error {
	if id == "" || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) || id == "." || id == ".." {
		return fmt.Errorf("invalid save id %q", id)
	}
	return nil
}

func newMatchID(now time.Time) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s", now.Format("20060102-150405"), hex.EncodeToString(b[:]))
}

func randomSeed() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return binary.LittleEndian.Uint64(b[:])
}
