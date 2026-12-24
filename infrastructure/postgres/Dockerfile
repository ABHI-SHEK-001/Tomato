FROM postgis/postgis:17-3.5

LABEL org.opencontainers.image.title="Tomato Live PostgreSQL"
LABEL org.opencontainers.image.description="PostgreSQL 17 with PostGIS 3.5"

COPY config/postgresql.conf /etc/postgresql/postgresql.conf

CMD ["postgres", "-c", "config_file=/etc/postgresql/postgresql.conf"]