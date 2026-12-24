package discovery

import (
	"errors"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

func TestManagerApplySnapshot(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

	result := Result{
		Epoch:    "epoch-1",
		Revision: 10,
		Backends: []backend.BackendConfig{
			{ID: "gateway-1", URL: "http://127.0.0.1:8081", Weight: 1},
			{ID: "gateway-2", URL: "http://127.0.0.1:8082", Weight: 1},
		},
	}

	if err := manager.ApplyAt(result, now); err != nil {
		t.Fatal(err)
	}

	if pool.Len() != 2 {
		t.Fatalf("expected 2 backends, got %d", pool.Len())
	}

	state := manager.State()
	if state.Epoch != "epoch-1" || state.Revision != 10 || !state.Initialized {
		t.Fatalf("unexpected manager state: %+v", state)
	}

	if err := manager.RequireFresh(now.Add(10 * time.Second)); err != nil {
		t.Fatalf("expected fresh snapshot: %v", err)
	}
}

func TestManagerRejectsOlderRevisionWithoutChangingPool(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()

	if err := manager.ApplyAt(Result{
		Epoch:    "epoch-1",
		Revision: 10,
		Backends: []backend.BackendConfig{
			{ID: "gateway-1", URL: "http://127.0.0.1:8081", Weight: 1},
		},
	}, now); err != nil {
		t.Fatal(err)
	}

	err = manager.ApplyAt(Result{
		Epoch:    "epoch-1",
		Revision: 9,
		Backends: []backend.BackendConfig{
			{ID: "gateway-2", URL: "http://127.0.0.1:8082", Weight: 1},
		},
	}, now.Add(time.Second))

	if !errors.Is(err, ErrStaleRevision) {
		t.Fatalf("expected ErrStaleRevision, got %v", err)
	}

	if pool.Len() != 1 {
		t.Fatalf("pool changed after stale update: %d backends", pool.Len())
	}

	if _, ok := pool.Get("gateway-1"); !ok {
		t.Fatal("original backend was lost")
	}
}

func TestManagerDuplicateRevisionIsIdempotent(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()

	first := Result{
		Epoch:    "epoch-1",
		Revision: 5,
		Backends: []backend.BackendConfig{
			{ID: "gateway-1", URL: "http://127.0.0.1:8081", Weight: 1},
		},
	}

	if err := manager.ApplyAt(first, now); err != nil {
		t.Fatal(err)
	}

	duplicate := Result{
		Epoch:    "epoch-1",
		Revision: 5,
		Backends: []backend.BackendConfig{
			{ID: "gateway-2", URL: "http://127.0.0.1:8082", Weight: 1},
		},
	}

	if err := manager.ApplyAt(duplicate, now.Add(time.Second)); err != nil {
		t.Fatalf("duplicate revision should be idempotent: %v", err)
	}

	if _, ok := pool.Get("gateway-1"); !ok {
		t.Fatal("duplicate revision replaced the original pool")
	}
	if _, ok := pool.Get("gateway-2"); ok {
		t.Fatal("duplicate revision unexpectedly changed the pool")
	}

	if manager.State().LastSuccess != now {
		t.Fatal("duplicate revision incorrectly refreshed snapshot freshness")
	}
}

func TestManagerInvalidUpdatePreservesLastKnownGood(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()

	if err := manager.ApplyAt(Result{
		Epoch:    "epoch-1",
		Revision: 1,
		Backends: []backend.BackendConfig{
			{ID: "gateway-1", URL: "http://127.0.0.1:8081", Weight: 1},
		},
	}, now); err != nil {
		t.Fatal(err)
	}

	err = manager.ApplyAt(Result{
		Epoch:    "epoch-1",
		Revision: 2,
		Backends: []backend.BackendConfig{
			{ID: "gateway-2", URL: "invalid-url", Weight: 1},
		},
	}, now.Add(time.Second))

	if err == nil {
		t.Fatal("expected invalid backend error")
	}

	if pool.Len() != 1 {
		t.Fatalf("invalid update changed pool: got %d backends", pool.Len())
	}

	if manager.State().Revision != 1 {
		t.Fatal("invalid update changed accepted revision")
	}
}

func TestManagerAcceptsNewEpoch(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()

	if err := manager.ApplyAt(Result{
		Epoch:    "epoch-1",
		Revision: 100,
		Backends: []backend.BackendConfig{
			{ID: "gateway-1", URL: "http://127.0.0.1:8081", Weight: 1},
		},
	}, now); err != nil {
		t.Fatal(err)
	}

	if err := manager.ApplyAt(Result{
		Epoch:    "epoch-2",
		Revision: 1,
		Backends: []backend.BackendConfig{
			{ID: "gateway-2", URL: "http://127.0.0.1:8082", Weight: 1},
		},
	}, now.Add(time.Second)); err != nil {
		t.Fatalf("new epoch should be accepted: %v", err)
	}

	state := manager.State()
	if state.Epoch != "epoch-2" || state.Revision != 1 {
		t.Fatalf("unexpected state after epoch change: %+v", state)
	}

	if _, ok := pool.Get("gateway-2"); !ok {
		t.Fatal("new epoch snapshot was not applied")
	}
}

func TestManagerFreshness(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()

	if !errors.Is(manager.RequireFresh(now), ErrNoSnapshot) {
		t.Fatal("expected ErrNoSnapshot before initial update")
	}

	if err := manager.ApplyAt(Result{
		Epoch:    "epoch-1",
		Revision: 1,
		Backends: []backend.BackendConfig{},
	}, now); err != nil {
		t.Fatal(err)
	}

	if err := manager.RequireFresh(now.Add(30 * time.Second)); err != nil {
		t.Fatalf("snapshot should be fresh at exact max age: %v", err)
	}

	if !errors.Is(manager.RequireFresh(now.Add(31*time.Second)), ErrStaleSnapshot) {
		t.Fatal("expected ErrStaleSnapshot after max age")
	}

	if !errors.Is(manager.RequireFresh(now.Add(-time.Second)), ErrStaleSnapshot) {
		t.Fatal("expected future timestamp to be rejected")
	}
}

func TestManagerRejectsInvalidSnapshots(t *testing.T) {
	pool := backend.NewPool()
	manager, err := NewManager(pool, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		result Result
	}{
		{name: "empty epoch", result: Result{Revision: 1}},
		{name: "negative revision", result: Result{Epoch: "e", Revision: -1}},
		{
			name: "duplicate backend IDs",
			result: Result{
				Epoch:    "e",
				Revision: 1,
				Backends: []backend.BackendConfig{
					{ID: "gateway-1", URL: "http://127.0.0.1:8081", Weight: 1},
					{ID: "gateway-1", URL: "http://127.0.0.1:8082", Weight: 1},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := manager.ApplyAt(tt.result, time.Now()); err == nil {
				t.Fatal("expected invalid snapshot error")
			}
		})
	}

	if manager.State().Initialized {
		t.Fatal("invalid snapshot initialized manager")
	}
}
