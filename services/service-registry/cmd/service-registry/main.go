// Command service-registry runs the TOMATO LIVE Service Registry.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/config"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/httpapi"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/store"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/telemetry"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/tlsauth"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

func main() {
	ctx, stop := signal.NotifyContext(
		context.Background(), os.Interrupt, syscall.SIGTERM,
	)
	defer stop()

	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "service-registry:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}

	var level slog.LevelVar
	switch cfg.LogLevel {
	case "debug":
		level.Set(slog.LevelDebug)
	case "warn":
		level.Set(slog.LevelWarn)
	case "error":
		level.Set(slog.LevelError)
	default:
		level.Set(slog.LevelInfo)
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout,
		&slog.HandlerOptions{Level: &level}))

	policy, err := config.LoadPolicy(cfg.PolicyFile)
	if err != nil {
		return fmt.Errorf("policy: %w", err)
	}

	serverTLS, err := tlsauth.Server(
		cfg.TLSCertFile, cfg.TLSKeyFile, cfg.ClientCAFile, log,
	)
	if err != nil {
		return fmt.Errorf("server TLS: %w", err)
	}

	valkeyTLS, err := clientTLS(cfg.ValkeyCAFile, cfg.ValkeyAddress)
	if err != nil {
		return err
	}

	state, err := store.New(store.Config{
		Address:     cfg.ValkeyAddress,
		Username:    cfg.ValkeyUsername,
		Password:    cfg.ValkeyPassword,
		TLS:         valkeyTLS,
		Namespace:   "registry",
		LeaseTTL:    cfg.LeaseTTL,
		MaxGap:      cfg.HeartbeatInterval,
		OpTimeout:   cfg.ValkeyTimeout,
		MaxPerOwner: cfg.MaxInstances,
	})
	if err != nil {
		return fmt.Errorf("create registry store: %w", err)
	}
	defer state.Close()

	api := server(cfg.HTTPAddress, otelhttp.NewHandler(
		httpapi.New(httpapi.Options{
			Store:          state,
			Policy:         policy,
			Log:            log,
			LeaseTTL:       cfg.LeaseTTL,
			Heartbeat:      cfg.HeartbeatInterval,
			RequestTimeout: cfg.RequestTimeout,
			RatePerSecond:  cfg.RateLimit,
			RateBurst:      cfg.RateBurst,
		}),
		"registry.api",
	), log)
	api.TLSConfig = serverTLS

	admin := server(cfg.AdminAddress, otelhttp.NewHandler(
		httpapi.Health(state),
		"registry.admin",
	), log)

	apiListener, err := net.Listen("tcp", cfg.HTTPAddress)
	if err != nil {
		return fmt.Errorf("listen API: %w", err)
	}
	defer apiListener.Close()

	adminListener, err := net.Listen("tcp", cfg.AdminAddress)
	if err != nil {
		return fmt.Errorf("listen admin: %w", err)
	}
	defer adminListener.Close()

	tracerProvider, err := telemetry.Init(ctx, log)
	if err != nil {
		return fmt.Errorf("initialize tracing: %w", err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	failed := make(chan error, 3)

	go func() {
		failed <- api.ServeTLS(apiListener, "", "")
	}()

	go func() {
		failed <- admin.Serve(adminListener)
	}()

	swept := make(chan struct{})
	go func() {
		defer close(swept)

		healthy := true
		err := state.Run(runCtx, cfg.SweepInterval,
			func(removed int, sweepErr error) {
				if removed > 0 {
					log.Info("leases expired", "count", removed)
				}

				if healthy != (sweepErr == nil) {
					healthy = sweepErr == nil
					if healthy {
						log.Info("sweeper recovered")
					} else {
						log.Error("sweeper failing", "error", sweepErr)
					}
				}
			},
		)

		if err != nil && !errors.Is(err, context.Canceled) {
			failed <- err
		}
	}()

	log.Info("started",
		"api", cfg.HTTPAddress,
		"admin", cfg.AdminAddress,
		"environment", cfg.Environment,
	)

	var cause error
	select {
	case <-ctx.Done():
	case cause = <-failed:
	}

	log.Info("shutting down")
	cancel()

	shutdown, done := context.WithTimeout(
		context.Background(), 10*time.Second,
	)
	defer done()

	shutdownErr := errors.Join(
		api.Shutdown(shutdown),
		admin.Shutdown(shutdown),
		tracerProvider.Shutdown(shutdown),
	)

	<-swept

	if errors.Is(cause, http.ErrServerClosed) {
		cause = nil
	}

	return errors.Join(cause, shutdownErr)
}

func server(addr string, handler http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

func clientTLS(caFile, address string) (*tls.Config, error) {
	if caFile == "" {
		return nil, nil
	}

	pem, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("read Valkey CA: %w", err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("Valkey CA file holds no certificate")
	}

	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("Valkey address: %w", err)
	}

	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pool,
		ServerName: host,
	}, nil
}
