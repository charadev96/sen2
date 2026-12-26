package save

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/registry"
	"github.com/charadev96/sen2/internal/state"
)

// Sides stores raw YAML mappings (including opponent "id") for both combatants.
type Sides struct {
	Player yaml.RawMessage `yaml:"player"`
	Foe    yaml.RawMessage `yaml:"foe"`
}

// Record is the on-disk YAML representation of a saved match.
type Record struct {
	Date    time.Time          `yaml:"date"`
	Seed    uint64             `yaml:"seed"`
	Initial Sides              `yaml:"initial"`
	Current *Sides             `yaml:"current,omitempty"`
	Turns   []combat.TurnDelta `yaml:"turns,omitempty"`
}

// Loaded binds a live combat.Match to its save file identity and initial state.
type Loaded struct {
	ID       string
	Date     time.Time
	PlayerID string
	FoeID    string
	Initial  Sides
	Match    *combat.Match
}

// Summary is a lightweight overview of a saved match for the match list screen.
type Summary struct {
	ID             string
	Date           time.Time
	PlayerID       string
	PlayerName     string
	PlayerPortrait string
	FoeID          string
	FoeName        string
	FoePortrait    string
	Turn           int
	Outcome        combat.Outcome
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

// List returns summaries for all valid saved matches, sorted newest first.
// Unreadable files or saves referencing unloaded opponents are skipped.
func (s *Store) List() ([]Summary, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("save list: %w", err)
	}

	var out []Summary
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
			continue
		}
		out = append(out, Summary{
			ID:             lm.ID,
			Date:           lm.Date,
			PlayerID:       lm.PlayerID,
			PlayerName:     lm.Match.Player.Name(),
			PlayerPortrait: lm.Match.Portrait(combat.SidePlayer),
			FoeID:          lm.FoeID,
			FoeName:        lm.Match.Foe.Name(),
			FoePortrait:    lm.Match.Portrait(combat.SideFoe),
			Turn:           lm.Match.Turn,
			Outcome:        lm.Match.Outcome,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Date.Equal(out[j].Date) {
			return out[i].ID > out[j].ID
		}
		return out[i].Date.After(out[j].Date)
	})
	return out, nil
}

// Create starts a new match between playerID and foeID and writes it to disk.
func (s *Store) Create(playerID, foeID string) (*Loaded, error) {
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

	lm := &Loaded{
		ID:       id,
		Date:     now,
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

	playerID, player, err := s.reg.Load(sides.Player)
	if err != nil {
		return nil, fmt.Errorf("load save %q player: %w", id, err)
	}
	foeID, foe, err := s.reg.Load(sides.Foe)
	if err != nil {
		return nil, fmt.Errorf("load save %q foe: %w", id, err)
	}

	m := combat.NewMatch(player, foe, rec.Seed)
	m.Turn = len(rec.Turns)
	m.History = rec.Turns

	return &Loaded{
		ID:       id,
		Date:     rec.Date,
		PlayerID: playerID,
		FoeID:    foeID,
		Initial:  rec.Initial,
		Match:    m,
	}, nil
}

// Save writes the current state and turn history of lm back to disk atomically.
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
		Date:    lm.Date,
		Seed:    lm.Match.Seed,
		Initial: lm.Initial,
		Current: &Sides{
			Player: yaml.RawMessage(pCur),
			Foe:    yaml.RawMessage(fCur),
		},
		Turns: lm.Match.History,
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
