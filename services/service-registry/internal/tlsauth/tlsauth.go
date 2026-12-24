// Package tlsauth configures mutual TLS and reads workload identities.
package tlsauth

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
)

// Server returns a TLS configuration that requires a client certificate signed
// by the CA in caFile. The three files are re-read when they change, so
// certificates can rotate without a restart. A broken update is logged and the
// last good configuration stays in use.
func Server(certFile, keyFile, caFile string, log *slog.Logger) (*tls.Config, error) {
	r := &reloader{files: [3]string{certFile, keyFile, caFile}}
	if _, err := r.current(); err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			cfg, err := r.current()
			if err != nil {
				log.Error("certificate reload failed", "error", err)
			}
			return cfg, nil
		},
	}, nil
}

// Principal returns the single URI SAN of a verified client certificate.
// Whether that identity is permitted to do anything is the policy's decision.
func Principal(state *tls.ConnectionState) (string, error) {
	if state == nil || len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return "", errors.New("no verified client certificate")
	}
	leaf := state.VerifiedChains[0][0]
	if len(leaf.URIs) != 1 {
		return "", errors.New("certificate must carry exactly one URI SAN")
	}
	return leaf.URIs[0].String(), nil
}

type reloader struct {
	files [3]string
	mu    sync.Mutex
	stamp string
	cfg   *tls.Config
}

// current returns the newest usable configuration. On a failed reload it
// returns both the previous configuration and the error.
func (r *reloader) current() (*tls.Config, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	stamp := ""
	for _, file := range r.files {
		info, err := os.Stat(file)
		if err != nil {
			return r.cfg, fmt.Errorf("stat %s: %w", file, err)
		}
		stamp += fmt.Sprintf("%d:%d;", info.ModTime().UnixNano(), info.Size())
	}
	if stamp == r.stamp {
		return r.cfg, nil
	}
	cert, err := tls.LoadX509KeyPair(r.files[0], r.files[1])
	if err != nil {
		return r.cfg, fmt.Errorf("load server certificate: %w", err)
	}
	pem, err := os.ReadFile(r.files[2])
	if err != nil {
		return r.cfg, fmt.Errorf("read client CA: %w", err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return r.cfg, errors.New("client CA file holds no certificate")
	}
	r.cfg, r.stamp = &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    pool,
		NextProtos:   []string{"h2", "http/1.1"},
		// Resumption would skip verification against a rotated CA.
		SessionTicketsDisabled: true,
	}, stamp
	return r.cfg, nil
}
