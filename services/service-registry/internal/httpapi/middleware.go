package httpapi

import (
	"context"
	"crypto/rand"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/tlsauth"
	"github.com/go-chi/chi/v5"
)

var traceIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

type contextKey int

const metaKey contextKey = 0

type requestMeta struct {
	requestID, correlationID, principal string
}

func meta(ctx context.Context) *requestMeta {
	if m, ok := ctx.Value(metaKey).(*requestMeta); ok {
		return m
	}
	return &requestMeta{}
}

type statusRecorder struct {
	http.ResponseWriter
	status    int
	committed bool
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.committed {
		return
	}
	r.status = status
	r.committed = true
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	if !r.committed {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func (r *statusRecorder) Flush() {
	if !r.committed {
		r.WriteHeader(http.StatusOK)
	}
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (a *api) observe(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		httpActive.Inc()
		defer httpActive.Dec()
		m := &requestMeta{
			requestID:     r.Header.Get("X-Request-ID"),
			correlationID: r.Header.Get("X-Correlation-ID"),
		}
		if !traceIDPattern.MatchString(m.requestID) {
			m.requestID = rand.Text()
		}
		if !traceIDPattern.MatchString(m.correlationID) {
			m.correlationID = m.requestID
		}

		w.Header().Set("X-Request-ID", m.requestID)
		w.Header().Set("X-Correlation-ID", m.correlationID)
		w.Header().Set("Cache-Control", "no-store")

		baseCtx := context.WithValue(r.Context(), metaKey, m)
		var ctx context.Context
		var cancel context.CancelFunc

		if strings.HasSuffix(r.URL.Path, "/watch") {
			ctx, cancel = context.WithCancel(baseCtx)
		} else {
			ctx, cancel = context.WithTimeout(baseCtx, a.timeout)
		}
		defer cancel()
		r = r.WithContext(ctx)

		rec := &statusRecorder{
			ResponseWriter: w,
			status:         http.StatusOK,
		}

		defer func() {
			if p := recover(); p != nil {
				a.log.Error("panic",
					"request_id", m.requestID,
					"value", p,
					"stack", string(debug.Stack()),
				)
				if !rec.committed {
					writeError(rec, r, http.StatusInternalServerError,
						"internal", "internal error")
				}
			}

			level := slog.LevelInfo
			switch {
			case rec.status >= 500:
				level = slog.LevelWarn
			case rec.status < 300 && r.Method == http.MethodPut:
				level = slog.LevelDebug
			}

			route := ""
			if rc := chi.RouteContext(r.Context()); rc != nil {
				route = rc.RoutePattern()
			}

			if route == "" {
				route = "unmatched"
			}

			method := normalizeMethod(r.Method)
			duration := time.Since(start).Seconds()

			httpRequests.WithLabelValues(
				method,
				route,
				strconv.Itoa(rec.status),
			).Inc()

			httpDuration.WithLabelValues(method, route).Observe(duration)

			a.log.Log(ctx, level, "request",
				"method", r.Method,
				"route", route,
				"status", rec.status,
				"duration_ms", time.Since(start).Milliseconds(),
				"principal", m.principal,
				"request_id", m.requestID,
				"correlation_id", m.correlationID,
			)
		}()

		next.ServeHTTP(rec, r)
	})
}
func (a *api) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, err := tlsauth.Principal(r.TLS)
		if err != nil {
			writeError(w, r, http.StatusUnauthorized,
				"unauthenticated", "a workload certificate is required")
			return
		}

		meta(r.Context()).principal = principal

		if !a.policy.Known(principal) {
			writeError(w, r, http.StatusForbidden,
				"forbidden", "identity is not permitted")
			return
		}

		if !a.limiter.allow(principal) {
			w.Header().Set("Retry-After", "1")
			writeError(w, r, http.StatusTooManyRequests,
				"rate_limited", "too many requests")
			return
		}

		next.ServeHTTP(w, r)
	})
}
