FROM golang:1.27.5-alpine AS builder

WORKDIR /src
RUN apk add --no-cache git ca-certificates

COPY . .
RUN go build -trimpath -ldflags="-s -w" \
    -o /out/load-balancer \
    ./services/load-balancer/cmd/load-balancer

FROM alpine:3.22

RUN apk add --no-cache ca-certificates \
    && addgroup -S tomato \
    && adduser -S -G tomato tomato

COPY --from=builder /out/load-balancer /usr/local/bin/load-balancer

USER tomato
EXPOSE 8080 9090

ENTRYPOINT ["/usr/local/bin/load-balancer"]
