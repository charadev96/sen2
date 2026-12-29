package registry

import (
	"fmt"
	"io/fs"
	"sort"
	"sync"

	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// Factory constructs a fresh default instance of an opponent.
type Factory = sen.Factory

// Info holds static preview metadata for a registered opponent.
type Info struct {
	ID           string
	Name         string
	PortraitPath string
}

// Registry maps opponent IDs to constructors and supports loading serialized
// opponent state from YAML.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
	assetFSs  map[string]fs.FS
}

// New returns an empty opponent registry.
func New() *Registry {
	return &Registry{
		factories: make(map[string]Factory),
		assetFSs:  make(map[string]fs.FS),
	}
}

// FromRegistered returns a Registry populated with every opponent registered
// via sen.Register (typically from blank-imported opponent packages).
func FromRegistered() *Registry {
	r := New()
	for id, f := range sen.Registered() {
		_ = r.Register(id, f)
	}
	return r
}

// Register binds id to factory.
func (r *Registry) Register(id string, factory Factory) error {
	if id == "" {
		return fmt.Errorf("registry register: empty id")
	}
	if factory == nil {
		return fmt.Errorf("registry register %q: nil factory", id)
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.factories[id]; exists {
		return fmt.Errorf("registry register %q: already registered", id)
	}
	r.factories[id] = factory
	return nil
}

// Has reports whether an opponent with id is registered.
func (r *Registry) Has(id string) bool {
	r.mu.RLock()
	_, ok := r.factories[id]
	r.mu.RUnlock()
	return ok
}

// Create instantiates a fresh opponent for id.
func (r *Registry) Create(id string) (sen.Opponent, error) {
	r.mu.RLock()
	factory, ok := r.factories[id]
	r.mu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("registry create: unknown opponent %q", id)
	}
	return factory(), nil
}

// AssetFS returns the embedded asset filesystem for opponent id, if it
// implements sen.Portrait.
func (r *Registry) AssetFS(id string) (fs.FS, bool) {
	r.mu.RLock()
	cached, ok := r.assetFSs[id]
	r.mu.RUnlock()
	if ok {
		return cached, cached != nil
	}

	opp, err := r.Create(id)
	if err != nil {
		return nil, false
	}

	var fsys fs.FS
	if p, ok := opp.(sen.Portrait); ok {
		fsys = p.AssetFS()
	}

	r.mu.Lock()
	r.assetFSs[id] = fsys
	r.mu.Unlock()

	return fsys, fsys != nil
}

// Load extracts the "id" field from raw YAML, constructs that opponent, and
// decodes the remaining fields into it.
func (r *Registry) Load(data []byte) (string, sen.Opponent, error) {
	id, err := state.ExtractID(data)
	if err != nil {
		return "", nil, fmt.Errorf("registry load: %w", err)
	}
	opp, err := r.LoadAs(id, data)
	if err != nil {
		return "", nil, err
	}
	return id, opp, nil
}

// LoadAs constructs opponent id and decodes raw YAML state into it.
func (r *Registry) LoadAs(id string, data []byte) (sen.Opponent, error) {
	opp, err := r.Create(id)
	if err != nil {
		return nil, err
	}
	if err := state.Decode(data, opp); err != nil {
		return nil, fmt.Errorf("registry load %q: %w", id, err)
	}
	return opp, nil
}

// IDs returns all registered opponent IDs in sorted order.
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	ids := make([]string, 0, len(r.factories))
	for id := range r.factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ListInfo returns display metadata for all registered opponents in sorted ID order.
func (r *Registry) ListInfo() []Info {
	ids := r.IDs()
	out := make([]Info, 0, len(ids))
	for _, id := range ids {
		opp, err := r.Create(id)
		if err != nil {
			continue
		}
		var portrait string
		if p, ok := opp.(sen.Portrait); ok {
			portrait = p.Portrait()
		}
		out = append(out, Info{
			ID:           id,
			Name:         opp.Name(),
			PortraitPath: portrait,
		})
	}
	return out
}
