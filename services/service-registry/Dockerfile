FROM golang:1.27.5-alpine AS builder

WORKDIR /src

COPY services/service-registry/go.mod services/service-registry/go.sum ./
RUN go mod download

COPY services/service-registry/ ./

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w" \
    -o /out/service-registry \
    ./cmd/service-registry

FROM alpine:3.23

RUN apk add --no-cache ca-certificates wget \
    && addgroup -S app \
    && adduser -S -G app app

WORKDIR /app

COPY --from=builder /out/service-registry /app/service-registry
COPY --from=builder /src/config/policy.example.json /app/config/policy.example.json

ENV APP_ENV=production \
    REGISTRY_HTTP_ADDR=0.0.0.0:8443 \
    REGISTRY_ADMIN_ADDR=0.0.0.0:9100 \
    REGISTRY_POLICY_FILE=/app/config/policy.example.json

EXPOSE 8443 9100

USER app

HEALTHCHECK --interval=10s --timeout=3s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:9100/health/live || exit 1

ENTRYPOINT ["/app/service-registry"]
