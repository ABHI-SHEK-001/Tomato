package balancer

import (
	"errors"
	"sync"
	"testing"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

func makeTestBackend(t *testing.T, id string, weight int) *backend.Backend {
	t.Helper()

	b, err := backend.New(backend.BackendConfig{
		ID:     id,
		URL:    "http://127.0.0.1:8080",
		Weight: weight,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := b.SetHealth(backend.HealthHealthy); err != nil {
		t.Fatal(err)
	}

	return b
}

func TestRoundRobinDistribution(t *testing.T) {
	a := makeTestBackend(t, "a", 1)
	b := makeTestBackend(t, "b", 1)
	c := makeTestBackend(t, "c", 1)

	rr := NewRoundRobin()
	backends := []*backend.Backend{a, b, c}

	counts := map[string]int{}

	for range 300 {
		selected, err := rr.Select(backends)
		if err != nil {
			t.Fatal(err)
		}
		counts[selected.ID()]++
	}

	for _, id := range []string{"a", "b", "c"} {
		if counts[id] != 100 {
			t.Errorf("backend %s selected %d times, want 100", id, counts[id])
		}
	}
}

func TestRoundRobinSkipsUnhealthyBackends(t *testing.T) {
	healthy := makeTestBackend(t, "healthy", 1)
	unhealthy := makeTestBackend(t, "unhealthy", 1)

	if err := unhealthy.SetHealth(backend.HealthUnhealthy); err != nil {
		t.Fatal(err)
	}

	rr := NewRoundRobin()

	for range 20 {
		selected, err := rr.Select([]*backend.Backend{healthy, unhealthy})
		if err != nil {
			t.Fatal(err)
		}
		if selected.ID() != "healthy" {
			t.Fatalf("selected unhealthy backend %q", selected.ID())
		}
	}
}

func TestRoundRobinRejectsEmptyOrUnhealthyPool(t *testing.T) {
	rr := NewRoundRobin()

	if _, err := rr.Select(nil); !errors.Is(err, ErrNoHealthyBackends) {
		t.Fatalf("empty pool error = %v, want ErrNoHealthyBackends", err)
	}

	unhealthy := makeTestBackend(t, "unhealthy", 1)
	_ = unhealthy.SetHealth(backend.HealthUnhealthy)

	if _, err := rr.Select([]*backend.Backend{unhealthy}); !errors.Is(err, ErrNoHealthyBackends) {
		t.Fatalf("unhealthy pool error = %v, want ErrNoHealthyBackends", err)
	}
}

func TestRoundRobinConcurrentSelection(t *testing.T) {
	backends := []*backend.Backend{
		makeTestBackend(t, "a", 1),
		makeTestBackend(t, "b", 1),
		makeTestBackend(t, "c", 1),
	}

	rr := NewRoundRobin()

	const workers = 100
	const selectionsPerWorker = 100

	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := make(map[string]int)

	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()

			for range selectionsPerWorker {
				selected, err := rr.Select(backends)
				if err != nil {
					t.Errorf("Select() error = %v", err)
					return
				}

				mu.Lock()
				counts[selected.ID()]++
				mu.Unlock()
			}
		}()
	}

	wg.Wait()

	for _, id := range []string{"a", "b", "c"} {
		if counts[id] == 0 {
			t.Errorf("backend %s was never selected", id)
		}
	}

	total := 0
	for _, count := range counts {
		total += count
	}
	if total != workers*selectionsPerWorker {
		t.Fatalf("total selections = %d, want %d", total, workers*selectionsPerWorker)
	}
}
