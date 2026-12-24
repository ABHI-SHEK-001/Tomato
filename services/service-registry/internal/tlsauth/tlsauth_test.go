package tlsauth

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ABHI-SHEK-001/Tomato/services/service-registry/internal/devpki"
)

func TestReloadKeepsLastGoodConfiguration(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, caFile := filepath.Join(dir, "s.crt"), filepath.Join(dir, "s.key"), filepath.Join(dir, "ca.crt")
	issue := func() {
		ca, err := devpki.NewCA(time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		cert, key, err := ca.Issue(devpki.Leaf{Hosts: []string{"localhost"}, Server: true, NotAfter: time.Now().Add(time.Hour)})
		if err != nil {
			t.Fatal(err)
		}
		for path, data := range map[string][]byte{certFile: cert, keyFile: key, caFile: ca.PEM} {
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	touch := func(offset time.Duration) {
		when := time.Now().Add(offset)
		if err := os.Chtimes(caFile, when, when); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := Server(certFile, keyFile, caFile, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Fatal("missing files must fail at startup")
	}
	issue()
	r := &reloader{files: [3]string{certFile, keyFile, caFile}}
	first, err := r.current()
	if err != nil {
		t.Fatal(err)
	}

	issue()
	touch(time.Minute)
	rotated, err := r.current()
	if err != nil || rotated == first {
		t.Fatalf("rotation not picked up: %v", err)
	}

	if err := os.WriteFile(caFile, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept, err := r.current()
	if err == nil || kept != rotated {
		t.Fatalf("broken update must keep the last configuration: %v", err)
	}
}
