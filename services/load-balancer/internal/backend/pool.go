package backend

import (
	"errors"
	"fmt"
	"sort"
	"sync"
)

var (
	ErrDuplicateID = errors.New("backend ID already exists")
	ErrNotFound    = errors.New("backend not found")
)

type Pool struct {
	mu       sync.RWMutex
	backends map[string]*Backend
}

func NewPool() *Pool {
	return &Pool{
		backends: make(map[string]*Backend),
	}
}

func (p *Pool) Add(b *Backend) error {
	if b == nil {
		return errors.New("backend must not be nil")
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.backends[b.ID()]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateID, b.ID())
	}

	p.backends[b.ID()] = b
	return nil
}

func (p *Pool) Remove(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.backends[id]; !exists {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}

	delete(p.backends, id)
	return nil
}

func (p *Pool) Get(id string) (*Backend, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()

	b, exists := p.backends[id]
	return b, exists
}

func (p *Pool) Snapshot() []*Backend {
	p.mu.RLock()
	defer p.mu.RUnlock()

	result := make([]*Backend, 0, len(p.backends))
	for _, b := range p.backends {
		result = append(result, b)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].ID() < result[j].ID()
	})

	return result
}

func (p *Pool) Healthy() []*Backend {
	snapshot := p.Snapshot()

	result := make([]*Backend, 0, len(snapshot))
	for _, b := range snapshot {
		if b.Health() == HealthHealthy {
			result = append(result, b)
		}
	}

	return result
}

func (p *Pool) Len() int {
	p.mu.RLock()
	defer p.mu.RUnlock()

	return len(p.backends)
}

// ReplaceAll validates the complete replacement before publishing it.
// Existing pool contents remain unchanged if validation fails.
func (p *Pool) ReplaceAll(backends []*Backend) error {
	replacement := make(map[string]*Backend, len(backends))

	for i, b := range backends {
		if b == nil {
			return fmt.Errorf("replacement backend at index %d must not be nil", i)
		}

		id := b.ID()
		if _, exists := replacement[id]; exists {
			return fmt.Errorf("%w: %s", ErrDuplicateID, id)
		}

		replacement[id] = b
	}

	p.mu.Lock()
	p.backends = replacement
	p.mu.Unlock()

	return nil
}
