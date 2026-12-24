package proxy

import (
    "errors"
    "net"
    "net/http"
    "net/http/httputil"
    "net/url"
    "time"

    "github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
    "github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/balancer"
    "github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
)

var (
    ErrNilPool      = errors.New("proxy: backend pool is nil")
    ErrNilSelector  = errors.New("proxy: balancer selector is nil")
    ErrInvalidProxy = errors.New("proxy: invalid transport configuration")
)

type Selector interface {
    Select([]*backend.Backend) (*backend.Backend, error)
}

type Handler struct {
    pool      *backend.Pool
    selector  Selector
    transport *http.Transport
}

func NewSelector(algorithm string) (Selector, error) {
    switch algorithm {
    case config.AlgorithmRoundRobin:
        return balancer.NewRoundRobin(), nil
    case config.AlgorithmWeightedRoundRobin:
        return balancer.NewSmoothWeightedRoundRobin(), nil
    case config.AlgorithmLeastConnections:
        return balancer.NewLeastConnections(), nil
    case config.AlgorithmPowerOfTwoChoices:
        return balancer.NewPowerOfTwoChoices(), nil
    default:
        return nil, errors.New("proxy: unsupported balancing algorithm")
    }
}

func NewHandler(pool *backend.Pool, selector Selector, cfg config.ProxyConfig) (*Handler, error) {
    if pool == nil {
        return nil, ErrNilPool
    }
    if selector == nil {
        return nil, ErrNilSelector
    }
    if cfg.DialTimeout <= 0 ||
        cfg.ResponseHeaderTimeout <= 0 ||
        cfg.IdleConnTimeout <= 0 ||
        cfg.MaxIdleConns < 1 ||
        cfg.MaxIdleConnsPerHost < 1 ||
        cfg.MaxConnsPerHost < 1 ||
        cfg.MaxIdleConnsPerHost > cfg.MaxConnsPerHost {
        return nil, ErrInvalidProxy
    }

    transport := &http.Transport{
        Proxy: http.ProxyFromEnvironment,
        DialContext: (&net.Dialer{
            Timeout:   cfg.DialTimeout,
            KeepAlive: 30 * time.Second,
        }).DialContext,
        ForceAttemptHTTP2:     true,
        MaxIdleConns:          cfg.MaxIdleConns,
        MaxIdleConnsPerHost:   cfg.MaxIdleConnsPerHost,
        MaxConnsPerHost:       cfg.MaxConnsPerHost,
        IdleConnTimeout:       cfg.IdleConnTimeout,
        TLSHandshakeTimeout:   cfg.DialTimeout,
        ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
        ExpectContinueTimeout: time.Second,
    }

    return &Handler{
        pool:      pool,
        selector:  selector,
        transport: transport,
    }, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
    selected, err := h.selector.Select(h.pool.Healthy())
    if err != nil || selected == nil {
        http.Error(w, "no healthy upstream available", http.StatusServiceUnavailable)
        return
    }

    target := selected.URL()
    if target == nil {
        http.Error(w, "upstream unavailable", http.StatusBadGateway)
        return
    }

    selected.BeginRequest()
    defer selected.EndRequest()

    proxy := httputil.NewSingleHostReverseProxy(target)
    proxy.Transport = h.transport
    proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
        http.Error(w, "upstream request failed", http.StatusBadGateway)
    }

    proxy.ServeHTTP(w, r)
}

func (h *Handler) CloseIdleConnections() {
    if h != nil && h.transport != nil {
        h.transport.CloseIdleConnections()
    }
}

// TargetURL returns a defensive copy of a backend URL.
// It is useful for callers that need to inspect a selected upstream.
func TargetURL(b *backend.Backend) *url.URL {
    if b == nil {
        return nil
    }
    return b.URL()
}
