# TOMATO LIVE — Service Registry

The Service Registry provides authenticated service-instance registration,
lease management, health-aware discovery, and Server-Sent Events (SSE)
for service consumers.

## Architecture

- Go HTTP service using Chi.
- Valkey-backed registry state and atomic Lua operations.
- Mutual TLS (mTLS) for workload identity.
- Policy-based registration and discovery authorization.
- Leases with configurable TTL and heartbeat intervals.
- SSE snapshots with epoch and revision identifiers.
- Prometheus metrics on the admin listener.
- OpenTelemetry tracing with OTLP HTTP export when configured.

## Endpoints

### Workload API — HTTPS, mTLS required

| Method | Endpoint | Purpose |
|---|---|---|
| POST | /internal/v1/instances | Register instance |
| PUT | /internal/v1/instances/{id}/heartbeat | Renew lease |
| DELETE | /internal/v1/instances/{id} | Deregister instance |
| GET | /internal/v1/services/{name}/instances | Discover instances |
| GET | /internal/v1/services/{name}/watch | Watch discovery changes |

### Admin API

| Method | Endpoint | Purpose |
|---|---|---|
| GET | /health/live | Liveness |
| GET | /health/ready | Readiness |
| GET | /metrics | Prometheus metrics |

## Configuration

Required environment variables:

- APP_ENV: development or production.
- REGISTRY_TLS_CERT_FILE: server certificate.
- REGISTRY_TLS_KEY_FILE: server private key.
- REGISTRY_CLIENT_CA_FILE: trusted workload CA.
- REGISTRY_POLICY_FILE: authorization policy JSON.
- VALKEY_ADDR: Valkey address.
- VALKEY_PASSWORD: Valkey password.

Additional variables:

| Variable | Default |
|---|---|
| REGISTRY_HTTP_ADDR | 127.0.0.1:8443 |
| REGISTRY_ADMIN_ADDR | 127.0.0.1:9100 |
| REGISTRY_LEASE_TTL | 30s |
| REGISTRY_HEARTBEAT_INTERVAL | 10s |
| REGISTRY_SWEEP_INTERVAL | 1s |
| REGISTRY_REQUEST_TIMEOUT | 3s |
| REGISTRY_VALKEY_TIMEOUT | 2s |
| REGISTRY_MAX_INSTANCES | 20 |
| REGISTRY_RATE_LIMIT | 20 |
| REGISTRY_RATE_BURST | 40 |
| REGISTRY_LOG_LEVEL | info |

Production additionally requires VALKEY_CA_FILE for Valkey TLS.

## Local development

From the repository root:

    docker compose up -d valkey

From this service directory, configure the required environment variables,
then run:

    go run ./cmd/service-registry

Development certificates can be generated using:

    go run ./cmd/devca

Use the generated certificates and the example policy under config/.

## Docker

Build from the repository root:

    docker build -f services/service-registry/Dockerfile -t tomato-service-registry:local .

Provide certificates, policy, and Valkey credentials at runtime.
Do not bake private keys or credentials into the image.

The admin listener exposes health and metrics endpoints. Restrict its
network access to trusted monitoring and orchestration infrastructure.

## Observability

Prometheus metrics are exposed at /metrics on the admin listener.

Tracing is exported using OTLP HTTP when OTEL_EXPORTER_OTLP_TRACES_ENDPOINT
or OTEL_EXPORTER_OTLP_ENDPOINT is configured. Without an endpoint,
tracing export remains disabled.

## Reliability notes

- Consumers maintain a bounded last-known-good discovery snapshot.
- Expired leases are excluded from discovery.
- Heartbeats cannot recreate missing registrations.
- Registration and lease updates use atomic Valkey scripts.
- Readiness reflects registry availability and warm-up state.
- Liveness is independent of Valkey availability.
