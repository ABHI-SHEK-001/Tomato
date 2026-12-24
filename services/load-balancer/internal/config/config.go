package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	AlgorithmRoundRobin         = "round_robin"
	AlgorithmWeightedRoundRobin = "weighted_round_robin"
	AlgorithmLeastConnections   = "least_connections"
	AlgorithmPowerOfTwoChoices  = "power_of_two_choices"
)

type Config struct {
	Server        ServerConfig
	Discovery     DiscoveryConfig
	Health        HealthConfig
	Proxy         ProxyConfig
	Balancer      BalancerConfig
	Observability ObservabilityConfig
}

type ServerConfig struct {
	ListenAddress     string
	ReadHeaderTimeout time.Duration
	IdleTimeout       time.Duration
	MaxHeaderBytes    int
	ShutdownTimeout   time.Duration
}

type DiscoveryConfig struct {
	RegistryBaseURL string
	RefreshInterval time.Duration
	RequestTimeout  time.Duration
	MaxStaleAge     time.Duration
}

type HealthConfig struct {
	Interval           time.Duration
	Timeout            time.Duration
	HealthyThreshold   int
	UnhealthyThreshold int
}

type ProxyConfig struct {
	DialTimeout           time.Duration
	ResponseHeaderTimeout time.Duration
	IdleConnTimeout       time.Duration
	MaxIdleConns          int
	MaxIdleConnsPerHost   int
	MaxConnsPerHost       int
}

type BalancerConfig struct {
	Algorithm string
}

type ObservabilityConfig struct {
	MetricsListenAddress string
}

func Default() Config {
	return Config{
		Server: ServerConfig{
			ListenAddress:     ":8080",
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       60 * time.Second,
			MaxHeaderBytes:    1 << 20,
			ShutdownTimeout:   15 * time.Second,
		},
		Discovery: DiscoveryConfig{
			RefreshInterval: 5 * time.Second,
			RequestTimeout:  2 * time.Second,
			MaxStaleAge:     30 * time.Second,
		},
		Health: HealthConfig{
			Interval:           5 * time.Second,
			Timeout:            2 * time.Second,
			HealthyThreshold:   2,
			UnhealthyThreshold: 3,
		},
		Proxy: ProxyConfig{
			DialTimeout:           3 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConns:          128,
			MaxIdleConnsPerHost:   32,
			MaxConnsPerHost:       256,
		},
		Balancer: BalancerConfig{
			Algorithm: AlgorithmRoundRobin,
		},
		Observability: ObservabilityConfig{
			MetricsListenAddress: ":9090",
		},
	}
}

func (c Config) Validate() error {
	if err := validateListenAddress("server.listen_address", c.Server.ListenAddress); err != nil {
		return err
	}
	if err := validateListenAddress("observability.metrics_listen_address", c.Observability.MetricsListenAddress); err != nil {
		return err
	}

	if c.Server.ReadHeaderTimeout <= 0 {
		return fmt.Errorf("server.read_header_timeout must be positive")
	}
	if c.Server.IdleTimeout <= 0 {
		return fmt.Errorf("server.idle_timeout must be positive")
	}
	if c.Server.ShutdownTimeout <= 0 {
		return fmt.Errorf("server.shutdown_timeout must be positive")
	}
	if c.Server.MaxHeaderBytes < 1024 {
		return fmt.Errorf("server.max_header_bytes must be at least 1024")
	}

	if err := validateRegistryURL(c.Discovery.RegistryBaseURL); err != nil {
		return err
	}
	if c.Discovery.RefreshInterval <= 0 {
		return fmt.Errorf("discovery.refresh_interval must be positive")
	}
	if c.Discovery.RequestTimeout <= 0 {
		return fmt.Errorf("discovery.request_timeout must be positive")
	}
	if c.Discovery.MaxStaleAge < c.Discovery.RefreshInterval {
		return fmt.Errorf("discovery.max_stale_age must be at least discovery.refresh_interval")
	}

	if c.Health.Interval <= 0 {
		return fmt.Errorf("health.interval must be positive")
	}
	if c.Health.Timeout <= 0 || c.Health.Timeout > c.Health.Interval {
		return fmt.Errorf("health.timeout must be positive and no greater than health.interval")
	}
	if c.Health.HealthyThreshold < 1 {
		return fmt.Errorf("health.healthy_threshold must be at least 1")
	}
	if c.Health.UnhealthyThreshold < 1 {
		return fmt.Errorf("health.unhealthy_threshold must be at least 1")
	}

	if c.Proxy.DialTimeout <= 0 {
		return fmt.Errorf("proxy.dial_timeout must be positive")
	}
	if c.Proxy.ResponseHeaderTimeout <= 0 {
		return fmt.Errorf("proxy.response_header_timeout must be positive")
	}
	if c.Proxy.IdleConnTimeout <= 0 {
		return fmt.Errorf("proxy.idle_conn_timeout must be positive")
	}
	if c.Proxy.MaxIdleConns < 1 {
		return fmt.Errorf("proxy.max_idle_conns must be at least 1")
	}
	if c.Proxy.MaxIdleConnsPerHost < 1 {
		return fmt.Errorf("proxy.max_idle_conns_per_host must be at least 1")
	}
	if c.Proxy.MaxConnsPerHost < 1 {
		return fmt.Errorf("proxy.max_conns_per_host must be at least 1")
	}
	if c.Proxy.MaxIdleConnsPerHost > c.Proxy.MaxConnsPerHost {
		return fmt.Errorf("proxy.max_idle_conns_per_host cannot exceed proxy.max_conns_per_host")
	}

	switch c.Balancer.Algorithm {
	case AlgorithmRoundRobin,
		AlgorithmWeightedRoundRobin,
		AlgorithmLeastConnections,
		AlgorithmPowerOfTwoChoices:
	default:
		return fmt.Errorf("balancer.algorithm %q is unsupported", c.Balancer.Algorithm)
	}

	return nil
}

func validateListenAddress(field, address string) error {
	if strings.TrimSpace(address) == "" {
		return fmt.Errorf("%s must not be empty", field)
	}

	_, port, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%s is invalid: %w", field, err)
	}

	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%s must contain a valid TCP port", field)
	}

	return nil
}

func validateRegistryURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("discovery.registry_base_url must not be empty")
	}

	u, err := url.ParseRequestURI(raw)
	if err != nil {
		return fmt.Errorf("discovery.registry_base_url is invalid: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("discovery.registry_base_url must use http or https")
	}
	if u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("discovery.registry_base_url must include a host")
	}
	if u.User != nil {
		return fmt.Errorf("discovery.registry_base_url must not contain credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("discovery.registry_base_url must not contain a query or fragment")
	}

	return nil
}
