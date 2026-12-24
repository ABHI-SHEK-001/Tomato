package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
)

func TestCheckerHealthTransitions(t *testing.T) {
	var status atomic.Int32
	status.Store(http.StatusServiceUnavailable)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health/ready" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer server.Close()

	b, err := backend.New(backend.BackendConfig{
		ID:     "gateway-1",
		URL:    server.URL,
		Weight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}

	pool := backend.NewPool()
	if err := pool.Add(b); err != nil {
		t.Fatal(err)
	}

	checker, err := NewChecker(pool, config.HealthConfig{
		Interval:           time.Second,
		Timeout:            time.Second,
		HealthyThreshold:   2,
		UnhealthyThreshold: 3,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	for i := 0; i < 2; i++ {
		if err := checker.CheckOnce(ctx); err == nil {
			t.Fatal("expected readiness failure")
		}
	}
	if b.Health() == backend.HealthUnhealthy {
		t.Fatal("backend marked unhealthy before threshold")
	}

	if err := checker.CheckOnce(ctx); err == nil {
		t.Fatal("expected readiness failure")
	}
	if b.Health() != backend.HealthUnhealthy {
		t.Fatal("backend should be unhealthy after failure threshold")
	}

	status.Store(http.StatusOK)

	for i := 0; i < 2; i++ {
		if err := checker.CheckOnce(ctx); err != nil {
			t.Fatalf("successful readiness probe returned error: %v", err)
		}
	}
	if b.Health() != backend.HealthHealthy {
		t.Fatal("backend should recover after success threshold")
	}
}

func TestCheckerRejectsInvalidConfiguration(t *testing.T) {
	pool := backend.NewPool()

	_, err := NewChecker(pool, config.HealthConfig{})
	if err == nil {
		t.Fatal("expected invalid configuration error")
	}

	_, err = NewChecker(nil, config.HealthConfig{
		Interval:           time.Second,
		Timeout:            time.Second,
		HealthyThreshold:   1,
		UnhealthyThreshold: 1,
	})
	if err == nil {
		t.Fatal("expected nil pool error")
	}
}

func TestCheckerCheckOnceWithEmptyPool(t *testing.T) {
	checker, err := NewChecker(backend.NewPool(), config.HealthConfig{
		Interval:           time.Second,
		Timeout:            time.Second,
		HealthyThreshold:   2,
		UnhealthyThreshold: 3,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := checker.CheckOnce(context.Background()); err != nil {
		t.Fatalf("empty pool should not fail: %v", err)
	}
}
