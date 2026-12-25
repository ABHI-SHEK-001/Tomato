package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	// "strconv"
	"time"

	"github.com/go-chi/chi/v5"
)

const (
	watchPollInterval = 500 * time.Millisecond
	watchKeepalive    = 15 * time.Second
	watchMaxLifetime  = 15 * time.Minute
	watchWriteTimeout = 5 * time.Second
)

func (a *api) watch(w http.ResponseWriter, r *http.Request) {
	service := chi.URLParam(r, "name")

	if err := a.policy.AuthorizeRead(
		meta(r.Context()).principal, service,
	); err != nil {
		a.fail(w, r, err)
		return
	}

	select {
	case a.watchers <- struct{}{}:
		defer func() { <-a.watchers }()
	default:
		w.Header().Set("Retry-After", "5")
		writeError(
			w, r,
			http.StatusServiceUnavailable,
			"watch_limit_reached",
			"maximum concurrent watch connections reached",
		)
		return
	}

	controller := http.NewResponseController(w)

	// if err := controller.Flush(); err != nil {
	//     a.log.Error("SSE streaming unsupported",
	//         "error", err,
	//         "request_id", meta(r.Context()).requestID,
	//     )
	//     return
	// }

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")

	snapshot, err := a.store.List(r.Context(), service)
	if err != nil {
		a.fail(w, r, err)
		return
	}

	w.WriteHeader(http.StatusOK)

	send := func() error {
		if err := controller.SetWriteDeadline(
			time.Now().Add(watchWriteTimeout),
		); err != nil {
			return err
		}

		data, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}

		id := fmt.Sprintf("%s:%d", snapshot.Epoch, snapshot.Revision)

		if _, err := fmt.Fprintf(
			w,
			"id: %s\nevent: snapshot\ndata: %s\n\n",
			id,
			data,
		); err != nil {
			return err
		}

		return controller.Flush()
	}

	if err := send(); err != nil {
		a.log.Debug("SSE initial snapshot failed", "error", err)
		return
	}

	poll := time.NewTicker(watchPollInterval)
	defer poll.Stop()

	keepalive := time.NewTicker(watchKeepalive)
	defer keepalive.Stop()

	lifetime := time.NewTimer(watchMaxLifetime)
	defer lifetime.Stop()

	for {
		select {
		case <-r.Context().Done():
			return

		case <-lifetime.C:
			_ = controller.SetWriteDeadline(
				time.Now().Add(watchWriteTimeout),
			)
			_, _ = fmt.Fprint(w, "event: reconnect\ndata: {}\n\n")
			_ = controller.Flush()
			return

		case <-keepalive.C:
			if err := controller.SetWriteDeadline(
				time.Now().Add(watchWriteTimeout),
			); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			if err := controller.Flush(); err != nil {
				return
			}

		case <-poll.C:
			next, err := a.store.List(r.Context(), service)
			if err != nil {
				if err := controller.SetWriteDeadline(
					time.Now().Add(watchWriteTimeout),
				); err != nil {
					return
				}

				payload, _ := json.Marshal(map[string]string{
					"error": "registry temporarily unavailable",
				})

				_, writeErr := fmt.Fprintf(
					w,
					"event: unavailable\ndata: %s\n\n",
					payload,
				)
				if writeErr != nil || controller.Flush() != nil {
					return
				}
				continue
			}

			if next.Epoch == snapshot.Epoch &&
				next.Revision == snapshot.Revision {
				continue
			}

			snapshot = next
			if err := send(); err != nil {
				return
			}
		}
	}
}

// Keep strconv imported for the next step's Last-Event-ID handling.
// var _ = strconv.Itoa
