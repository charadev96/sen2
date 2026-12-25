package registry

import (
	"fmt"
	"sort"
	"sync"

	"github.com/charadev96/sen2/internal/state"
	"github.com/charadev96/sen2/sen"
)

// Factory constructs a fresh default instance of an opponent.
type Factory func() sen.Opponent

// Registry maps opponent IDs to constructors and supports loading serialized
// opponent state from YAML.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

// New returns an empty opponent registry.
func New() *Registry {
	return &Registry{
		factories: make(map[string]Factory),
	}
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
