// Package health actively probes backend readiness endpoints.
package health

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
)

type Checker struct {
	pool               *backend.Pool
	client             *http.Client
	interval           time.Duration
	healthyThreshold   uint32
	unhealthyThreshold uint32
}

func NewChecker(pool *backend.Pool, cfg config.HealthConfig) (*Checker, error) {
	if pool == nil {
		return nil, errors.New("health checker: backend pool is nil")
	}
	if cfg.Interval <= 0 {
		return nil, errors.New("health checker: interval must be positive")
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("health checker: timeout must be positive")
	}
	if cfg.HealthyThreshold <= 0 || cfg.UnhealthyThreshold <= 0 {
		return nil, errors.New("health checker: thresholds must be positive")
	}

	return &Checker{
		pool: pool,
		client: &http.Client{
			Timeout: cfg.Timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		interval:           cfg.Interval,
		healthyThreshold:   uint32(cfg.HealthyThreshold),
		unhealthyThreshold: uint32(cfg.UnhealthyThreshold),
	}, nil
}

// CheckOnce probes every backend currently in the pool.
// Individual probe failures are returned together after all backends are checked.
func (c *Checker) CheckOnce(ctx context.Context) error {
	var failures []error

	for _, b := range c.pool.Snapshot() {
		if err := c.checkBackend(ctx, b); err != nil {
			failures = append(failures, err)
		}
	}

	return errors.Join(failures...)
}

func (c *Checker) checkBackend(ctx context.Context, b *backend.Backend) error {
	if b == nil {
		return errors.New("health checker: encountered nil backend")
	}

	target := b.URL()
	target.Path = strings.TrimRight(target.Path, "/") + "/health/ready"
	target.RawPath = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		b.RecordFailure()
		if b.ConsecutiveFailures() >= c.unhealthyThreshold {
			b.SetHealth(backend.HealthUnhealthy)
		}
		return fmt.Errorf("backend %s: create health request: %w", b.ID(), err)
	}

	resp, err := c.client.Do(req)
	if err != nil {
		b.RecordFailure()
		if b.ConsecutiveFailures() >= c.unhealthyThreshold {
			b.SetHealth(backend.HealthUnhealthy)
		}
		return fmt.Errorf("backend %s: health probe failed: %w", b.ID(), err)
	}
	resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		b.RecordFailure()
		if b.ConsecutiveFailures() >= c.unhealthyThreshold {
			b.SetHealth(backend.HealthUnhealthy)
		}
		return fmt.Errorf("backend %s: readiness endpoint returned HTTP %d", b.ID(), resp.StatusCode)
	}

	b.RecordSuccess()
	if b.ConsecutiveSuccesses() >= c.healthyThreshold {
		b.SetHealth(backend.HealthHealthy)
	}

	return nil
}

// Run performs an immediate health check and then checks at the configured interval.
// It exits when the supplied context is cancelled.
func (c *Checker) Run(ctx context.Context) error {
	if ctx == nil {
		return errors.New("health checker: context is nil")
	}

	ticker := time.NewTicker(c.interval)
	defer ticker.Stop()

	for {
		_ = c.CheckOnce(ctx)

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
