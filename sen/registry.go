package sen

import (
	"fmt"
	"maps"
	"sync"
)

// Factory constructs a fresh default instance of an opponent.
type Factory func() Opponent

var (
	regMu     sync.RWMutex
	factories = make(map[string]Factory)
)

// Register registers an opponent constructor under id. Opponent packages
// typically call Register from an init() function so they can be linked as
// static plugins via blank imports.
func Register(id string, factory Factory) {
	if id == "" {
		panic("sen.Register: empty opponent id")
	}
	if factory == nil {
		panic(fmt.Sprintf("sen.Register %q: nil factory", id))
	}

	regMu.Lock()
	defer regMu.Unlock()

	if _, exists := factories[id]; exists {
		panic(fmt.Sprintf("sen.Register %q: duplicate opponent id", id))
	}
	factories[id] = factory
}

// Registered returns a snapshot of all statically registered opponent factories.
func Registered() map[string]Factory {
	regMu.RLock()
	defer regMu.RUnlock()
	return maps.Clone(factories)
}
