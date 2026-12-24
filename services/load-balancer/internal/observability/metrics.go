package observability

import (
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/discovery"
)

type Metrics struct {
	requests         atomic.Uint64
	durationNanosecs atomic.Uint64
	inFlight         atomic.Int64
}

func NewMetrics() *Metrics {
	return &Metrics{}
}

type responseRecorder struct {
	http.ResponseWriter
	status int
}

func (r *responseRecorder) WriteHeader(status int) {
	if r.status != 0 {
		return
	}
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *responseRecorder) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(p)
}

func (r *responseRecorder) Flush() {
	if r.status == 0 {
		r.WriteHeader(http.StatusOK)
	}
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (r *responseRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// Middleware records aggregate metrics for requests passed through the proxy.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		m.inFlight.Add(1)

		recorder := &responseRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r)

		m.durationNanosecs.Add(uint64(time.Since(start).Nanoseconds()))
		m.requests.Add(1)
		m.inFlight.Add(-1)
	})
}

// Handler exposes Prometheus text-format metrics.
func (m *Metrics) Handler(pool *backend.Pool, manager *discovery.Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")

		healthyBackends := 0
		if pool != nil {
			healthyBackends = len(pool.Healthy())
		}

		discoveryFresh := 0
		if manager != nil && manager.IsFresh(time.Now()) {
			discoveryFresh = 1
		}

		_, _ = fmt.Fprintf(w, "# HELP tomato_lb_requests_total Total proxied HTTP requests.\n")
		_, _ = fmt.Fprintf(w, "# TYPE tomato_lb_requests_total counter\n")
		_, _ = fmt.Fprintf(w, "tomato_lb_requests_total %d\n", m.requests.Load())

		_, _ = fmt.Fprintf(w, "# HELP tomato_lb_request_duration_seconds_sum Total time spent handling proxied requests.\n")
		_, _ = fmt.Fprintf(w, "# TYPE tomato_lb_request_duration_seconds_sum counter\n")
		_, _ = fmt.Fprintf(w, "tomato_lb_request_duration_seconds_sum %f\n", float64(m.durationNanosecs.Load())/float64(time.Second))

		_, _ = fmt.Fprintf(w, "# HELP tomato_lb_in_flight_requests Current proxied requests being handled.\n")
		_, _ = fmt.Fprintf(w, "# TYPE tomato_lb_in_flight_requests gauge\n")
		_, _ = fmt.Fprintf(w, "tomato_lb_in_flight_requests %d\n", m.inFlight.Load())

		_, _ = fmt.Fprintf(w, "# HELP tomato_lb_healthy_backends Number of currently healthy backends.\n")
		_, _ = fmt.Fprintf(w, "# TYPE tomato_lb_healthy_backends gauge\n")
		_, _ = fmt.Fprintf(w, "tomato_lb_healthy_backends %d\n", healthyBackends)

		_, _ = fmt.Fprintf(w, "# HELP tomato_lb_discovery_fresh Whether the latest discovery state is fresh.\n")
		_, _ = fmt.Fprintf(w, "# TYPE tomato_lb_discovery_fresh gauge\n")
		_, _ = fmt.Fprintf(w, "tomato_lb_discovery_fresh %d\n", discoveryFresh)
	})
}
