# syntax=docker/dockerfile:1

FROM golang:1.27-alpine AS build

WORKDIR /src

# Cache module downloads separately from the source.
COPY server/go.mod server/go.sum ./
RUN go mod download

COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/reelay ./cmd/reelay

FROM alpine:3.22

ARG UID=1000
ARG GID=1000
ARG INSTALL_FFMPEG=true

RUN apk add --no-cache ca-certificates \
    && if [ "$INSTALL_FFMPEG" = "true" ]; then apk add --no-cache ffmpeg; fi \
    && addgroup -g "$GID" reelay \
    && adduser -S -D -H -h /var/lib/reelay -s /sbin/nologin -G reelay -u "$UID" reelay \
    && mkdir -p /var/lib/reelay \
    && chown reelay:reelay /var/lib/reelay

COPY --from=build /out/reelay /usr/local/bin/reelay

# Containerized Reelay must listen beyond loopback so Docker can publish it
# to a tunnel or reverse proxy on the host or another container.
ENV REELAY_LISTEN_ADDR=0.0.0.0:8080 \
    REELAY_ALLOW_NON_LOOPBACK=true \
    REELAY_DB_PATH=/var/lib/reelay/reelay.db

LABEL org.opencontainers.image.title="Reelay" \
      org.opencontainers.image.description="Self-hosted photo and video backup server" \
      org.opencontainers.image.source="https://github.com/x1xo/reelay"

VOLUME ["/var/lib/reelay"]
EXPOSE 8080
USER reelay:reelay

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -q -O /dev/null http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/usr/local/bin/reelay"]
CMD ["serve"]
