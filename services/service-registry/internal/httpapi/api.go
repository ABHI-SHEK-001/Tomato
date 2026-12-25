// Package httpapi serves the registry's versioned internal API.
package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/registry"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/store"
	"github.com/go-chi/chi/v5"
)

const (
	maxBodyBytes  = 8 << 10
	leaseIDHeader = "X-Lease-ID"
)

type Options struct {
	Store          *store.Store
	Policy         *registry.Policy
	Log            *slog.Logger
	LeaseTTL       time.Duration
	Heartbeat      time.Duration
	RequestTimeout time.Duration
	RatePerSecond  float64
	RateBurst      int
}

type api struct {
	store     *store.Store
	policy    *registry.Policy
	log       *slog.Logger
	ttl       time.Duration
	heartbeat time.Duration
	timeout   time.Duration
	limiter   *limiter
	watchers  chan struct{}
}

func New(o Options) http.Handler {
	a := &api{
		store:     o.Store,
		policy:    o.Policy,
		log:       o.Log,
		ttl:       o.LeaseTTL,
		heartbeat: o.Heartbeat,
		timeout:   o.RequestTimeout,
		limiter:   newLimiter(o.RatePerSecond, float64(o.RateBurst), time.Now),
		watchers:  make(chan struct{}, 256),
	}

	r := chi.NewRouter()
	r.Use(a.observe, a.authenticate)
	r.Post("/internal/v1/instances", a.register)
	r.Put("/internal/v1/instances/{id}/heartbeat", a.heartbeatInstance)
	r.Delete("/internal/v1/instances/{id}", a.deregister)
	r.Get("/internal/v1/services/{name}/instances", a.list)
	r.Get("/internal/v1/services/{name}/watch", a.watch)

	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusNotFound, "not_found", "no such route")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, http.StatusMethodNotAllowed,
			"method_not_allowed", "method not allowed")
	})
	return r
}

func Health(s *store.Store) http.Handler {
	r := chi.NewRouter()

	r.Get("/health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "live"})
	})

	r.Get("/health/ready", func(w http.ResponseWriter, r *http.Request) {
		status, state := http.StatusOK, "ready"
		if err := s.Check(r.Context()); err != nil {
			status, state = http.StatusServiceUnavailable, "unavailable"
			switch {
			case errors.Is(err, store.ErrWarming):
				state = "warming"
			case errors.Is(err, store.ErrUnsafeEviction):
				state = "unsafe_eviction_policy"
			}
		}
		writeJSON(w, status, map[string]string{"status": state})
	})

	r.Handle("/metrics", metricsHandler())

	return r
}

func (a *api) register(w http.ResponseWriter, r *http.Request) {
	var body registry.Registration
	if !decode(w, r, &body) {
		return
	}

	normalized, err := body.Normalize()
	if err != nil {
		a.fail(w, r, err)
		return
	}

	principal := meta(r.Context()).principal
	if err := a.policy.AuthorizeRegister(principal, normalized); err != nil {
		a.fail(w, r, err)
		return
	}

	lease, err := a.store.Register(r.Context(), principal, normalized)
	if err != nil {
		a.fail(w, r, err)
		return
	}

	status := http.StatusOK
	if lease.Created {
		status = http.StatusCreated
		a.audit(r, "registered", normalized.InstanceID,
			"service", normalized.ServiceName)
	}

	writeJSON(w, status, map[string]any{
		"instance_id":           normalized.InstanceID,
		"lease_id":              lease.ID,
		"expires_at":            lease.ExpiresAt.UTC(),
		"lease_ttl_ms":          a.ttl.Milliseconds(),
		"heartbeat_interval_ms": a.heartbeat.Milliseconds(),
	})
}

func (a *api) heartbeatInstance(w http.ResponseWriter, r *http.Request) {
	principal, ok := a.writer(w, r)
	if !ok {
		return
	}

	var body struct {
		LeaseID string          `json:"lease_id"`
		Status  registry.Status `json:"status"`
	}
	if !decode(w, r, &body) {
		return
	}

	expires, err := a.store.Heartbeat(
		r.Context(), principal, chi.URLParam(r, "id"),
		body.LeaseID, body.Status,
	)
	if err != nil {
		a.fail(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"expires_at": expires.UTC(),
	})
}

func (a *api) deregister(w http.ResponseWriter, r *http.Request) {
	principal, ok := a.writer(w, r)
	if !ok {
		return
	}

	id := chi.URLParam(r, "id")
	if err := a.store.Deregister(
		r.Context(), principal, id, r.Header.Get(leaseIDHeader),
	); err != nil {
		a.fail(w, r, err)
		return
	}

	a.audit(r, "deregistered", id)
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) list(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if err := a.policy.AuthorizeRead(
		meta(r.Context()).principal, name,
	); err != nil {
		a.fail(w, r, err)
		return
	}

	snapshot, err := a.store.List(r.Context(), name)
	if err != nil {
		a.fail(w, r, err)
		return
	}

	writeJSON(w, http.StatusOK, snapshot)
}

func (a *api) writer(w http.ResponseWriter, r *http.Request) (string, bool) {
	principal := meta(r.Context()).principal
	if !a.policy.MayRegister(principal) {
		a.fail(w, r, registry.ErrForbidden)
		return "", false
	}
	return principal, true
}

func (a *api) audit(r *http.Request, event, instanceID string, extra ...any) {
	m := meta(r.Context())
	args := []any{
		"event", event,
		"instance_id", instanceID,
		"principal", m.principal,
		"request_id", m.requestID,
	}
	a.log.Info("audit", append(args, extra...)...)
}

func (a *api) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	code, message := "internal", "internal error"

	switch {
	case errors.Is(err, registry.ErrInvalid):
		status, code, message = http.StatusBadRequest,
			"invalid_request", err.Error()

	case errors.Is(err, registry.ErrForbidden):
		status, code, message = http.StatusForbidden,
			"forbidden", "operation is not permitted"
		m := meta(r.Context())
		a.log.Warn("audit", "event", "denied",
			"principal", m.principal, "request_id", m.requestID)

	case errors.Is(err, store.ErrLeaseLost):
		status, code, message = http.StatusNotFound,
			"lease_lost", "register again"

	case errors.Is(err, store.ErrConflict):
		status, code, message = http.StatusConflict,
			"conflict", "conflicting registration or status"

	case errors.Is(err, store.ErrLimit):
		status, code, message = http.StatusConflict,
			"instance_limit", "instance limit reached"

	case errors.Is(err, store.ErrWarming):
		status, code, message = http.StatusServiceUnavailable,
			"warming_up", "discovery is not yet authoritative"
		w.Header().Set("Retry-After", "5")

	case errors.Is(err, store.ErrUnavailable):
		status, code, message = http.StatusServiceUnavailable,
			"unavailable", "registry state is unavailable"
		w.Header().Set("Retry-After", "1")
		a.log.Error("store", "error", err,
			"request_id", meta(r.Context()).requestID)

	default:
		a.log.Error("unexpected", "error", err,
			"request_id", meta(r.Context()).requestID)
	}

	writeError(w, r, status, code, message)
}

func decode(w http.ResponseWriter, r *http.Request, into any) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeError(w, r, http.StatusUnsupportedMediaType,
			"unsupported_media_type", "Content-Type must be application/json")
		return false
	}

	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	decoder.DisallowUnknownFields()

	err = decoder.Decode(into)
	if err == nil {
		if _, extra := decoder.Token(); !errors.Is(extra, io.EOF) {
			err = errors.New("trailing data")
		}
	}
	if err == nil {
		return true
	}

	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeError(w, r, http.StatusRequestEntityTooLarge,
			"body_too_large", "request body is too large")
		return false
	}

	writeError(w, r, http.StatusBadRequest,
		"invalid_json", "request body is not a valid object")
	return false
}

func writeError(w http.ResponseWriter, r *http.Request,
	status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":       code,
			"message":    message,
			"request_id": meta(r.Context()).requestID,
		},
	})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
