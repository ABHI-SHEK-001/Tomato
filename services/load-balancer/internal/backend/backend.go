package backend

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

var (
	ErrInvalidID     = errors.New("backend ID must not be empty")
	ErrInvalidURL    = errors.New("backend URL must be a valid HTTP or HTTPS URL")
	ErrInvalidWeight = errors.New("backend weight must be greater than zero")
)

type HealthState uint32

const (
	HealthUnknown HealthState = iota
	HealthHealthy
	HealthUnhealthy
)

type BackendConfig struct {
	ID     string
	URL    string
	Weight int
}

type Backend struct {
	id     string
	url    *url.URL
	weight int

	health atomic.Uint32

	inFlight atomic.Int64

	consecutiveFailures  atomic.Uint32
	consecutiveSuccesses atomic.Uint32

	lastHealthCheckUnixNano atomic.Int64
}

func New(cfg BackendConfig) (*Backend, error) {
	id := strings.TrimSpace(cfg.ID)
	if id == "" {
		return nil, ErrInvalidID
	}

	if cfg.Weight < 1 {
		return nil, ErrInvalidWeight
	}

	rawURL := strings.TrimSpace(cfg.URL)
	parsedURL, err := url.ParseRequestURI(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}

	if (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") ||
		parsedURL.Hostname() == "" ||
		parsedURL.User != nil ||
		parsedURL.RawQuery != "" ||
		parsedURL.Fragment != "" {
		return nil, ErrInvalidURL
	}

	return &Backend{
		id:     id,
		url:    parsedURL,
		weight: cfg.Weight,
	}, nil
}

func (b *Backend) ID() string {
	return b.id
}

func (b *Backend) URL() *url.URL {
	if b == nil || b.url == nil {
		return nil
	}

	cloned := *b.url
	return &cloned
}

func (b *Backend) Weight() int {
	return b.weight
}

func (b *Backend) Health() HealthState {
	return HealthState(b.health.Load())
}

func (b *Backend) SetHealth(state HealthState) error {
	if state > HealthUnhealthy {
		return fmt.Errorf("invalid backend health state: %d", state)
	}

	b.health.Store(uint32(state))
	return nil
}

func (b *Backend) InFlight() int64 {
	return b.inFlight.Load()
}

func (b *Backend) BeginRequest() {
	b.inFlight.Add(1)
}

func (b *Backend) EndRequest() {
	for {
		current := b.inFlight.Load()
		if current <= 0 {
			return
		}
		if b.inFlight.CompareAndSwap(current, current-1) {
			return
		}
	}
}

func (b *Backend) ConsecutiveFailures() uint32 {
	return b.consecutiveFailures.Load()
}

func (b *Backend) ConsecutiveSuccesses() uint32 {
	return b.consecutiveSuccesses.Load()
}

func (b *Backend) RecordFailure() {
	b.consecutiveFailures.Add(1)
	b.consecutiveSuccesses.Store(0)
}

func (b *Backend) RecordSuccess() {
	b.consecutiveSuccesses.Add(1)
	b.consecutiveFailures.Store(0)
}

func (b *Backend) RecordHealthCheck(at time.Time) {
	b.lastHealthCheckUnixNano.Store(at.UnixNano())
}

func (b *Backend) LastHealthCheck() (time.Time, bool) {
	value := b.lastHealthCheckUnixNano.Load()
	if value == 0 {
		return time.Time{}, false
	}

	return time.Unix(0, value), true
}
