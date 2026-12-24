package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Config struct {
	Environment       string
	HTTPAddress       string
	AdminAddress      string
	TLSCertFile       string
	TLSKeyFile        string
	ClientCAFile      string
	PolicyFile        string
	ValkeyAddress     string
	ValkeyUsername    string
	ValkeyPassword    string
	ValkeyCAFile      string
	LeaseTTL          time.Duration
	HeartbeatInterval time.Duration
	SweepInterval     time.Duration
	RequestTimeout    time.Duration
	ValkeyTimeout     time.Duration
	MaxInstances      int
	RateLimit         float64
	RateBurst         int
	LogLevel          string
}

func Load() (Config, error) {
	c := Config{
		Environment:       env("APP_ENV", "development"),
		HTTPAddress:       env("REGISTRY_HTTP_ADDR", "127.0.0.1:8443"),
		AdminAddress:      env("REGISTRY_ADMIN_ADDR", "127.0.0.1:9100"),
		TLSCertFile:       os.Getenv("REGISTRY_TLS_CERT_FILE"),
		TLSKeyFile:        os.Getenv("REGISTRY_TLS_KEY_FILE"),
		ClientCAFile:      os.Getenv("REGISTRY_CLIENT_CA_FILE"),
		PolicyFile:        os.Getenv("REGISTRY_POLICY_FILE"),
		ValkeyAddress:     os.Getenv("VALKEY_ADDR"),
		ValkeyUsername:    os.Getenv("VALKEY_USERNAME"),
		ValkeyPassword:    os.Getenv("VALKEY_PASSWORD"),
		ValkeyCAFile:      os.Getenv("VALKEY_CA_FILE"),
		LeaseTTL:          duration("REGISTRY_LEASE_TTL", 30*time.Second),
		HeartbeatInterval: duration("REGISTRY_HEARTBEAT_INTERVAL", 10*time.Second),
		SweepInterval:     duration("REGISTRY_SWEEP_INTERVAL", time.Second),
		RequestTimeout:    duration("REGISTRY_REQUEST_TIMEOUT", 3*time.Second),
		ValkeyTimeout:     duration("REGISTRY_VALKEY_TIMEOUT", 2*time.Second),
		MaxInstances:      integer("REGISTRY_MAX_INSTANCES", 20),
		RateLimit:         decimal("REGISTRY_RATE_LIMIT", 20),
		RateBurst:         integer("REGISTRY_RATE_BURST", 40),
		LogLevel:          env("REGISTRY_LOG_LEVEL", "info"),
	}

	if c.Environment != "development" && c.Environment != "production" {
		return Config{}, fmt.Errorf("APP_ENV must be development or production")
	}
	required := map[string]string{
		"REGISTRY_TLS_CERT_FILE":  c.TLSCertFile,
		"REGISTRY_TLS_KEY_FILE":   c.TLSKeyFile,
		"REGISTRY_CLIENT_CA_FILE": c.ClientCAFile,
		"REGISTRY_POLICY_FILE":    c.PolicyFile,
		"VALKEY_ADDR":             c.ValkeyAddress,
		"VALKEY_PASSWORD":         c.ValkeyPassword,
	}
	for name, value := range required {
		if value == "" {
			return Config{}, fmt.Errorf("%s is required", name)
		}
	}
	if c.Environment == "production" && c.ValkeyCAFile == "" {
		return Config{}, fmt.Errorf("VALKEY_CA_FILE is required in production")
	}
	if c.LeaseTTL <= 0 || c.HeartbeatInterval <= 0 ||
		c.SweepInterval <= 0 || c.RequestTimeout <= 0 ||
		c.ValkeyTimeout <= 0 || c.MaxInstances <= 0 ||
		c.RateLimit <= 0 || c.RateBurst <= 0 {
		return Config{}, fmt.Errorf("all durations, limits, and bursts must be positive")
	}
	if c.LeaseTTL <= 2*c.HeartbeatInterval {
		return Config{}, fmt.Errorf("lease TTL must exceed two heartbeat intervals")
	}
	if c.SweepInterval >= c.HeartbeatInterval {
		return Config{}, fmt.Errorf("sweep interval must be shorter than heartbeat interval")
	}
	return c, nil
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func duration(key string, fallback time.Duration) time.Duration {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return -1
	}
	return parsed
}

func integer(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return -1
	}
	return parsed
}

func decimal(key string, fallback float64) float64 {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return -1
	}
	return parsed
}
