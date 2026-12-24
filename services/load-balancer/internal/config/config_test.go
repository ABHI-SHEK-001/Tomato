package config

import (
	"strings"
	"testing"
	"time"
)

func validConfig() Config {
	cfg := Default()
	cfg.Discovery.RegistryBaseURL = "http://127.0.0.1:8081"
	return cfg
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
