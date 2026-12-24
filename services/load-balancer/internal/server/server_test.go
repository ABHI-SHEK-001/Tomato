package server

import (
    "context"
    "io"
    "log/slog"
    "net"
    "net/http"
    "net/http/httptest"
    "strings"
    "testing"
    "time"

    "github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/config"
)

func testServerConfig() config.ServerConfig {
    return config.Default().Server
}

func testLogger() *slog.Logger {
    return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestLivenessEndpoint(t *testing.T) {
    s, err := New(testServerConfig(), http.NotFoundHandler(), func() bool { return true }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    recorder := httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/live", nil))

    if recorder.Code != http.StatusOK {
        t.Fatalf("expected 200, got %d", recorder.Code)
    }
    if !strings.Contains(recorder.Body.String(), "alive") {
        t.Fatalf("unexpected response: %s", recorder.Body.String())
    }
}

func TestReadinessEndpoint(t *testing.T) {
    ready := false
    s, err := New(testServerConfig(), http.NotFoundHandler(), func() bool { return ready }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    recorder := httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
    if recorder.Code != http.StatusServiceUnavailable {
        t.Fatalf("expected 503, got %d", recorder.Code)
    }

    ready = true
    recorder = httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/health/ready", nil))
    if recorder.Code != http.StatusOK {
        t.Fatalf("expected 200, got %d", recorder.Code)
    }
}

func TestRequestIDMiddleware(t *testing.T) {
    s, err := New(testServerConfig(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        if r.Header.Get(RequestIDHeader) != "" {
            t.Error("middleware should not mutate the incoming request")
        }
        w.WriteHeader(http.StatusNoContent)
    }), func() bool { return true }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    recorder := httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))

    id := recorder.Header().Get(RequestIDHeader)
    if !validRequestID(id) {
        t.Fatalf("invalid generated request ID: %q", id)
    }
}

func TestRequestIDPreserved(t *testing.T) {
    s, err := New(testServerConfig(), http.NotFoundHandler(), func() bool { return true }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    req := httptest.NewRequest(http.MethodGet, "/", nil)
    req.Header.Set(RequestIDHeader, "client-request-123")

    recorder := httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, req)

    if got := recorder.Header().Get(RequestIDHeader); got != "client-request-123" {
        t.Fatalf("request ID was not preserved: %q", got)
    }
}

func TestInvalidRequestIDIsReplaced(t *testing.T) {
    s, err := New(testServerConfig(), http.NotFoundHandler(), func() bool { return true }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    req := httptest.NewRequest(http.MethodGet, "/", nil)
    req.Header.Set(RequestIDHeader, "bad id\r\n")

    recorder := httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, req)

    if !validRequestID(recorder.Header().Get(RequestIDHeader)) {
        t.Fatal("invalid request ID was not replaced")
    }
}

func TestProxyHandlerReceivesOtherRoutes(t *testing.T) {
    proxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        w.WriteHeader(http.StatusAccepted)
        _, _ = w.Write([]byte("proxied"))
    })

    s, err := New(testServerConfig(), proxy, func() bool { return true }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    recorder := httptest.NewRecorder()
    s.Handler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/orders", nil))

    if recorder.Code != http.StatusAccepted || recorder.Body.String() != "proxied" {
        t.Fatalf("proxy handler was not called: %d %q", recorder.Code, recorder.Body.String())
    }
}

func TestGracefulShutdown(t *testing.T) {
    s, err := New(testServerConfig(), http.NotFoundHandler(), func() bool { return true }, testLogger())
    if err != nil {
        t.Fatal(err)
    }

    listener, err := net.Listen("tcp", "127.0.0.1:0")
    if err != nil {
        t.Fatal(err)
    }

    serveDone := make(chan error, 1)
    go func() {
        serveDone <- s.Serve(listener)
    }()

    client := &http.Client{Timeout: time.Second}
    var response *http.Response

    for i := 0; i < 20; i++ {
        response, err = client.Get("http://" + listener.Addr().String() + "/health/live")
        if err == nil {
            break
        }
        time.Sleep(10 * time.Millisecond)
    }
    if err != nil {
        t.Fatalf("server did not start: %v", err)
    }
    response.Body.Close()

    ctx, cancel := context.WithTimeout(context.Background(), time.Second)
    defer cancel()

    if err := s.Shutdown(ctx); err != nil {
        t.Fatalf("shutdown failed: %v", err)
    }

    select {
    case err := <-serveDone:
        if err != nil {
            t.Fatalf("serve returned error: %v", err)
        }
    case <-time.After(time.Second):
        t.Fatal("server did not stop")
    }
}

func TestNewRejectsInvalidConfiguration(t *testing.T) {
    cfg := testServerConfig()
    cfg.ReadHeaderTimeout = 0

    if _, err := New(cfg, http.NotFoundHandler(), nil, testLogger()); err == nil {
        t.Fatal("expected invalid configuration error")
    }

    if _, err := New(testServerConfig(), nil, nil, testLogger()); err == nil {
        t.Fatal("expected nil proxy handler error")
    }
}
