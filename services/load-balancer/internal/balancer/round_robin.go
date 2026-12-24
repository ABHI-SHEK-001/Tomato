package balancer

import (
	"errors"
	"sync/atomic"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

var ErrNoHealthyBackends = errors.New("no healthy backends available")

type RoundRobin struct {
	next atomic.Uint64
}

func NewRoundRobin() *RoundRobin {
	return &RoundRobin{}
}

func (r *RoundRobin) Select(backends []*backend.Backend) (*backend.Backend, error) {
	healthy := make([]*backend.Backend, 0, len(backends))
	for _, b := range backends {
		if b != nil && b.Health() == backend.HealthHealthy {
			healthy = append(healthy, b)
		}
	}

	if len(healthy) == 0 {
		return nil, ErrNoHealthyBackends
	}

	index := (r.next.Add(1) - 1) % uint64(len(healthy))
	return healthy[index], nil
}
