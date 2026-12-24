package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/registry"
)

const (
	testInstance = "3f2b8c1a-9d4e-4f6a-8b2c-1a2b3c4d5e6f"
	testLease    = "0123456789abcdef0123456789abcdef"
)

func unitConfig() Config {
	return Config{
		Address:     "127.0.0.1:1", // nothing listens here
		Namespace:   "unit",
		LeaseTTL:    30 * time.Second,
		MaxGap:      10 * time.Second,
		OpTimeout:   500 * time.Millisecond,
		MaxPerOwner: 5,
	}
}

func TestConfigValidation(t *testing.T) {
	tests := map[string]func(*Config){
		"address":   func(c *Config) { c.Address = "" },
		"namespace": func(c *Config) { c.Namespace = "a{b}" },
		"ttl":       func(c *Config) { c.LeaseTTL = time.Millisecond },
		"gap":       func(c *Config) { c.MaxGap = c.LeaseTTL },
		"timeout":   func(c *Config) { c.OpTimeout = 0 },
		"limit":     func(c *Config) { c.MaxPerOwner = 0 },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			cfg := unitConfig()
			mutate(&cfg)
			if _, err := New(cfg); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestInputIsRejectedAndOutagesReported(t *testing.T) {
	s, err := New(unitConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()

	_, err = s.Heartbeat(ctx, "p", testInstance, "short", registry.StatusReady)
	if !errors.Is(err, registry.ErrInvalid) {
		t.Errorf("bad lease: %v", err)
	}
	_, err = s.Heartbeat(ctx, "p", testInstance, testLease, "sleeping")
	if !errors.Is(err, registry.ErrInvalid) {
		t.Errorf("bad status: %v", err)
	}
	if err = s.Deregister(ctx, "", testInstance, testLease); !errors.Is(err, registry.ErrForbidden) {
		t.Errorf("no principal: %v", err)
	}
	if _, err = s.List(ctx, "Bad Name"); !errors.Is(err, registry.ErrInvalid) {
		t.Errorf("bad service: %v", err)
	}
	if _, err = s.List(ctx, "order-service"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("outage: %v", err)
	}
	s.Close()
	if err = s.Check(ctx); !errors.Is(err, ErrUnavailable) {
		t.Errorf("closed: %v", err)
	}
}

func TestRunRejectsSlowSweeper(t *testing.T) {
	s, err := New(unitConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Run(context.Background(), time.Minute, nil); err == nil {
		t.Fatal("expected an error")
	}
}
