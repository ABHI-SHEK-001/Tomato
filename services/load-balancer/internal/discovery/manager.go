package discovery

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

var (
	ErrStaleRevision  = errors.New("stale registry revision")
	ErrNoSnapshot     = errors.New("no registry snapshot available")
	ErrStaleSnapshot  = errors.New("registry snapshot is stale")
	ErrInvalidManager = errors.New("invalid discovery manager configuration")
)

type Manager struct {
	mu          sync.RWMutex
	pool        *backend.Pool
	maxStaleAge time.Duration
	epoch       string
	revision    int64
	lastSuccess time.Time
	initialized bool
}

type ManagerState struct {
	Epoch       string
	Revision    int64
	LastSuccess time.Time
	Initialized bool
}

func NewManager(pool *backend.Pool, maxStaleAge time.Duration) (*Manager, error) {
	if pool == nil {
		return nil, fmt.Errorf("%w: backend pool is required", ErrInvalidManager)
	}
	if maxStaleAge <= 0 {
		return nil, fmt.Errorf("%w: maximum stale age must be positive", ErrInvalidManager)
	}

	return &Manager{
		pool:        pool,
		maxStaleAge: maxStaleAge,
	}, nil
}

// Apply validates and atomically publishes a complete registry snapshot.
// A failed update never changes the existing backend pool or revision.
func (m *Manager) Apply(result Result) error {
	return m.ApplyAt(result, time.Now())
}

// ApplyAt is Apply with an explicit timestamp, useful for deterministic tests.
func (m *Manager) ApplyAt(result Result, now time.Time) error {
	if m == nil {
		return ErrInvalidManager
	}
	if result.Epoch == "" {
		return fmt.Errorf("%w: empty registry epoch", ErrInvalidSnapshot)
	}
	if result.Revision < 0 {
		return fmt.Errorf("%w: negative registry revision", ErrInvalidSnapshot)
	}
	if now.IsZero() {
		return fmt.Errorf("%w: zero update time", ErrInvalidSnapshot)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.initialized && result.Epoch == m.epoch {
		switch {
		case result.Revision < m.revision:
			return fmt.Errorf("%w: received %d, current %d",
				ErrStaleRevision, result.Revision, m.revision)
		case result.Revision == m.revision:
			// Duplicate delivery is idempotent. Do not refresh lastSuccess:
			// receiving an old duplicate is not proof of a fresh snapshot.
			return nil
		}
	}

	replacement := make([]*backend.Backend, 0, len(result.Backends))
	seen := make(map[string]struct{}, len(result.Backends))

	for i, cfg := range result.Backends {
		if _, exists := seen[cfg.ID]; exists {
			return fmt.Errorf("%w: duplicate backend ID %q",
				ErrInvalidSnapshot, cfg.ID)
		}
		seen[cfg.ID] = struct{}{}

		b, err := backend.New(cfg)
		if err != nil {
			return fmt.Errorf("%w: backend at index %d: %v",
				ErrInvalidSnapshot, i, err)
		}
		replacement = append(replacement, b)
	}

	// ReplaceAll validates the replacement and publishes it under the pool lock.
	if err := m.pool.ReplaceAll(replacement); err != nil {
		return fmt.Errorf("replace backend pool: %w", err)
	}

	m.epoch = result.Epoch
	m.revision = result.Revision
	m.lastSuccess = now
	m.initialized = true

	return nil
}

// MarkHeartbeatAt refreshes stream freshness without changing snapshot revision.
// Heartbeats received before the initial snapshot do not establish readiness.
func (m *Manager) MarkHeartbeatAt(now time.Time) error {
	if m == nil {
		return ErrInvalidManager
	}
	if now.IsZero() {
		return fmt.Errorf("%w: zero heartbeat time", ErrInvalidSnapshot)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.initialized && now.After(m.lastSuccess) {
		m.lastSuccess = now
	}
	return nil
}

// RequireFresh returns an error until a snapshot has been applied and while
// the last accepted snapshot is older than maxStaleAge.
func (m *Manager) RequireFresh(now time.Time) error {
	if m == nil {
		return ErrInvalidManager
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.initialized {
		return ErrNoSnapshot
	}
	if now.Before(m.lastSuccess) || now.Sub(m.lastSuccess) > m.maxStaleAge {
		return ErrStaleSnapshot
	}
	return nil
}

func (m *Manager) IsFresh(now time.Time) bool {
	return m.RequireFresh(now) == nil
}

func (m *Manager) State() ManagerState {
	if m == nil {
		return ManagerState{}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	return ManagerState{
		Epoch:       m.epoch,
		Revision:    m.revision,
		LastSuccess: m.lastSuccess,
		Initialized: m.initialized,
	}
}

func (m *Manager) Pool() *backend.Pool {
	if m == nil {
		return nil
	}
	return m.pool
}
