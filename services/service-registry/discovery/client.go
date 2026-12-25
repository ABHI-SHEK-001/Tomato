package discovery

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrNoSnapshot = errors.New("no discovery snapshot available")
	ErrStale      = errors.New("last-known-good snapshot expired")
)

type Instance struct {
	ServiceName  string   `json:"service_name"`
	InstanceID   string   `json:"instance_id"`
	Host         string   `json:"host"`
	Port         int      `json:"port"`
	Version      string   `json:"version"`
	Zone         string   `json:"zone"`
	Capabilities []string `json:"capabilities"`
	Status       string   `json:"status"`
}

type Snapshot struct {
	Epoch     string     `json:"epoch"`
	Revision  int64      `json:"revision"`
	Instances []Instance `json:"instances"`
}

type Config struct {
	BaseURL    string
	Service    string
	TLSConfig  *tls.Config
	HTTPClient *http.Client
	MaxAge     time.Duration
	RetryDelay time.Duration
}

type Client struct {
	cfg  Config
	http *http.Client

	mu       sync.RWMutex
	snapshot Snapshot
	lastSeen time.Time
	hasData  bool
}

func New(cfg Config) (*Client, error) {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.BaseURL == "" || cfg.Service == "" {
		return nil, errors.New("base URL and service are required")
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = 60 * time.Second
	}
	if cfg.RetryDelay <= 0 {
		cfg.RetryDelay = time.Second
	}

	client := cfg.HTTPClient
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = cfg.TLSConfig
		transport.ResponseHeaderTimeout = 5 * time.Second
		client = &http.Client{
			Transport: transport,
			Timeout:   0,
		}
	}

	return &Client{cfg: cfg, http: client}, nil
}

func (c *Client) Snapshot() (Snapshot, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if !c.hasData {
		return Snapshot{}, ErrNoSnapshot
	}
	if time.Since(c.lastSeen) > c.cfg.MaxAge {
		return Snapshot{}, ErrStale
	}

	return cloneSnapshot(c.snapshot), nil
}

func (c *Client) Run(ctx context.Context) error {
	backoff := c.cfg.RetryDelay

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		err := c.watch(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}

		_ = err
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}

		if backoff < 15*time.Second {
			backoff *= 2
		}
	}
}

func (c *Client) watch(ctx context.Context) error {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		c.cfg.BaseURL+"/internal/v1/services/"+c.cfg.Service+"/watch",
		nil,
	)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("discovery watch returned HTTP %d", resp.StatusCode)
	}
	if !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return errors.New("discovery endpoint did not return SSE")
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 4<<20)

	var event string
	var data strings.Builder

	for scanner.Scan() {
		line := scanner.Text()
		line = strings.TrimSuffix(line, "\r")

		if strings.HasPrefix(line, ":") {
			c.touch()
			continue
		}

		if line == "" {
			if event == "snapshot" && data.Len() > 0 {
				var snapshot Snapshot
				if err := json.Unmarshal([]byte(data.String()), &snapshot); err != nil {
					return err
				}
				if err := validateSnapshot(snapshot, c.cfg.Service); err != nil {
					return err
				}
				c.update(snapshot)
			}
			if event == "reconnect" || event == "unavailable" {
				return errors.New("registry requested reconnection")
			}
			event = ""
			data.Reset()
			continue
		}

		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
		if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}

	if err := scanner.Err(); err != nil {
		return err
	}
	return errors.New("discovery stream closed")
}

func (c *Client) update(snapshot Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.hasData && c.snapshot.Epoch == snapshot.Epoch &&
		snapshot.Revision < c.snapshot.Revision {
		return
	}

	c.snapshot = cloneSnapshot(snapshot)
	c.lastSeen = time.Now()
	c.hasData = true
}

func validateSnapshot(snapshot Snapshot, service string) error {
	if snapshot.Epoch == "" || snapshot.Revision < 0 {
		return errors.New("invalid discovery snapshot metadata")
	}
	for _, instance := range snapshot.Instances {
		if instance.ServiceName != service ||
			instance.InstanceID == "" ||
			instance.Host == "" ||
			instance.Port < 1 || instance.Port > 65535 {
			return errors.New("invalid instance in discovery snapshot")
		}
	}
	return nil
}

func cloneSnapshot(snapshot Snapshot) Snapshot {
	instances := make([]Instance, len(snapshot.Instances))
	copy(instances, snapshot.Instances)

	for i := range instances {
		instances[i].Capabilities = append(
			[]string(nil), instances[i].Capabilities...,
		)
	}
	snapshot.Instances = instances
	return snapshot
}

// ParseRevision parses the revision part of an SSE event ID.
func ParseRevision(id string) (string, int64, error) {
	epoch, revision, ok := strings.Cut(id, ":")
	if !ok || epoch == "" {
		return "", 0, errors.New("invalid event ID")
	}
	n, err := strconv.ParseInt(revision, 10, 64)
	if err != nil || n < 0 {
		return "", 0, errors.New("invalid event revision")
	}
	return epoch, n, nil
}

func (c *Client) touch() {
	c.mu.Lock()
	c.lastSeen = time.Now()
	c.mu.Unlock()
}
