package proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
)

type fixedSelector struct {
	selected *backend.Backend
	err      error
}

func (f fixedSelector) Select(_ []*backend.Backend) (*backend.Backend, error) {
	return f.selected, f.err
}

func testProxyConfig() config.ProxyConfig {
	return config.Default().Proxy
}

func newHealthyBackend(t *testing.T, id, target string) *backend.Backend {
	t.Helper()

	b, err := backend.New(backend.BackendConfig{
		ID:     id,
		URL:    target,
		Weight: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.SetHealth(backend.HealthHealthy); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestProxyForwardsRequest(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method: %s", r.Method)
		}
		if r.URL.Path != "/orders/123" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.URL.Query().Get("source") != "mobile" {
			t.Errorf("query parameter was not forwarded")
		}
		if r.Header.Get("X-Test-Header") != "tomato" {
			t.Errorf("request header was not forwarded")
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if string(body) != "order-payload" {
			t.Errorf("unexpected body: %q", body)
		}

		w.Header().Set("X-Upstream", "gateway-1")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("created"))
	}))
	defer upstream.Close()

	pool := backend.NewPool()
	b := newHealthyBackend(t, "gateway-1", upstream.URL)
	if err := pool.Add(b); err != nil {
		t.Fatal(err)
	}

	handler, err := NewHandler(pool, fixedSelector{selected: b}, testProxyConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer handler.CloseIdleConnections()

	req := httptest.NewRequest(
		http.MethodPost,
		"http://load-balancer/orders/123?source=mobile",
		strings.NewReader("order-payload"),
	)
	req.Header.Set("X-Test-Header", "tomato")

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, req)

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Body.String() != "created" {
		t.Fatalf("unexpected response body: %q", recorder.Body.String())
	}
	if recorder.Header().Get("X-Upstream") != "gateway-1" {
		t.Fatal("upstream response header was not forwarded")
	}
	if b.InFlight() != 0 {
		t.Fatalf("in-flight count should return to zero, got %d", b.InFlight())
	}
}

func TestProxyReturns503WithoutHealthyBackend(t *testing.T) {
	pool := backend.NewPool()

	selector, err := NewSelector(config.AlgorithmRoundRobin)
	if err != nil {
		t.Fatal(err)
	}

	handler, err := NewHandler(pool, selector, testProxyConfig())
	if err != nil {
		t.Fatal(err)
	}

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", recorder.Code)
	}
}

func TestProxyReturns502WhenUpstreamUnavailable(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	target := upstream.URL
	upstream.Close()

	b := newHealthyBackend(t, "gateway-1", target)
	pool := backend.NewPool()
	if err := pool.Add(b); err != nil {
		t.Fatal(err)
	}

	handler, err := NewHandler(pool, fixedSelector{selected: b}, testProxyConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer handler.CloseIdleConnections()

	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", recorder.Code)
	}
	if b.InFlight() != 0 {
		t.Fatalf("in-flight count leaked: %d", b.InFlight())
	}
}

func TestProxySelectorFactory(t *testing.T) {
	algorithms := []string{
		config.AlgorithmRoundRobin,
		config.AlgorithmWeightedRoundRobin,
		config.AlgorithmLeastConnections,
		config.AlgorithmPowerOfTwoChoices,
	}

	for _, algorithm := range algorithms {
		if _, err := NewSelector(algorithm); err != nil {
			t.Errorf("algorithm %q: %v", algorithm, err)
		}
	}

	if _, err := NewSelector("invalid"); err == nil {
		t.Fatal("expected unsupported algorithm error")
	}
}

func TestNewHandlerRejectsInvalidArguments(t *testing.T) {
	selector := fixedSelector{}

	if _, err := NewHandler(nil, selector, testProxyConfig()); err == nil {
		t.Fatal("expected nil pool error")
	}

	if _, err := NewHandler(backend.NewPool(), nil, testProxyConfig()); err == nil {
		t.Fatal("expected nil selector error")
	}

	cfg := testProxyConfig()
	cfg.DialTimeout = 0
	if _, err := NewHandler(backend.NewPool(), selector, cfg); err == nil {
		t.Fatal("expected invalid transport configuration error")
	}
}

func TestProxyDoesNotLeakInflightOnClientCancellation(t *testing.T) {
	started := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer upstream.Close()

	b := newHealthyBackend(t, "gateway-1", upstream.URL)
	pool := backend.NewPool()
	if err := pool.Add(b); err != nil {
		t.Fatal(err)
	}

	handler, err := NewHandler(pool, fixedSelector{selected: b}, testProxyConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer handler.CloseIdleConnections()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	ctx, cancel := contextWithCancel(req)
	req = req.WithContext(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(httptest.NewRecorder(), req)
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("upstream did not receive request")
	}

	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("proxy did not finish after cancellation")
	}

	if b.InFlight() != 0 {
		t.Fatalf("in-flight count leaked after cancellation: %d", b.InFlight())
	}
}

func contextWithCancel(req *http.Request) (context.Context, context.CancelFunc) {
	return context.WithCancel(req.Context())
}
