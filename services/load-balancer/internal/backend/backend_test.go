package backend

import (
	"errors"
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
