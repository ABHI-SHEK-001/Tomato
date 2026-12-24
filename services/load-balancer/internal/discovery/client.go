package discovery

import (
    "context"
    "crypto/tls"
    "crypto/x509"
    "encoding/json"
    "errors"
    "fmt"
    "net"
    "net/http"
    "net/url"
    "os"
    "strconv"
    "strings"
    "time"

    "github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
    "github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
)

var (
    ErrInvalidSnapshot = errors.New("invalid registry snapshot")
    ErrInvalidTLS      = errors.New("invalid registry TLS configuration")
)

type Client struct {
    baseURL    *url.URL
    httpClient *http.Client
}

type Snapshot struct {
    Epoch     string     `json:"epoch"`
    Revision  int64      `json:"revision"`
    Instances []Instance `json:"instances"`
}

type Instance struct {
    ServiceName  string   `json:"service_name"`
    InstanceID   string   `json:"instance_id"`
    Host         string   `json:"host"`
    Port         int      `json:"port"`
    Version      string   `json:"version"`
    Zone         string   `json:"zone"`
    Capabilities []string `json:"capabilities"`

    Status        string    `json:"status"`
    RegisteredAt  time.Time `json:"registered_at"`
    LastHeartbeat time.Time `json:"last_heartbeat"`
    ExpiresAt     time.Time `json:"expires_at"`
}

type Result struct {
    Epoch    string
    Revision int64
    Backends []backend.BackendConfig
}

func NewClient(cfg config.DiscoveryConfig) (*Client, error) {
    if cfg.RegistryBaseURL == "" {
        return nil, errors.New("registry base URL is required")
    }

    baseURL, err := url.Parse(cfg.RegistryBaseURL)
    if err != nil {
        return nil, fmt.Errorf("parse registry URL: %w", err)
    }

    if (baseURL.Scheme != "https" && baseURL.Scheme != "http") ||
        baseURL.Host == "" ||
        baseURL.User != nil ||
        baseURL.RawQuery != "" ||
        baseURL.Fragment != "" {
        return nil, errors.New("invalid registry base URL")
    }

    if cfg.RequestTimeout <= 0 {
        return nil, errors.New("registry request timeout must be positive")
    }

    cert, err := tls.LoadX509KeyPair(
        cfg.ClientCertFile,
        cfg.ClientKeyFile,
    )
    if err != nil {
        return nil, fmt.Errorf("load registry client certificate: %w", err)
    }

    caPEM, err := os.ReadFile(cfg.CAFile)
    if err != nil {
        return nil, fmt.Errorf("read registry CA: %w", err)
    }

    roots := x509.NewCertPool()
    if !roots.AppendCertsFromPEM(caPEM) {
        return nil, fmt.Errorf("%w: CA file contains no valid certificates", ErrInvalidTLS)
    }

    tlsConfig := &tls.Config{
        MinVersion:   tls.VersionTLS13,
        Certificates: []tls.Certificate{cert},
        RootCAs:      roots,
    }

    transport := &http.Transport{
        TLSClientConfig:     tlsConfig,
        MaxIdleConns:        32,
        MaxIdleConnsPerHost: 8,
        IdleConnTimeout:     90 * time.Second,
        TLSHandshakeTimeout: 5 * time.Second,
        ResponseHeaderTimeout: cfg.RequestTimeout,
        DialContext: (&net.Dialer{
            Timeout:   cfg.RequestTimeout,
            KeepAlive: 30 * time.Second,
        }).DialContext,
    }

    return &Client{
        baseURL: baseURL,
        httpClient: &http.Client{
            Transport: transport,
            Timeout:   cfg.RequestTimeout,
        },
    }, nil
}

func (c *Client) Close() {
    if c != nil && c.httpClient != nil {
        c.httpClient.CloseIdleConnections()
    }
}

func (c *Client) Fetch(ctx context.Context, serviceName string) (Result, error) {
    if c == nil || c.httpClient == nil || c.baseURL == nil {
        return Result{}, errors.New("registry client is not initialized")
    }

    if serviceName == "" || strings.TrimSpace(serviceName) != serviceName {
        return Result{}, errors.New("invalid service name")
    }

    endpoint := *c.baseURL
    endpoint.Path = strings.TrimRight(endpoint.Path, "/") +
        "/internal/v1/services/" + url.PathEscape(serviceName) + "/instances"
    endpoint.RawPath = ""

    req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
    if err != nil {
        return Result{}, fmt.Errorf("create registry request: %w", err)
    }

    req.Header.Set("Accept", "application/json")

    resp, err := c.httpClient.Do(req)
    if err != nil {
        return Result{}, fmt.Errorf("request registry snapshot: %w", err)
    }
    defer resp.Body.Close()

    if resp.StatusCode != http.StatusOK {
        return Result{}, fmt.Errorf("registry returned HTTP %d", resp.StatusCode)
    }

    var snapshot Snapshot
    decoder := json.NewDecoder(resp.Body)
    decoder.DisallowUnknownFields()

    if err := decoder.Decode(&snapshot); err != nil {
        return Result{}, fmt.Errorf("decode registry snapshot: %w", err)
    }

    if snapshot.Epoch == "" || snapshot.Revision < 0 || snapshot.Instances == nil {
        return Result{}, fmt.Errorf("%w: missing epoch, invalid revision, or missing instances", ErrInvalidSnapshot)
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
            return Result{}, fmt.Errorf("%w: instance %q has unknown status %q", ErrInvalidSnapshot, instance.InstanceID, instance.Status)
        }

        if instance.InstanceID == "" {
            return Result{}, fmt.Errorf("%w: empty instance ID", ErrInvalidSnapshot)
        }

        if _, exists := seen[instance.InstanceID]; exists {
            return Result{}, fmt.Errorf("%w: duplicate instance ID %q", ErrInvalidSnapshot, instance.InstanceID)
        }
        seen[instance.InstanceID] = struct{}{}

        if instance.Host == "" || instance.Port < 1 || instance.Port > 65535 {
            return Result{}, fmt.Errorf("%w: invalid address for instance %q", ErrInvalidSnapshot, instance.InstanceID)
        }

        host := strings.TrimSpace(instance.Host)
        if host != instance.Host {
            return Result{}, fmt.Errorf("%w: invalid host for instance %q", ErrInvalidSnapshot, instance.InstanceID)
        }

        address := net.JoinHostPort(host, strconv.Itoa(instance.Port))
        target := url.URL{
            Scheme: "http",
            Host:   address,
        }

        result.Backends = append(result.Backends, backend.BackendConfig{
            ID:     instance.InstanceID,
            URL:    target.String(),
            Weight: 1,
        })
    }

    return result, nil
}
