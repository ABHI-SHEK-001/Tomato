package balancer

import (
	"sync"
	"testing"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

func TestSmoothWeightedRoundRobinDistribution(t *testing.T) {
	a := makeTestBackend(t, "a", 5)
	b := makeTestBackend(t, "b", 1)

	selector := NewSmoothWeightedRoundRobin()
	backends := []*backend.Backend{a, b}

	counts := map[string]int{}
	for range 600 {
		selected, err := selector.Select(backends)
		if err != nil {
			t.Fatal(err)
		}
		counts[selected.ID()]++
	}

	if counts["a"] != 500 || counts["b"] != 100 {
		t.Fatalf("unexpected weighted distribution: %v", counts)
	}
}

func TestSmoothWeightedRoundRobinSkipsUnhealthy(t *testing.T) {
	a := makeTestBackend(t, "a", 5)
	b := makeTestBackend(t, "b", 1)
	_ = b.SetHealth(backend.HealthUnhealthy)

	selected, err := NewSmoothWeightedRoundRobin().Select([]*backend.Backend{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if selected.ID() != "a" {
		t.Fatalf("selected %q, want a", selected.ID())
	}
}

func TestLeastConnections(t *testing.T) {
	a := makeTestBackend(t, "a", 1)
	b := makeTestBackend(t, "b", 1)
	c := makeTestBackend(t, "c", 1)

	a.BeginRequest()
	a.BeginRequest()
	b.BeginRequest()

	selector := NewLeastConnections()
	selected, err := selector.Select([]*backend.Backend{a, b, c})
	if err != nil {
		t.Fatal(err)
	}
	if selected.ID() != "c" {
		t.Fatalf("selected %q, want c", selected.ID())
	}
}

func TestLeastConnectionsRotatesTies(t *testing.T) {
	a := makeTestBackend(t, "a", 1)
	b := makeTestBackend(t, "b", 1)
	c := makeTestBackend(t, "c", 1)

	selector := NewLeastConnections()
	counts := make(map[string]int)

	for range 300 {
		selected, err := selector.Select([]*backend.Backend{a, b, c})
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

func TestPowerOfTwoChoices(t *testing.T) {
	a := makeTestBackend(t, "a", 1)
	b := makeTestBackend(t, "b", 1)
	c := makeTestBackend(t, "c", 1)

	a.BeginRequest()
	a.BeginRequest()
	b.BeginRequest()

	selector := NewPowerOfTwoChoices()

	for range 100 {
		selected, err := selector.Select([]*backend.Backend{a, b, c})
		if err != nil {
			t.Fatal(err)
		}
		if selected.InFlight() > 1 {
			t.Fatalf("selected overloaded backend %q", selected.ID())
		}
	}
}

func TestPowerOfTwoChoicesSingleBackend(t *testing.T) {
	a := makeTestBackend(t, "a", 1)

	selected, err := NewPowerOfTwoChoices().Select([]*backend.Backend{a})
	if err != nil {
		t.Fatal(err)
	}
	if selected != a {
		t.Fatal("expected the only available backend")
	}
}

func TestAlgorithmsRejectEmptyPool(t *testing.T) {
	tests := []struct {
		name          string
		selectBackend func([]*backend.Backend) (*backend.Backend, error)
	}{
		{"smooth weighted", NewSmoothWeightedRoundRobin().Select},
		{"least connections", NewLeastConnections().Select},
		{"power of two choices", NewPowerOfTwoChoices().Select},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := tt.selectBackend(nil)
			if err != ErrNoHealthyBackends {
				t.Fatalf("error = %v, want ErrNoHealthyBackends", err)
			}
		})
	}
}

func TestAlgorithmsConcurrentSelection(t *testing.T) {
	backends := []*backend.Backend{
		makeTestBackend(t, "a", 5),
		makeTestBackend(t, "b", 3),
		makeTestBackend(t, "c", 1),
	}

	selectors := []struct {
		name          string
		selectBackend func([]*backend.Backend) (*backend.Backend, error)
	}{
		{"round robin", NewRoundRobin().Select},
		{"smooth weighted", NewSmoothWeightedRoundRobin().Select},
		{"least connections", NewLeastConnections().Select},
		{"power of two choices", NewPowerOfTwoChoices().Select},
	}

	for _, selector := range selectors {
		t.Run(selector.name, func(t *testing.T) {
			const workers = 50
			const iterations = 100

			var wg sync.WaitGroup
			wg.Add(workers)

			for range workers {
				go func() {
					defer wg.Done()
					for range iterations {
						selected, err := selector.selectBackend(backends)
						if err != nil {
							t.Errorf("Select() error = %v", err)
							return
						}
						if selected == nil {
							t.Error("Select() returned nil backend")
							return
						}
					}
				}()
			}

			wg.Wait()
		})
	}
}
