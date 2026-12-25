package discovery

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

const (
	watchEventSnapshot  = "snapshot"
	watchEventHeartbeat = "heartbeat"
	maxSSELineSize      = 1 << 20
)

type sseEvent struct {
	Event string
	ID    string
	Data  string
}

// Run maintains an SSE connection and applies complete snapshots to Manager.
// It reconnects after stream failures and returns only when ctx is cancelled
// or the manager/client configuration is invalid.
func (c *Client) Run(ctx context.Context, serviceName string, manager *Manager) error {
	if c == nil || c.httpClient == nil || c.baseURL == nil {
		return errors.New("registry client is not initialized")
	}
	if manager == nil {
		return errors.New("discovery manager is required")
	}
	if !validServiceName(serviceName) {
		return errors.New("invalid service name")
	}

	lastEventID := ""
	backoff := 500 * time.Millisecond
	const maxBackoff = 15 * time.Second

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := c.watch(ctx, serviceName, manager, lastEventID, func(id string) {
			if id != "" {
				lastEventID = id
			}
		})

		if ctx.Err() != nil {
			return ctx.Err()
		}

		// Stream failures are reconnectable. Invalid snapshots are rejected
		// without replacing the existing backend pool.
		_ = err

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return ctx.Err()
		case <-timer.C:
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (c *Client) watch(
	ctx context.Context,
	serviceName string,
	manager *Manager,
	lastEventID string,
	saveID func(string),
) error {
	endpoint := *c.baseURL
	endpoint.Path = strings.TrimRight(endpoint.Path, "/") +
		"/internal/v1/services/" + url.PathEscape(serviceName) + "/watch"
	endpoint.RawPath = ""

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return fmt.Errorf("create watch request: %w", err)
	}

	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}

	streamClient := *c.httpClient
	streamClient.Timeout = 0

	resp, err := streamClient.Do(req)
	if err != nil {
		return fmt.Errorf("connect registry watch: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry watch returned HTTP %d", resp.StatusCode)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "text/event-stream") {
		return fmt.Errorf("unexpected registry watch content type %q", contentType)
	}

	reader := bufio.NewReaderSize(resp.Body, 4096)
	event := sseEvent{}

	dispatch := func() error {
		if event.Event == "" && event.Data == "" && event.ID == "" {
			return nil
		}

		switch event.Event {
		case watchEventHeartbeat:
			if err := manager.MarkHeartbeatAt(time.Now()); err != nil {
				return err
			}

		case watchEventSnapshot:
			var snapshot Snapshot
			if err := json.Unmarshal([]byte(event.Data), &snapshot); err != nil {
				return fmt.Errorf("decode SSE snapshot: %w", err)
			}

			result, err := snapshotResult(snapshot, serviceName)
			if err != nil {
				return err
			}
			if err := manager.Apply(result); err != nil {
				return fmt.Errorf("apply SSE snapshot: %w", err)
			}

		case "":
			// Ignore unnamed events.

		default:
			// Unknown event types are ignored for forward compatibility.
		}

		// Commit the event ID only after successful event processing.
		if event.ID != "" {
			saveID(event.ID)
		}

		event = sseEvent{}
		return nil
	}

	for {
		line, err := readSSELine(reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return io.EOF
			}
			return err
		}

		if line == "" {
			if err := dispatch(); err != nil {
				return err
			}
			continue
		}

		if strings.HasPrefix(line, ":") {
			// Registry keepalive comments confirm the SSE connection is alive.
			if err := manager.MarkHeartbeatAt(time.Now()); err != nil {
				return err
			}
			continue
		}

		field, value, found := strings.Cut(line, ":")
		if !found {
			value = ""
		} else {
			value = strings.TrimPrefix(value, " ")
		}

		switch field {
		case "event":
			event.Event = value

		case "data":
			if event.Data != "" {
				event.Data += "\n"
			}
			event.Data += value

		case "id":
			if !strings.ContainsRune(value, '\x00') {
				event.ID = value
			}

		case "retry":
			// Reconnect backoff is controlled locally.
			if _, parseErr := strconv.Atoi(value); parseErr == nil {
				// Valid server hint; local bounded backoff remains authoritative.
			}
		}
	}
}

func readSSELine(reader *bufio.Reader) (string, error) {
	var line []byte

	for {
		part, prefix, err := reader.ReadLine()
		if err != nil {
			return "", err
		}

		if len(line)+len(part) > maxSSELineSize {
			return "", errors.New("SSE line exceeds maximum size")
		}

		line = append(line, part...)
		if !prefix {
			return string(line), nil
		}
	}
}

func snapshotResult(snapshot Snapshot, serviceName string) (Result, error) {
	if snapshot.Epoch == "" || snapshot.Revision < 0 || snapshot.Instances == nil {
		return Result{}, fmt.Errorf("%w: invalid SSE snapshot metadata", ErrInvalidSnapshot)
	}

	result := Result{
		Epoch:    snapshot.Epoch,
		Revision: snapshot.Revision,
		Backends: make([]backend.BackendConfig, 0, len(snapshot.Instances)),
	}

	seen := make(map[string]struct{}, len(snapshot.Instances))
	for _, instance := range snapshot.Instances {
		if instance.ServiceName != serviceName {
			return Result{}, fmt.Errorf("%w: unexpected service %q", ErrInvalidSnapshot, instance.ServiceName)
		}
		if instance.Status == "draining" {
			continue
		}
		if instance.Status != "ready" {
			return Result{}, fmt.Errorf("%w: unknown status %q", ErrInvalidSnapshot, instance.Status)
		}
		if instance.InstanceID == "" || instance.Host == "" || instance.Port < 1 || instance.Port > 65535 {
			return Result{}, fmt.Errorf("%w: invalid instance address or ID", ErrInvalidSnapshot)
		}
		if _, exists := seen[instance.InstanceID]; exists {
			return Result{}, fmt.Errorf("%w: duplicate instance ID %q", ErrInvalidSnapshot, instance.InstanceID)
		}
		seen[instance.InstanceID] = struct{}{}

		result.Backends = append(result.Backends, backend.BackendConfig{
			ID:     instance.InstanceID,
			URL:    "http://" + net.JoinHostPort(instance.Host, strconv.Itoa(instance.Port)),
			Weight: 1,
		})
	}

	return result, nil
}
