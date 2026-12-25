//go:build integration

package httpapi

import (
	"bufio"
	"context"
	"crypto/rand"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/valkey-io/valkey-go"
)

func TestLifecycleOverMTLS(t *testing.T) {
	cfg := offline()
	cfg.Address = os.Getenv("TOMATO_TEST_VALKEY_ADDR")
	cfg.Password = os.Getenv("TOMATO_TEST_VALKEY_PASSWORD")
	if cfg.Address == "" {
		t.Fatal("TOMATO_TEST_VALKEY_ADDR is not set")
	}
	cfg.Namespace = "test:api:" + strings.ToLower(rand.Text())
	cfg.MaxPerOwner = 1

	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress: []string{cfg.Address}, Password: cfg.Password, DisableCache: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() {
		keys, err := client.Do(ctx, client.B().Keys().Pattern("{"+cfg.Namespace+"}:*").Build()).AsStrSlice()
		if err != nil {
			t.Error(err)
		}
		for _, key := range keys {
			client.Do(ctx, client.B().Del().Key(key).Build())
		}
		client.Close()
	})

	h := newHarness(t, cfg, 100)
	o, g := h.as(orders), h.as(gateway)
	const (
		create = "/internal/v1/instances"
		item   = create + "/" + instance
		list   = "/internal/v1/services/order-service/instances"
	)

	// A new namespace accepts registrations but does not answer discovery yet.
	h.want(503, g, "GET", list, "")
	lease := h.want(201, o, "POST", create, valid)["lease_id"].(string)
	if again := h.want(200, o, "POST", create, valid)["lease_id"]; again != lease {
		t.Fatal("retry changed the lease")
	}
	if err := client.Do(ctx, client.B().Set().Key("{"+cfg.Namespace+"}:warm").Value("0").Build()).Error(); err != nil {
		t.Fatal(err)
	}

	snapshot := h.want(200, g, "GET", list, "")
	if len(snapshot["instances"].([]any)) != 1 || snapshot["epoch"] == "" {
		t.Fatalf("unexpected snapshot: %v", snapshot)
	}
	for _, secret := range []string{"lease_id", "owner"} {
		if _, found := snapshot["instances"].([]any)[0].(map[string]any)[secret]; found {
			t.Fatalf("snapshot exposes %s", secret)
		}
	}

	other := strings.Replace(valid, instance, "11111111-2222-3333-4444-555555555555", 1)
	h.want(409, o, "POST", create, other) // instance limit
	h.want(409, o, "POST", create, strings.Replace(valid, "1.0.0", "2.0.0", 1))

	beat := func(id, status string) string { return `{"lease_id":"` + id + `","status":"` + status + `"}` }
	h.want(200, o, "PUT", item+"/heartbeat", beat(lease, "ready"))
	h.want(404, o, "PUT", item+"/heartbeat", beat(strings.Repeat("0", 32), "ready"))
	h.want(400, o, "PUT", item+"/heartbeat", beat(lease, "asleep"))
	h.want(200, o, "PUT", item+"/heartbeat", beat(lease, "draining"))
	h.want(409, o, "PUT", item+"/heartbeat", beat(lease, "ready"))

	h.want(400, o, "DELETE", item, "")
	h.want(204, o, "DELETE", item, "", leaseIDHeader, lease)
	h.want(204, o, "DELETE", item, "", leaseIDHeader, lease)
	h.want(404, o, "PUT", item+"/heartbeat", beat(lease, "ready"))
	if left := h.want(200, g, "GET", list, "")["instances"].([]any); len(left) != 0 {
		t.Fatalf("instances remain: %v", left)
	}
}

// readSSEBlock reads one complete SSE event.
func readSSEBlock(r *bufio.Reader) (string, error) {
	var event strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return event.String(), err
		}
		event.WriteString(line)
		if line == "\n" || line == "\r\n" {
			return event.String(), nil
		}
	}
}

func TestWatchStreamsRevisionUpdatesOverMTLS(t *testing.T) {
	cfg := offline()
	cfg.Address = os.Getenv("TOMATO_TEST_VALKEY_ADDR")
	cfg.Password = os.Getenv("TOMATO_TEST_VALKEY_PASSWORD")
	if cfg.Address == "" {
		t.Fatal("TOMATO_TEST_VALKEY_ADDR is not set")
	}
	cfg.Namespace = "test:watch:" + strings.ToLower(rand.Text())
	cfg.MaxPerOwner = 5

	client, err := valkey.NewClient(valkey.ClientOption{
		InitAddress:  []string{cfg.Address},
		Password:     cfg.Password,
		DisableCache: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	t.Cleanup(func() {
		keys, err := client.Do(ctx,
			client.B().Keys().Pattern("{"+cfg.Namespace+"}:*").Build(),
		).AsStrSlice()
		if err != nil {
			t.Error(err)
		}
		for _, key := range keys {
			client.Do(ctx, client.B().Del().Key(key).Build())
		}
		client.Close()
	})

	h := newHarness(t, cfg, 100)
	ordersClient := h.as(orders)
	gatewayClient := h.as(gateway)

	const (
		create = "/internal/v1/instances"
		watch  = "/internal/v1/services/order-service/watch"
	)

	// Register the first instance and finish registry warm-up.
	h.want(201, ordersClient, "POST", create, valid)

	if err := client.Do(ctx,
		client.B().Set().Key("{"+cfg.Namespace+"}:warm").Value("0").Build(),
	).Error(); err != nil {
		t.Fatal(err)
	}

	// The order-service identity cannot read its own discovery endpoint.
	h.want(403, ordersClient, "GET", watch, "")

	req, err := http.NewRequest("GET",
		"https://"+h.server.Listener.Addr().String()+watch, nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := gatewayClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("watch status = %d, want 200", res.StatusCode)
	}
	if got := res.Header.Get("Content-Type"); !strings.HasPrefix(got, "text/event-stream") {
		t.Fatalf("content type = %q, want text/event-stream", got)
	}

	reader := bufio.NewReader(res.Body)
	first, err := readSSEBlock(reader)
	if err != nil {
		t.Fatalf("read initial snapshot: %v", err)
	}
	if !strings.Contains(first, "event: snapshot") ||
		!strings.Contains(first, `"revision":`) {
		t.Fatalf("unexpected initial event: %s", first)
	}

	// Register a second instance. The watcher must publish a newer snapshot.
	second := strings.Replace(
		valid,
		instance,
		"11111111-2222-3333-4444-555555555555",
		1,
	)
	h.want(201, ordersClient, "POST", create, second)

	next, err := readSSEBlock(reader)
	if err != nil {
		t.Fatalf("read updated snapshot: %v", err)
	}
	if !strings.Contains(next, "event: snapshot") {
		t.Fatalf("unexpected update event: %s", next)
	}
	if first == next {
		t.Fatal("watcher returned the same snapshot after registry revision changed")
	}
	if !strings.Contains(next, "11111111-2222-3333-4444-555555555555") {
		t.Fatalf("updated snapshot does not contain second instance: %s", next)
	}
}
