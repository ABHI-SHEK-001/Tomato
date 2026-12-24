package httpapi

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/config"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/devpki"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/store"
	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/tlsauth"
)

const (
	orders   = "spiffe://tomato.local/order-service"
	gateway  = "spiffe://tomato.local/api-gateway"
	stranger = "spiffe://tomato.local/stranger"
	instance = "3f2b8c1a-9d4e-4f6a-8b2c-1a2b3c4d5e6f"
	valid    = `{"service_name":"order-service","instance_id":"` + instance + `",` +
		`"host":"127.0.0.1","port":8443,"version":"1.0.0","zone":"zone-a","capabilities":["http"]}`
)

type harness struct {
	t      *testing.T
	ca     *devpki.CA
	server *httptest.Server
	store  *store.Store
}

func write(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// newHarness serves the real API over real mTLS.
func newHarness(t *testing.T, cfg store.Config, rate int) *harness {
	t.Helper()
	ca, err := devpki.NewCA(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	cert, key, err := ca.Issue(devpki.Leaf{Hosts: []string{"127.0.0.1"}, Server: true, NotAfter: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	tlsConfig, err := tlsauth.Server(
		write(t, filepath.Join(dir, "server.crt"), cert),
		write(t, filepath.Join(dir, "server.key"), key),
		write(t, filepath.Join(dir, "ca.crt"), ca.PEM), log)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := config.LoadPolicy("../../config/policy.example.json")
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	server := httptest.NewUnstartedServer(New(Options{
		Store: s, Policy: policy, Log: log,
		LeaseTTL: cfg.LeaseTTL, Heartbeat: cfg.MaxGap, RequestTimeout: 3 * time.Second,
		RatePerSecond: float64(rate), RateBurst: rate,
	}))
	// Assign the listener directly: StartTLS would add httptest's own certificate.
	server.Listener = tls.NewListener(server.Listener, tlsConfig)
	server.Config.ErrorLog = slog.NewLogLogger(log.Handler(), slog.LevelWarn)
	server.Start()
	t.Cleanup(server.Close)
	return &harness{t: t, ca: ca, server: server, store: s}
}

// client trusts the harness CA and presents the given certificate, if any.
func (h *harness) client(signer *devpki.CA, leaf *devpki.Leaf) *http.Client {
	h.t.Helper()
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(h.ca.PEM)
	cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS13}
	if leaf != nil {
		certPEM, keyPEM, err := signer.Issue(*leaf)
		if err != nil {
			h.t.Fatal(err)
		}
		cert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			h.t.Fatal(err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	transport := &http.Transport{TLSClientConfig: cfg}
	h.t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func (h *harness) as(uri string) *http.Client {
	return h.client(h.ca, &devpki.Leaf{URIs: []string{uri}, NotAfter: time.Now().Add(time.Hour)})
}

func (h *harness) do(c *http.Client, method, path, body string, header ...string) (int, map[string]any) {
	h.t.Helper()
	url := "https://" + h.server.Listener.Addr().String() + path
	req, err := http.NewRequest(method, url, bytes.NewBufferString(body))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	if res.StatusCode != http.StatusNoContent {
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			h.t.Fatal(err)
		}
	}
	return res.StatusCode, out
}

func (h *harness) want(status int, c *http.Client, method, path, body string, header ...string) map[string]any {
	h.t.Helper()
	got, out := h.do(c, method, path, body, header...)
	if got != status {
		h.t.Fatalf("%s %s: status %d, want %d: %v", method, path, got, status, out)
	}
	return out
}

func offline() store.Config {
	return store.Config{
		Address: "127.0.0.1:1", Namespace: "api-unit", LeaseTTL: 30 * time.Second, MaxGap: 10 * time.Second,
		OpTimeout: 500 * time.Millisecond, MaxPerOwner: 5,
	}
}

func TestClientCertificateIsRequired(t *testing.T) {
	h := newHarness(t, offline(), 100)
	otherCA, err := devpki.NewCA(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(time.Hour)
	tests := map[string]*http.Client{
		"no certificate": h.client(h.ca, nil),
		"unknown CA":     h.client(otherCA, &devpki.Leaf{URIs: []string{orders}, NotAfter: soon}),
		"expired":        h.client(h.ca, &devpki.Leaf{URIs: []string{orders}, NotAfter: time.Now().Add(-time.Minute)}),
		"server usage":   h.client(h.ca, &devpki.Leaf{URIs: []string{orders}, Server: true, NotAfter: soon}),
	}
	for name, client := range tests {
		t.Run(name, func(t *testing.T) {
			res, err := client.Get("https://" + h.server.Listener.Addr().String() + "/internal/v1/services/order-service/instances")
			if err == nil {
				res.Body.Close()
				t.Fatalf("handshake succeeded with status %d", res.StatusCode)
			}
		})
	}
}

func TestAuthorizationAndLimits(t *testing.T) {
	h := newHarness(t, offline(), 100)
	const create = "/internal/v1/instances"
	noURI := h.client(h.ca, &devpki.Leaf{NotAfter: time.Now().Add(time.Hour)})
	h.want(401, noURI, "POST", create, valid)
	twoURIs := h.client(h.ca, &devpki.Leaf{URIs: []string{orders, gateway}, NotAfter: time.Now().Add(time.Hour)})
	h.want(401, twoURIs, "POST", create, valid)
	h.want(403, h.as(stranger), "POST", create, valid)

	o, g := h.as(orders), h.as(gateway)
	h.want(403, g, "POST", create, valid)
	h.want(403, g, "DELETE", create+"/"+instance, "")
	h.want(403, o, "GET", "/internal/v1/services/order-service/instances", "")
	h.want(403, o, "POST", create, strings.Replace(valid, `"order-service"`, `"payment-service"`, 1))
	h.want(403, o, "POST", create, strings.Replace(valid, `"127.0.0.1"`, `"10.9.9.9"`, 1))
	h.want(403, o, "POST", create, strings.Replace(valid, `8443`, `22`, 1))
	h.want(400, o, "POST", create, strings.Replace(valid, `"127.0.0.1"`, `"http://x"`, 1))
	h.want(400, o, "POST", create, strings.Replace(valid, `"zone"`, `"region"`, 1))
	h.want(400, o, "POST", create, valid+"{}")
	h.want(415, o, "POST", create, valid, "Content-Type", "text/plain")
	h.want(413, o, "POST", create, `{"version":"`+strings.Repeat("a", maxBodyBytes)+`"}`)
	h.want(404, o, "GET", "/nothing", "")

	out := h.want(503, o, "POST", create, valid, "X-Request-ID", "trace-1")
	if e := out["error"].(map[string]any); e["code"] != "unavailable" || e["request_id"] != "trace-1" {
		t.Fatalf("unexpected error body: %v", out)
	}
}

func TestThrottling(t *testing.T) {
	h := newHarness(t, offline(), 1)
	c := h.as(gateway)
	h.want(404, c, "GET", "/nothing", "")
	h.want(429, c, "GET", "/nothing", "")
}

func TestLimiterRefills(t *testing.T) {
	now := time.Unix(0, 0)
	l := newLimiter(2, 2, func() time.Time { return now })
	if !l.allow("a") || !l.allow("a") || l.allow("a") || !l.allow("b") {
		t.Fatal("burst not enforced per identity")
	}
	now = now.Add(500 * time.Millisecond)
	if !l.allow("a") || l.allow("a") {
		t.Fatal("expected exactly one refilled token")
	}
}

func TestHealthDuringOutage(t *testing.T) {
	s, err := store.New(offline())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for path, want := range map[string]int{"/health/live": 200, "/health/ready": 503} {
		rec := httptest.NewRecorder()
		Health(s).ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
}
