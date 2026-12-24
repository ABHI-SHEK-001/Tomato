package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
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
	UpstreamService string
	RegistryBaseURL string
	ClientCertFile  string
	ClientKeyFile   string
	CAFile          string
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
			UpstreamService: "api-gateway",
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

// LoadFromEnv loads configuration from environment variables over defaults.
func LoadFromEnv() (Config, error) {
	cfg := Default()

	stringSettings := []struct {
		name   string
		target *string
	}{
		{"TOMATO_LB_SERVER_LISTEN_ADDRESS", &cfg.Server.ListenAddress},
		{"TOMATO_LB_REGISTRY_BASE_URL", &cfg.Discovery.RegistryBaseURL},
		{"TOMATO_LB_UPSTREAM_SERVICE", &cfg.Discovery.UpstreamService},
		{"TOMATO_LB_REGISTRY_CLIENT_CERT_FILE", &cfg.Discovery.ClientCertFile},
		{"TOMATO_LB_REGISTRY_CLIENT_KEY_FILE", &cfg.Discovery.ClientKeyFile},
		{"TOMATO_LB_REGISTRY_CA_FILE", &cfg.Discovery.CAFile},
		{"TOMATO_LB_BALANCER_ALGORITHM", &cfg.Balancer.Algorithm},
		{"TOMATO_LB_METRICS_LISTEN_ADDRESS", &cfg.Observability.MetricsListenAddress},
	}

	for _, setting := range stringSettings {
		if err := setString(setting.name, setting.target); err != nil {
			return Config{}, err
		}
	}

	durationSettings := []struct {
		name   string
		target *time.Duration
	}{
		{"TOMATO_LB_SERVER_READ_HEADER_TIMEOUT", &cfg.Server.ReadHeaderTimeout},
		{"TOMATO_LB_SERVER_IDLE_TIMEOUT", &cfg.Server.IdleTimeout},
		{"TOMATO_LB_SERVER_SHUTDOWN_TIMEOUT", &cfg.Server.ShutdownTimeout},
		{"TOMATO_LB_DISCOVERY_REFRESH_INTERVAL", &cfg.Discovery.RefreshInterval},
		{"TOMATO_LB_DISCOVERY_REQUEST_TIMEOUT", &cfg.Discovery.RequestTimeout},
		{"TOMATO_LB_DISCOVERY_MAX_STALE_AGE", &cfg.Discovery.MaxStaleAge},
		{"TOMATO_LB_HEALTH_INTERVAL", &cfg.Health.Interval},
		{"TOMATO_LB_HEALTH_TIMEOUT", &cfg.Health.Timeout},
		{"TOMATO_LB_PROXY_DIAL_TIMEOUT", &cfg.Proxy.DialTimeout},
		{"TOMATO_LB_PROXY_RESPONSE_HEADER_TIMEOUT", &cfg.Proxy.ResponseHeaderTimeout},
		{"TOMATO_LB_PROXY_IDLE_CONN_TIMEOUT", &cfg.Proxy.IdleConnTimeout},
	}

	for _, setting := range durationSettings {
		if err := setDuration(setting.name, setting.target); err != nil {
			return Config{}, err
		}
	}

	intSettings := []struct {
		name   string
		target *int
	}{
		{"TOMATO_LB_SERVER_MAX_HEADER_BYTES", &cfg.Server.MaxHeaderBytes},
		{"TOMATO_LB_HEALTH_HEALTHY_THRESHOLD", &cfg.Health.HealthyThreshold},
		{"TOMATO_LB_HEALTH_UNHEALTHY_THRESHOLD", &cfg.Health.UnhealthyThreshold},
		{"TOMATO_LB_PROXY_MAX_IDLE_CONNS", &cfg.Proxy.MaxIdleConns},
		{"TOMATO_LB_PROXY_MAX_IDLE_CONNS_PER_HOST", &cfg.Proxy.MaxIdleConnsPerHost},
		{"TOMATO_LB_PROXY_MAX_CONNS_PER_HOST", &cfg.Proxy.MaxConnsPerHost},
	}

	for _, setting := range intSettings {
		if err := setInt(setting.name, setting.target); err != nil {
			return Config{}, err
		}
	}

	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func setString(name string, target *string) error {
	value, exists := os.LookupEnv(name)
	if !exists {
		return nil
	}

	*target = strings.TrimSpace(value)
	return nil
}

func setDuration(name string, target *time.Duration) error {
	value, exists := os.LookupEnv(name)
	if !exists {
		return nil
	}

	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("%s is invalid: %w", name, err)
	}

	*target = parsed
	return nil
}

func setInt(name string, target *int) error {
	value, exists := os.LookupEnv(name)
	if !exists {
		return nil
	}

	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fmt.Errorf("%s is invalid: %w", name, err)
	}

	*target = parsed
	return nil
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

	if strings.TrimSpace(c.Discovery.UpstreamService) == "" {
		return fmt.Errorf("discovery.upstream_service must not be empty")
	}
	if err := validateRegistryURL(c.Discovery.RegistryBaseURL); err != nil {
		return err
	}
	if strings.TrimSpace(c.Discovery.ClientCertFile) == "" {
		return fmt.Errorf("discovery.client_cert_file must not be empty")
	}
	if strings.TrimSpace(c.Discovery.ClientKeyFile) == "" {
		return fmt.Errorf("discovery.client_key_file must not be empty")
	}
	if strings.TrimSpace(c.Discovery.CAFile) == "" {
		return fmt.Errorf("discovery.ca_file must not be empty")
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
	if strings.TrimSpace(address) != address ||
		strings.ContainsAny(address, " \t\r\n") {
		return fmt.Errorf("%s must not contain whitespace", field)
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
	if strings.TrimSpace(raw) != raw {
		return fmt.Errorf("discovery.registry_base_url must not contain surrounding whitespace")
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

	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("discovery.registry_base_url contains an invalid port")
		}
	}

	return nil
}
