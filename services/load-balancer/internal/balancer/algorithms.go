package balancer

import (
	"sync"
	"sync/atomic"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

func healthyBackends(backends []*backend.Backend) []*backend.Backend {
	result := make([]*backend.Backend, 0, len(backends))
	for _, b := range backends {
		if b != nil && b.Health() == backend.HealthHealthy {
			result = append(result, b)
		}
	}
	return result
}

// SmoothWeightedRoundRobin implements smooth weighted round-robin selection.
type SmoothWeightedRoundRobin struct {
	mu      sync.Mutex
	current map[string]int64
	weights map[string]int
}

func NewSmoothWeightedRoundRobin() *SmoothWeightedRoundRobin {
	return &SmoothWeightedRoundRobin{
		current: make(map[string]int64),
		weights: make(map[string]int),
	}
}

func (s *SmoothWeightedRoundRobin) Select(backends []*backend.Backend) (*backend.Backend, error) {
	healthy := healthyBackends(backends)
	if len(healthy) == 0 {
		return nil, ErrNoHealthyBackends
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	active := make(map[string]struct{}, len(healthy))
	var totalWeight int64

	for _, b := range healthy {
		id := b.ID()
		active[id] = struct{}{}

		weight := b.Weight()
		if previous, exists := s.weights[id]; !exists || previous != weight {
			s.current[id] = 0
			s.weights[id] = weight
		}

		totalWeight += int64(weight)
		s.current[id] += int64(weight)
	}

	for id := range s.current {
		if _, exists := active[id]; !exists {
			delete(s.current, id)
			delete(s.weights, id)
		}
	}

	var selected *backend.Backend
	var highest int64

	for _, b := range healthy {
		current := s.current[b.ID()]
		if selected == nil || current > highest {
			selected = b
			highest = current
		}
	}

	s.current[selected.ID()] -= totalWeight
	return selected, nil
}

// LeastConnections selects the healthy backend with the fewest
// in-flight HTTP requests. Ties are rotated to avoid fixed bias.
type LeastConnections struct {
	next atomic.Uint64
}

func NewLeastConnections() *LeastConnections {
	return &LeastConnections{}
}

func (l *LeastConnections) Select(backends []*backend.Backend) (*backend.Backend, error) {
	healthy := healthyBackends(backends)
	if len(healthy) == 0 {
		return nil, ErrNoHealthyBackends
	}

	start := int((l.next.Add(1) - 1) % uint64(len(healthy)))
	selected := healthy[start]
	minimum := selected.InFlight()

	for offset := 1; offset < len(healthy); offset++ {
		candidate := healthy[(start+offset)%len(healthy)]
		if candidate.InFlight() < minimum {
			selected = candidate
			minimum = candidate.InFlight()
		}
	}

	return selected, nil
}

// PowerOfTwoChoices compares two distinct healthy backends and selects
// the one with fewer in-flight requests.
type PowerOfTwoChoices struct {
	sequence atomic.Uint64
}

func NewPowerOfTwoChoices() *PowerOfTwoChoices {
	return &PowerOfTwoChoices{}
}

func (p *PowerOfTwoChoices) Select(backends []*backend.Backend) (*backend.Backend, error) {
	healthy := healthyBackends(backends)
	if len(healthy) == 0 {
		return nil, ErrNoHealthyBackends
	}

	if len(healthy) == 1 {
		return healthy[0], nil
	}

	value := mix64(p.sequence.Add(0x9e3779b97f4a7c15))

	first := int(value % uint64(len(healthy)))
	second := int((value >> 32) % uint64(len(healthy)-1))
	if second >= first {
		second++
	}

	a := healthy[first]
	b := healthy[second]

	if a.InFlight() < b.InFlight() {
		return a, nil
	}
	if b.InFlight() < a.InFlight() {
		return b, nil
	}

	if value&1 == 0 {
		return a, nil
	}
	return b, nil
}

func mix64(value uint64) uint64 {
	value = (value ^ (value >> 30)) * 0xbf58476d1ce4e5b9
	value = (value ^ (value >> 27)) * 0x94d049bb133111eb
	return value ^ (value >> 31)
}
