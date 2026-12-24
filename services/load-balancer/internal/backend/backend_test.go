package backend

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func validBackendConfig() BackendConfig {
	return BackendConfig{
		ID:     "gateway-1",
		URL:    "http://127.0.0.1:8081",
		Weight: 1,
	}
}

func TestNewBackend(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	if b.ID() != "gateway-1" {
		t.Errorf("ID() = %q, want gateway-1", b.ID())
	}
	if b.Weight() != 1 {
		t.Errorf("Weight() = %d, want 1", b.Weight())
	}
	if b.Health() != HealthUnknown {
		t.Errorf("Health() = %v, want HealthUnknown", b.Health())
	}
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
	tests := []struct {
		name string
		edit func(*BackendConfig)
		want error
	}{
		{"empty ID", func(c *BackendConfig) { c.ID = "" }, ErrInvalidID},
		{"zero weight", func(c *BackendConfig) { c.Weight = 0 }, ErrInvalidWeight},
		{"negative weight", func(c *BackendConfig) { c.Weight = -1 }, ErrInvalidWeight},
		{"invalid URL", func(c *BackendConfig) { c.URL = "://bad" }, ErrInvalidURL},
		{"unsupported scheme", func(c *BackendConfig) { c.URL = "ftp://example.com" }, ErrInvalidURL},
		{"missing host", func(c *BackendConfig) { c.URL = "http:///path" }, ErrInvalidURL},
		{"URL credentials", func(c *BackendConfig) { c.URL = "http://user:pass@example.com" }, ErrInvalidURL},
		{"URL query", func(c *BackendConfig) { c.URL = "http://example.com?token=secret" }, ErrInvalidURL},
		{"URL fragment", func(c *BackendConfig) { c.URL = "http://example.com#fragment" }, ErrInvalidURL},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validBackendConfig()
			tt.edit(&cfg)

			_, err := New(cfg)
			if !errors.Is(err, tt.want) {
				t.Fatalf("New() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestURLReturnsIndependentCopy(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	first := b.URL()
	first.Host = "attacker.example"

	if got := b.URL().Host; got != "127.0.0.1:8081" {
		t.Fatalf("internal URL host changed unexpectedly: %q", got)
	}
}

func TestHealthState(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	if err := b.SetHealth(HealthHealthy); err != nil {
		t.Fatal(err)
	}
	if b.Health() != HealthHealthy {
		t.Fatal("expected healthy state")
	}

	if err := b.SetHealth(HealthUnhealthy); err != nil {
		t.Fatal(err)
	}
	if b.Health() != HealthUnhealthy {
		t.Fatal("expected unhealthy state")
	}

	if err := b.SetHealth(HealthState(99)); err == nil {
		t.Fatal("expected invalid health state error")
	}
}

func TestRequestTracking(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	b.BeginRequest()
	b.BeginRequest()

	if got := b.InFlight(); got != 2 {
		t.Fatalf("InFlight() = %d, want 2", got)
	}

	b.EndRequest()
	b.EndRequest()
	b.EndRequest()

	if got := b.InFlight(); got != 0 {
		t.Fatalf("InFlight() = %d, want 0", got)
	}
}

func TestConcurrentRequestTracking(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	const workers = 100
	const requestsPerWorker = 100

	var wg sync.WaitGroup
	wg.Add(workers)

	for range workers {
		go func() {
			defer wg.Done()

			for range requestsPerWorker {
				b.BeginRequest()
				b.EndRequest()
			}
		}()
	}

	wg.Wait()

	if got := b.InFlight(); got != 0 {
		t.Fatalf("InFlight() = %d, want 0", got)
	}
}

func TestFailureAndSuccessCounters(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	b.RecordFailure()
	b.RecordFailure()

	if got := b.ConsecutiveFailures(); got != 2 {
		t.Fatalf("ConsecutiveFailures() = %d, want 2", got)
	}
	if got := b.ConsecutiveSuccesses(); got != 0 {
		t.Fatalf("ConsecutiveSuccesses() = %d, want 0", got)
	}

	b.RecordSuccess()

	if got := b.ConsecutiveFailures(); got != 0 {
		t.Fatalf("ConsecutiveFailures() = %d, want 0", got)
	}
	if got := b.ConsecutiveSuccesses(); got != 1 {
		t.Fatalf("ConsecutiveSuccesses() = %d, want 1", got)
	}
}

func TestHealthCheckTimestamp(t *testing.T) {
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	if _, ok := b.LastHealthCheck(); ok {
		t.Fatal("expected no health-check timestamp initially")
	}

	now := time.Now()
	b.RecordHealthCheck(now)

	got, ok := b.LastHealthCheck()
	if !ok {
		t.Fatal("expected health-check timestamp")
	}
	if !got.Equal(now) {
		t.Fatalf("LastHealthCheck() = %v, want %v", got, now)
	}
}

func TestPoolAddGetRemove(t *testing.T) {
	pool := NewPool()
	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	if err := pool.Add(b); err != nil {
		t.Fatalf("Add() error = %v", err)
	}

	if pool.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", pool.Len())
	}

	got, ok := pool.Get("gateway-1")
	if !ok || got != b {
		t.Fatal("Get() did not return the expected backend")
	}

	if err := pool.Remove("gateway-1"); err != nil {
		t.Fatalf("Remove() error = %v", err)
	}

	if pool.Len() != 0 {
		t.Fatalf("Len() = %d, want 0", pool.Len())
	}

	if _, ok := pool.Get("gateway-1"); ok {
		t.Fatal("backend should no longer exist")
	}
}

func TestPoolRejectsDuplicateAndNil(t *testing.T) {
	pool := NewPool()

	b, err := New(validBackendConfig())
	if err != nil {
		t.Fatal(err)
	}

	if err := pool.Add(b); err != nil {
		t.Fatal(err)
	}

	if err := pool.Add(b); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("Add() error = %v, want ErrDuplicateID", err)
	}

	if err := pool.Add(nil); err == nil {
		t.Fatal("expected nil backend error")
	}

	if err := pool.Remove("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove() error = %v, want ErrNotFound", err)
	}
}

func TestPoolHealthy(t *testing.T) {
	pool := NewPool()

	healthy, _ := New(validBackendConfig())
	unhealthy, _ := New(BackendConfig{
		ID: "gateway-2", URL: "http://127.0.0.1:8082", Weight: 1,
	})

	if err := healthy.SetHealth(HealthHealthy); err != nil {
		t.Fatal(err)
	}
	if err := unhealthy.SetHealth(HealthUnhealthy); err != nil {
		t.Fatal(err)
	}

	if err := pool.Add(healthy); err != nil {
		t.Fatal(err)
	}
	if err := pool.Add(unhealthy); err != nil {
		t.Fatal(err)
	}

	got := pool.Healthy()
	if len(got) != 1 || got[0].ID() != "gateway-1" {
		t.Fatalf("Healthy() = %v, want only gateway-1", got)
	}
}

func TestPoolReplaceAll(t *testing.T) {
	pool := NewPool()

	oldBackend, _ := New(validBackendConfig())
	if err := pool.Add(oldBackend); err != nil {
		t.Fatal(err)
	}

	newBackend, _ := New(BackendConfig{
		ID: "gateway-2", URL: "http://127.0.0.1:8082", Weight: 2,
	})

	if err := pool.ReplaceAll([]*Backend{newBackend}); err != nil {
		t.Fatalf("ReplaceAll() error = %v", err)
	}

	if pool.Len() != 1 {
		t.Fatalf("Len() = %d, want 1", pool.Len())
	}
	if _, ok := pool.Get("gateway-1"); ok {
		t.Fatal("old backend should have been replaced")
	}
	if got, ok := pool.Get("gateway-2"); !ok || got != newBackend {
		t.Fatal("new backend missing after replacement")
	}
}

func TestPoolReplaceAllPreservesStateOnInvalidInput(t *testing.T) {
	pool := NewPool()

	original, _ := New(validBackendConfig())
	if err := pool.Add(original); err != nil {
		t.Fatal(err)
	}

	duplicateA, _ := New(BackendConfig{
		ID: "duplicate", URL: "http://127.0.0.1:8082", Weight: 1,
	})
	duplicateB, _ := New(BackendConfig{
		ID: "duplicate", URL: "http://127.0.0.1:8083", Weight: 1,
	})

	if err := pool.ReplaceAll([]*Backend{duplicateA, duplicateB}); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("ReplaceAll() error = %v, want ErrDuplicateID", err)
	}

	if got, ok := pool.Get("gateway-1"); !ok || got != original {
		t.Fatal("original pool contents changed after failed replacement")
	}
}

func TestPoolSnapshotIsIndependent(t *testing.T) {
	pool := NewPool()

	b, _ := New(validBackendConfig())
	if err := pool.Add(b); err != nil {
		t.Fatal(err)
	}

	snapshot := pool.Snapshot()
	snapshot[0] = nil

	got, ok := pool.Get("gateway-1")
	if !ok || got != b {
		t.Fatal("modifying snapshot changed pool contents")
	}
}

func TestPoolConcurrentAccess(t *testing.T) {
	pool := NewPool()

	const workers = 50
	var wg sync.WaitGroup
	wg.Add(workers)

	for i := range workers {
		go func(i int) {
			defer wg.Done()

			id := fmt.Sprintf("gateway-%d", i)
			b, err := New(BackendConfig{
				ID: id, URL: "http://127.0.0.1:8081", Weight: 1,
			})
			if err != nil {
				t.Errorf("New() error = %v", err)
				return
			}

			if err := pool.Add(b); err != nil {
				t.Errorf("Add() error = %v", err)
				return
			}

			pool.Get(id)
			pool.Snapshot()
			pool.Healthy()
		}(i)
	}

	wg.Wait()

	if pool.Len() != workers {
		t.Fatalf("Len() = %d, want %d", pool.Len(), workers)
	}
}
