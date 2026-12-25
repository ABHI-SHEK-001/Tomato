package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestWatchParsesCRLFSnapshot(t *testing.T) {
	payload := `{"epoch":"epoch-1","revision":7,"instances":[{"service_name":"order-service","instance_id":"instance-1","host":"127.0.0.1","port":8080,"status":"ready"}]}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "id: epoch-1:7\r\nevent: snapshot\r\ndata: %s\r\n\r\n", payload)
	}))
	defer server.Close()

	client, err := New(Config{
		BaseURL:    server.URL,
		Service:    "order-service",
		HTTPClient: server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	err = client.watch(context.Background())
	if err == nil {
		t.Fatal("expected stream-closed error")
	}

	snapshot, err := client.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.Epoch != "epoch-1" || snapshot.Revision != 7 {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	if len(snapshot.Instances) != 1 {
		t.Fatalf("expected one instance, got %d", len(snapshot.Instances))
	}
}

func TestSnapshotExpiresAndKeepaliveRefreshes(t *testing.T) {
	client, err := New(Config{
		BaseURL: "http://localhost",
		Service: "order-service",
		MaxAge:  50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	client.update(Snapshot{
		Epoch:    "epoch-1",
		Revision: 1,
	})

	time.Sleep(70 * time.Millisecond)

	if _, err := client.Snapshot(); !errors.Is(err, ErrStale) {
		t.Fatalf("expected ErrStale, got %v", err)
	}

	client.touch()

	if _, err := client.Snapshot(); err != nil {
		t.Fatalf("snapshot should be fresh after keepalive: %v", err)
	}
}

func TestParseRevision(t *testing.T) {
	epoch, revision, err := ParseRevision("epoch-123:42")
	if err != nil {
		t.Fatal(err)
	}
	if epoch != "epoch-123" || revision != 42 {
		t.Fatalf("unexpected result: %q %d", epoch, revision)
	}

	for _, input := range []string{"", "epoch", ":1", "epoch:-1", "epoch:x"} {
		if _, _, err := ParseRevision(input); err == nil {
			t.Errorf("expected error for %q", input)
		}
	}
}

func TestSnapshotReturnsIndependentCopy(t *testing.T) {
	client, err := New(Config{
		BaseURL: "http://localhost",
		Service: "order-service",
	})
	if err != nil {
		t.Fatal(err)
	}

	client.update(Snapshot{
		Epoch: "epoch-1",
		Instances: []Instance{{
			ServiceName:  "order-service",
			Capabilities: []string{"dispatch"},
		}},
	})

	snapshot, err := client.Snapshot()
	if err != nil {
		t.Fatal(err)
	}

	snapshot.Instances[0].Capabilities[0] = "modified"

	original, err := client.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if original.Instances[0].Capabilities[0] != "dispatch" {
		t.Fatal("snapshot mutation leaked into client state")
	}
}
