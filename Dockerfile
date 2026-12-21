# syntax=docker/dockerfile:1
# Pulse - multi-stage image.
# Builder: Go 1.27.5 on Debian bookworm (glibc) with gcc for CGO (mattn/go-sqlite3).
# Runtime: debian:bookworm-slim (glibc + CA certs + curl for health), non-root UID/GID 10001.

# ---------- build stage ----------
FROM golang:1.27.5-bookworm AS build

WORKDIR /src

# CGO is required by mattn/go-sqlite3; gcc and libc6-dev provide the C toolchain and headers.
RUN apt-get update \
 && apt-get install -y --no-install-recommends gcc libc6-dev \
 && rm -rf /var/lib/apt/lists/*

# Download modules in a separate layer so source edits do not re-fetch dependencies.
COPY go.mod go.sum ./
RUN go mod download

# Copy the rest of the build context (see .dockerignore for what is left out).
COPY . .

ARG VERSION=dev
ENV CGO_ENABLED=1 \
    GOOS=linux \
    GOARCH=amd64
RUN go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/pulse ./cmd/pulse

# ---------- runtime stage ----------
FROM debian:bookworm-slim

# ca-certificates: TLS calls to monitored HTTPS endpoints.
# curl: container healthcheck against /healthz.
# apt-get upgrade pulls in current Debian bookworm security fixes at build time, so the
# published slim tag's pending patches do not ship in the runtime layer.
RUN apt-get update \
 && apt-get upgrade -y --no-install-recommends \
 && apt-get install -y --no-install-recommends ca-certificates curl \
 && rm -rf /var/lib/apt/lists/* \
 && groupadd --system --gid 10001 pulse \
 && useradd --system --uid 10001 --gid 10001 --home-dir /app --no-create-home --shell /usr/sbin/nologin pulse \
 && mkdir -p /app /data \
 && chown pulse:pulse /app /data \
 && chmod 0755 /app /data

COPY --from=build /out/pulse /usr/local/bin/pulse

USER pulse
WORKDIR /app

# Safe defaults for a container: /data is the persistent volume.
# Demo seeding stays off unless a caller explicitly enables it (compose does locally).
ENV PULSE_ADDR=:8080 \
    PULSE_DB_PATH=/data/pulse.db \
    PULSE_SEED_DEMO=false \
    PULSE_LOG_LEVEL=info \
    PULSE_CHECK_TIMEOUT=5s \
    PULSE_DEFAULT_INTERVAL=30s \
    PULSE_MIN_INTERVAL=5s \
    PULSE_MAX_INTERVAL=24h \
    PULSE_SHUTDOWN_TIMEOUT=15s

EXPOSE 8080

HEALTHCHECK --interval=15s --timeout=3s --start-period=10s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/healthz >/dev/null || exit 1

ENTRYPOINT ["/usr/local/bin/pulse"]
