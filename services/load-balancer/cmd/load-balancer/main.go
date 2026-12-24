package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/discovery"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/health"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/observability"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/proxy"
	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/server"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("load balancer stopped", slog.Any("error", err))
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}

	pool := backend.NewPool()

	manager, err := discovery.NewManager(pool, cfg.Discovery.MaxStaleAge)
	if err != nil {
		return err
	}

	discoveryClient, err := discovery.NewClient(cfg.Discovery)
	if err != nil {
		return err
	}
	defer discoveryClient.Close()

	checker, err := health.NewChecker(pool, cfg.Health)
	if err != nil {
		return err
	}

	selector, err := proxy.NewSelector(cfg.Balancer.Algorithm)
	if err != nil {
		return err
	}

	proxyHandler, err := proxy.NewHandler(pool, selector, cfg.Proxy)
	if err != nil {
		return err
	}
	defer proxyHandler.CloseIdleConnections()

	requestMetrics := observability.NewMetrics()
	instrumentedProxy := requestMetrics.Middleware(proxyHandler)

	ready := func() bool {
		return manager.IsFresh(time.Now()) && len(pool.Healthy()) > 0
	}

	httpServer, err := server.New(cfg.Server, instrumentedProxy, ready, logger)
	if err != nil {
		return err
	}

	metricsServer := &http.Server{
		Addr:              cfg.Observability.MetricsListenAddress,
		Handler:           requestMetrics.Handler(pool, manager),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	workerErrors := make(chan error, 2)

	go func() {
		workerErrors <- discoveryClient.Run(
			ctx,
			cfg.Discovery.UpstreamService,
			manager,
		)
	}()

	go func() {
		workerErrors <- checker.Run(ctx)
	}()

	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- httpServer.ListenAndServe()
	}()

	metricsErrors := make(chan error, 1)
	go func() {
		err := metricsServer.ListenAndServe()
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		metricsErrors <- err
	}()

	logger.Info("load balancer started",
		slog.String("listen_address", cfg.Server.ListenAddress),
		slog.String("metrics_address", cfg.Observability.MetricsListenAddress),
		slog.String("upstream_service", cfg.Discovery.UpstreamService),
		slog.String("balancer_algorithm", cfg.Balancer.Algorithm),
	)

	var runErr error

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")

	case err := <-serverErrors:
		if err != nil {
			runErr = err
		} else {
			runErr = errors.New("HTTP server stopped unexpectedly")
		}
		stop()

	case err := <-metricsErrors:
		if err != nil {
			runErr = err
		} else {
			runErr = errors.New("metrics server stopped unexpectedly")
		}
		stop()

	case err := <-workerErrors:
		if ctx.Err() == nil {
			if err != nil {
				runErr = err
			} else {
				runErr = errors.New("background worker stopped unexpectedly")
			}
			stop()
		}
	}

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		httpServer.ShutdownTimeout(),
	)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("HTTP server shutdown failed", slog.Any("error", err))
		runErr = errors.Join(runErr, err)
	}

	if err := metricsServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("metrics server shutdown failed", slog.Any("error", err))
		runErr = errors.Join(runErr, err)
	}

	logger.Info("load balancer stopped")
	return runErr
}
