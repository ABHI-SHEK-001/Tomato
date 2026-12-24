FROM nats:2.11-alpine

LABEL org.opencontainers.image.title="Tomato Live NATS"
LABEL org.opencontainers.image.description="NATS JetStream messaging infrastructure"

COPY nats-server.conf /etc/nats/nats-server.conf

CMD ["nats-server", "-c", "/etc/nats/nats-server.conf"]