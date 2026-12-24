package config

import (
	"strings"
	"testing"
	"time"
)

func validConfig() Config {
	cfg := Default()
	cfg.Discovery.RegistryBaseURL = "https://127.0.0.1:8081"
	cfg.Discovery.ClientCertFile = ".certs/load-balancer.crt"
	cfg.Discovery.ClientKeyFile = ".certs/load-balancer.key"
	cfg.Discovery.CAFile = ".certs/ca.crt"
	return cfg
}

func setRequiredDiscoveryEnv(t *testing.T) {
	t.Helper()

	t.Setenv("TOMATO_LB_REGISTRY_CLIENT_CERT_FILE", ".certs/load-balancer.crt")
	t.Setenv("TOMATO_LB_REGISTRY_CLIENT_KEY_FILE", ".certs/load-balancer.key")
	t.Setenv("TOMATO_LB_REGISTRY_CA_FILE", ".certs/ca.crt")
}

func TestDefaultConfiguration(t *testing.T) {
	cfg := Default()

	if cfg.Server.ListenAddress != ":8080" {
		t.Fatalf("unexpected server address: %q", cfg.Server.ListenAddress)
	}
	if cfg.Balancer.Algorithm != AlgorithmRoundRobin {
		t.Fatalf("unexpected default algorithm: %q", cfg.Balancer.Algorithm)
	}
	if cfg.Proxy.MaxConnsPerHost <= 0 {
		t.Fatal("MaxConnsPerHost must be positive")
	}
}

func TestValidConfiguration(t *testing.T) {
	cfg := validConfig()

	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid configuration rejected: %v", err)
	}
}

func TestValidateRejectsInvalidAlgorithm(t *testing.T) {
	cfg := validConfig()
	cfg.Balancer.Algorithm = "random"

	if err := cfg.Validate(); err == nil {
		t.Fatal("expected unsupported algorithm error")
	}
}

func TestValidateRejectsInvalidRegistryURL(t *testing.T) {
	tests := []string{
		"",
		"ftp://registry.local",
		"http://user:password@registry.local",
		"http://registry.local?token=secret",
		"http://registry.local#fragment",
	}

	for _, value := range tests {
		t.Run(value, func(t *testing.T) {
			cfg := validConfig()
			cfg.Discovery.RegistryBaseURL = value

			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected invalid registry URL: %q", value)
			}
		})
	}
}

func TestValidateRequiresRegistryTLSFiles(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Config)
	}{
		{
			name: "client certificate",
			change: func(c *Config) {
				c.Discovery.ClientCertFile = ""
			},
		},
		{
			name: "client key",
			change: func(c *Config) {
				c.Discovery.ClientKeyFile = ""
			},
		},
		{
			name: "CA file",
			change: func(c *Config) {
				c.Discovery.CAFile = ""
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.change(&cfg)

			if err := cfg.Validate(); err == nil {
				t.Fatal("expected certificate configuration validation error")
			}
		})
	}
}

func TestValidateRejectsInvalidTimeouts(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Config)
	}{
		{
			name: "read header timeout",
			change: func(c *Config) {
				c.Server.ReadHeaderTimeout = 0
			},
		},
		{
			name: "idle timeout",
			change: func(c *Config) {
				c.Server.IdleTimeout = -time.Second
			},
		},
		{
			name: "health timeout exceeds interval",
			change: func(c *Config) {
				c.Health.Timeout = c.Health.Interval + time.Second
			},
		},
		{
			name: "discovery stale age",
			change: func(c *Config) {
				c.Discovery.MaxStaleAge = time.Second
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validConfig()
			tt.change(&cfg)

			if err := cfg.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestValidateRejectsInvalidListenAddresses(t *testing.T) {
	tests := []string{
		"",
		"localhost",
		":0",
		":65536",
		":not-a-port",
	}

	for _, address := range tests {
		t.Run(address, func(t *testing.T) {
			cfg := validConfig()
			cfg.Server.ListenAddress = address

			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected invalid listen address: %q", address)
			}
		})
	}
}

func TestValidationErrorsIdentifyField(t *testing.T) {
	cfg := validConfig()
	cfg.Proxy.DialTimeout = 0

	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation error")
	}

	if !strings.Contains(err.Error(), "proxy.dial_timeout") {
		t.Fatalf("error does not identify field: %v", err)
	}
}

func TestLoadFromEnvUsesDefaults(t *testing.T) {
	setRequiredDiscoveryEnv(t)
	t.Setenv("TOMATO_LB_REGISTRY_BASE_URL", "https://127.0.0.1:8081")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv() error = %v", err)
	}

	if cfg.Server.ListenAddress != ":8080" {
		t.Errorf("ListenAddress = %q, want :8080", cfg.Server.ListenAddress)
	}
	if cfg.Balancer.Algorithm != AlgorithmRoundRobin {
		t.Errorf("Algorithm = %q, want %q", cfg.Balancer.Algorithm, AlgorithmRoundRobin)
	}
}

func TestLoadFromEnvAppliesOverrides(t *testing.T) {
	setRequiredDiscoveryEnv(t)
	t.Setenv("TOMATO_LB_REGISTRY_BASE_URL", "https://registry.example.com")
	t.Setenv("TOMATO_LB_SERVER_LISTEN_ADDRESS", ":8181")
	t.Setenv("TOMATO_LB_BALANCER_ALGORITHM", AlgorithmLeastConnections)
	t.Setenv("TOMATO_LB_HEALTH_INTERVAL", "10s")
	t.Setenv("TOMATO_LB_PROXY_MAX_CONNS_PER_HOST", "512")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("LoadFromEnv() error = %v", err)
	}

	if cfg.Server.ListenAddress != ":8181" {
		t.Errorf("ListenAddress = %q, want :8181", cfg.Server.ListenAddress)
	}
	if cfg.Balancer.Algorithm != AlgorithmLeastConnections {
		t.Errorf("Algorithm = %q, want %q", cfg.Balancer.Algorithm, AlgorithmLeastConnections)
	}
	if cfg.Health.Interval != 10*time.Second {
		t.Errorf("Health.Interval = %v, want 10s", cfg.Health.Interval)
	}
	if cfg.Proxy.MaxConnsPerHost != 512 {
		t.Errorf("MaxConnsPerHost = %d, want 512", cfg.Proxy.MaxConnsPerHost)
	}
	if cfg.Discovery.ClientCertFile != ".certs/load-balancer.crt" {
		t.Errorf("ClientCertFile = %q", cfg.Discovery.ClientCertFile)
	}
}

func TestLoadFromEnvRejectsInvalidDuration(t *testing.T) {
	setRequiredDiscoveryEnv(t)
	t.Setenv("TOMATO_LB_REGISTRY_BASE_URL", "https://127.0.0.1:8081")
	t.Setenv("TOMATO_LB_HEALTH_INTERVAL", "not-a-duration")

	_, err := LoadFromEnv()
	if err == nil || !strings.Contains(err.Error(), "TOMATO_LB_HEALTH_INTERVAL") {
		t.Fatalf("expected duration parsing error, got %v", err)
	}
}

func TestLoadFromEnvRequiresRegistryURL(t *testing.T) {
	setRequiredDiscoveryEnv(t)
	t.Setenv("TOMATO_LB_REGISTRY_BASE_URL", "")

	_, err := LoadFromEnv()
	if err == nil || !strings.Contains(err.Error(), "discovery.registry_base_url") {
		t.Fatalf("expected registry URL validation error, got %v", err)
	}
}

func TestLoadFromEnvRejectsInvalidInteger(t *testing.T) {
	setRequiredDiscoveryEnv(t)
	t.Setenv("TOMATO_LB_REGISTRY_BASE_URL", "https://127.0.0.1:8081")
	t.Setenv("TOMATO_LB_PROXY_MAX_CONNS_PER_HOST", "many")

	_, err := LoadFromEnv()
	if err == nil || !strings.Contains(err.Error(), "TOMATO_LB_PROXY_MAX_CONNS_PER_HOST") {
		t.Fatalf("expected integer parsing error, got %v", err)
	}
}
