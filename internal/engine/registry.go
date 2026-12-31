package engine

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// Registry holds the engines the application can open, by name. main
// registers them at startup; profiles name the engine they use.
type Registry struct {
	mu sync.RWMutex
	m  map[string]Engine
}

// NewRegistry returns a registry with the given engines.
func NewRegistry(engines ...Engine) *Registry {
	r := &Registry{m: map[string]Engine{}}
	for _, e := range engines {
		r.Register(e)
	}
	return r
}

// Register adds an engine. A second engine with the same name is a
// programming error.
func (r *Registry) Register(e Engine) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.m[e.Name()]; dup {
		panic("engine: " + e.Name() + " registered twice")
	}
	r.m[e.Name()] = e
}

// Get returns the engine with the given name.
func (r *Registry) Get(name string) (Engine, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if e, ok := r.m[name]; ok {
		return e, nil
	}
	return nil, fmt.Errorf("unsupported engine %q", name)
}

// Names lists the registered engines, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for n := range r.m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Open opens p with the engine p.Engine names.
func (r *Registry) Open(ctx context.Context, p Profile) (Server, error) {
	e, err := r.Get(p.Engine)
	if err != nil {
		return nil, err
	}
	return e.Open(ctx, p)
}
