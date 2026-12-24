package discovery

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/ABHI-SHEK-001/Tomato/services/load-balancer/internal/backend"
)

func testClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()

	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	baseURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}

	return &Client{
		baseURL:    baseURL,
		httpClient: server.Client(),
	}
}

func TestFetchReadyAndDrainingInstances(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method: %s", r.Method)
		}
		if r.URL.Path != "/internal/v1/services/api-gateway/instances" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{
            "epoch":"epoch-1",
            "revision":12,
            "instances":[
                {
                    "service_name":"api-gateway",
                    "instance_id":"gateway-1",
                    "host":"127.0.0.1",
                    "port":8081,
                    "status":"ready"
                },
                {
                    "service_name":"api-gateway",
                    "instance_id":"gateway-2",
                    "host":"127.0.0.1",
                    "port":8082,
                    "status":"draining"
                }
            ]
        }`)
	})

	result, err := client.Fetch(context.Background(), "api-gateway")
	if err != nil {
		t.Fatal(err)
	}

	if result.Epoch != "epoch-1" || result.Revision != 12 {
		t.Fatalf("unexpected snapshot metadata: %+v", result)
	}

	if len(result.Backends) != 1 {
		t.Fatalf("expected one ready backend, got %d", len(result.Backends))
	}

	got := result.Backends[0]
	if got.ID != "gateway-1" || got.URL != "http://127.0.0.1:8081" || got.Weight != 1 {
		t.Fatalf("unexpected backend: %+v", got)
	}
}

func TestFetchRejectsInvalidSnapshots(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "missing epoch",
			body: `{"revision":1,"instances":[]}`,
		},
		{
			name: "negative revision",
			body: `{"epoch":"e","revision":-1,"instances":[]}`,
		},
		{
			name: "missing instances",
			body: `{"epoch":"e","revision":1}`,
		},
		{
			name: "unexpected service",
			body: `{"epoch":"e","revision":1,"instances":[{"service_name":"order-service","instance_id":"gateway-1","host":"127.0.0.1","port":8080,"status":"ready"}]}`,
		},
		{
			name: "unknown status",
			body: `{"epoch":"e","revision":1,"instances":[{"service_name":"api-gateway","instance_id":"gateway-1","host":"127.0.0.1","port":8080,"status":"unknown"}]}`,
		},
		{
			name: "invalid port",
			body: `{"epoch":"e","revision":1,"instances":[{"service_name":"api-gateway","instance_id":"gateway-1","host":"127.0.0.1","port":70000,"status":"ready"}]}`,
		},
		{
			name: "duplicate IDs",
			body: `{"epoch":"e","revision":1,"instances":[{"service_name":"api-gateway","instance_id":"gateway-1","host":"127.0.0.1","port":8080,"status":"ready"},{"service_name":"api-gateway","instance_id":"gateway-1","host":"127.0.0.1","port":8081,"status":"ready"}]}`,
		},
		{
			name: "malformed JSON",
			body: `{"epoch":`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, tt.body)
			})

			_, err := client.Fetch(context.Background(), "api-gateway")
			if err == nil {
				t.Fatal("expected snapshot validation error")
			}
		})
	}
}

func TestFetchRegistryError(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "registry unavailable", http.StatusServiceUnavailable)
	})

	_, err := client.Fetch(context.Background(), "api-gateway")
	if err == nil {
		t.Fatal("expected registry error")
	}
}

func TestFetchRejectsInvalidServiceName(t *testing.T) {
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("request should not be sent")
	})

	_, err := client.Fetch(context.Background(), "../api-gateway")
	if err == nil {
		t.Fatal("expected invalid service name error")
	}
}

func TestBackendConfigCompatible(t *testing.T) {
	cfg := backend.BackendConfig{
		ID:     "gateway-1",
		URL:    "http://127.0.0.1:8080",
		Weight: 1,
	}

	if _, err := backend.New(cfg); err != nil {
		t.Fatalf("discovered backend is invalid: %v", err)
	}
}

func TestFetchRejectsUninitializedClient(t *testing.T) {
	var client *Client

	_, err := client.Fetch(context.Background(), "api-gateway")
	if err == nil || errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("expected uninitialized client error, got %v", err)
	}
}
