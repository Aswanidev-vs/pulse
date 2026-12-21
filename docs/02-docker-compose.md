# Docker and Docker Compose guide

This guide builds the Pulse container image and runs the complete local observability stack — **Pulse + Prometheus + Grafana** — with Docker Compose. Everything is bound to `127.0.0.1`, and nothing here needs an AWS account. Commands run from the project root (`pulse/`) in bash/Git Bash; PowerShell equivalents are given where syntax differs.

## What you will learn

How the multi-stage `Dockerfile` compiles CGO/SQLite and why the runtime is `debian:bookworm-slim` · what each Compose service, port, volume and healthcheck does · configuring `.env` and resolving port conflicts (port 3000 was occupied on the machine this project was verified on) · starting the stack, confirming all three services are healthy, and watching data fill over 15 minutes · proving SQLite survives restarts, inspecting volumes, version stamping with `PULSE_VERSION`, every-day commands, cleanup and troubleshooting.

## Prerequisites

| Requirement | Notes |
| --- | --- |
| Docker Desktop (Windows/macOS) or Docker Engine + Compose v2 plugin (Linux) | Compose v2 is the `docker compose` subcommand, not the old `docker-compose` binary |
| Ports `8080`, `9090`, `3000` free on `127.0.0.1` — or overridden in `.env` | See [Handle port conflicts](#2-handle-port-conflicts) |
| Internet access | Pull images (`golang:1.27.5-bookworm`, `debian:bookworm-slim`, `prom/prometheus:v3.17.0`, `grafana/grafana:13.3.3`), Go modules, and checks to `httpbin.org` |
| No AWS account or credentials | The entire stack runs locally |

Confirm Docker and Compose are installed and the daemon is running:

```bash
docker --version
docker compose version
docker info --format '{{.ServerVersion}}'
```

**Checkpoint:** the first two print versions and `docker info` prints a server version. If `docker info` fails with `Cannot connect to the Docker daemon`, start Docker Desktop or run `sudo systemctl start docker`.

## Files used

| File | Role |
| --- | --- |
| `Dockerfile` | Multi-stage build: Go 1.27.5 + GCC builder → slim non-root runtime |
| `.dockerignore` | Keeps `.git`, `.env*`, `data/`, `bin/`, `terraform/`, `deploy/`, `docs/` and other non-build files out of the build context |
| `docker-compose.yml` | Project `pulse` with services `pulse`, `prometheus`, `grafana` and three named volumes |
| `.env.example` | Template for `.env` (copy it; `.env` is git-ignored and excluded from the image) |
| `deploy/prometheus/prometheus.yml` | Scrapes `pulse:8080/metrics` every 5 s |
| `deploy/grafana/provisioning/` | Read-only data source (`http://prometheus:9090`, UID `pulse-prometheus`) and dashboard provider (folder **Pulse**) |
| `deploy/grafana/dashboards/pulse.json` | Provisioned dashboard **Pulse / HTTP uptime and API** |

## How the Dockerfile builds CGO/SQLite correctly

Pulse's SQLite driver (`mattn/go-sqlite3`) compiles C code, so the image has two stages.

- **Stage 1 — `golang:1.27.5-bookworm AS build`:** installs `gcc` and `libc6-dev`; copies `go.mod`/`go.sum` first and runs `go mod download` so source edits do not re-fetch modules; copies the build context (filtered by `.dockerignore`); takes `ARG VERSION=dev`; sets `CGO_ENABLED=1`, `GOOS=linux`, `GOARCH=amd64`; runs `go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/pulse ./cmd/pulse` (dashboard and migrations embedded).
- **Stage 2 — `debian:bookworm-slim`:** `apt-get update && apt-get upgrade` (current bookworm security fixes at build time), then installs `ca-certificates` (HTTPS checks) and `curl` (healthcheck); creates system user/group `pulse` with **UID/GID 10001** (`nologin`), `/app` and `/data` owned by `pulse`; copies the binary to `/usr/local/bin/pulse`; sets `USER pulse`, `WORKDIR /app`.
- **Image environment defaults:** `PULSE_ADDR=:8080`, `PULSE_DB_PATH=/data/pulse.db`, `PULSE_SEED_DEMO=false`, `PULSE_LOG_LEVEL=info`, `PULSE_CHECK_TIMEOUT=5s`, `PULSE_DEFAULT_INTERVAL=30s`, `PULSE_MIN_INTERVAL=5s`, `PULSE_MAX_INTERVAL=24h`, `PULSE_SHUTDOWN_TIMEOUT=15s`. Seeding defaults to **false** in the image; Compose overrides it to `true` locally and AWS keeps it `false`.
- **Process contract:** `EXPOSE 8080`, `HEALTHCHECK` `curl -fsS http://127.0.0.1:8080/healthz` (every 15 s, timeout 3 s, 3 retries, start period 10 s), `ENTRYPOINT ["/usr/local/bin/pulse"]` (PID 1 receives `SIGTERM` for graceful shutdown).

**Why `debian:bookworm-slim`?** Builder and runtime share Debian bookworm's glibc, so the CGO binary runs reliably — `scratch` or Alpine/musl would not match. The slim runtime carries only CA certificates, `curl` and the binary, runs non-root and keeps the attack surface small (Trivy `aquasec/trivy:0.77.0` reported 0 HIGH/CRITICAL findings on the final image).

**Architecture limitation.** The build hard-codes `GOARCH=amd64`, so the image is `linux/amd64` only — there is no multi-arch image. On ARM hosts (for example Apple Silicon), run with `DOCKER_DEFAULT_PLATFORM=linux/amd64` (Docker Desktop emulates), or edit the Dockerfile to `GOARCH=arm64` and rebuild for yourself.

## What Compose starts

Project name is `pulse` (top-level `name:`), so networks and volumes are prefixed `pulse_`. Every published port is bound to `127.0.0.1`.

| Service | Image / build | Host port | Volumes | Healthcheck | Notes |
| --- | --- | --- | --- | --- | --- |
| `pulse` | builds `.` → `pulse:local` (arg `VERSION=${PULSE_VERSION:-dev}`) | `127.0.0.1:${PULSE_PORT:-8080}:8080` | `pulse-data:/data` | `curl -fsS http://127.0.0.1:8080/healthz`; 15 s / 3 s / 3 retries / 10 s start period | Env: `PULSE_ADDR=:8080`, `PULSE_DB_PATH=/data/pulse.db`, `PULSE_SEED_DEMO=${PULSE_SEED_DEMO:-true}`, `PULSE_LOG_LEVEL=${PULSE_LOG_LEVEL:-info}`, timeouts/intervals fixed (`5s`, `30s`, `5s`, `24h`, `15s`); `restart: unless-stopped`; `stop_grace_period: 20s` |
| `prometheus` | `prom/prometheus:v3.17.0` | `127.0.0.1:${PROMETHEUS_PORT:-9090}:9090` | `prometheus-data:/prometheus`; `./deploy/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml:ro` | `wget -q --spider http://127.0.0.1:9090/-/healthy`; 15 s / 5 s / 5 retries / 10 s start period | Flags `--config.file`, `--storage.tsdb.path=/prometheus`, `--web.enable-lifecycle`; the BusyBox image ships `wget`, not `curl` |
| `grafana` | `grafana/grafana:13.3.3` | `127.0.0.1:${GRAFANA_PORT:-3000}:3000` | `grafana-data:/var/lib/grafana`; provisioning + dashboards mounted read-only | `wget -q --spider http://127.0.0.1:3000/api/health`; 15 s / 5 s / **8 retries / 120 s start period** | Waits for `prometheus` healthy; admin user/password from env; sign-up and anonymous access disabled; default home dashboard `/var/lib/grafana/dashboards/pulse.json` |

**Named volumes** (outside the container lifecycle): `pulse-data` → Docker volume `pulse_pulse-data` (holds `/data`: `pulse.db` + WAL/SHM); `prometheus-data` → `pulse_prometheus-data` (TSDB samples); `grafana-data` → `pulse_grafana-data` (Grafana DB, preferences and the admin password created on first start).

**`.env` variables** (copy `.env.example` → `.env`):

| Variable | Default | Effect |
| --- | --- | --- |
| `PULSE_PORT` | `8080` | Host loopback port for Pulse |
| `PULSE_VERSION` | `dev` | Build arg stamped into the binary; reported by `/healthz` and startup logs. Changing it needs a rebuild |
| `PULSE_SEED_DEMO` | `true` | Seeds the three httpbin.org demo monitors once per fresh database |
| `PULSE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` (recreate `pulse` after changing: `docker compose up -d pulse`) |
| `PROMETHEUS_PORT` | `9090` | Host loopback port for Prometheus |
| `GRAFANA_PORT` | `3000` | Host loopback port for Grafana |
| `GRAFANA_ADMIN_USER` | `admin` | Grafana admin user — applied only when `grafana-data` is first created |
| `GRAFANA_ADMIN_PASSWORD` | `pulse-local-admin` | Local development default only — change it in `.env`; applied only when `grafana-data` is first created |

## Step-by-step: run the stack

### 1. Create `.env` and change the Grafana password

```bash
cp .env.example .env
# edit .env: set a non-default GRAFANA_ADMIN_PASSWORD before sharing your screen
```

PowerShell: `Copy-Item .env.example .env`, then edit `.env` in your editor. `.env` is read by Docker Compose for variable substitution and as `GF_SECURITY_ADMIN_*`; it is not baked into the image. `pulse-local-admin` is only a convenience default — change it.

### 2. Handle port conflicts

If anything already listens on `8080` (Pulse / `PULSE_PORT`), `9090` (Prometheus / `PROMETHEUS_PORT`) or `3000` (Grafana / `GRAFANA_PORT`), change the variable in `.env` — or pass it for one command (shell env wins over `.env`):

```bash
GRAFANA_PORT=13001 docker compose up -d --build          # bash one-off override
# PowerShell: $env:GRAFANA_PORT = "13001"; docker compose up -d --build
```

On the machine this project was verified on, port **3000 was already occupied**, so the stack was tested with `GRAFANA_PORT=13001` (or `3001`). If you override a port, use your value (for example `http://localhost:13001`) everywhere below instead of `3000`. To find what holds a port: Windows `netstat -ano | findstr :3000` or `Get-NetTCPConnection -LocalPort 3000`; macOS/Linux `lsof -i :3000`.

### 3. Build and start

`docker compose up -d --build` builds the image, starts all three services detached and waits for dependencies. The first build installs builder packages and compiles CGO SQLite, so it can take a few minutes; later builds reuse cached layers. For logs streamed in the terminal use foreground mode instead: `docker compose up --build` (stop with `Ctrl+C`; add `-d` to detach). Running without a `.env` file also works — Compose falls back to the defaults in the tables above.

### 4. Wait for health

Run `docker compose ps`. Once everything is up (ports reflect your `.env`) the three rows look like:

```text
pulse-grafana-1      grafana/grafana:13.3.3   Up ... (healthy)   127.0.0.1:3000->3000/tcp
pulse-prometheus-1   prom/prometheus:v3.17.0  Up ... (healthy)   127.0.0.1:9090->9090/tcp
pulse-pulse-1        pulse:local              Up ... (healthy)   127.0.0.1:8080->8080/tcp
```

Pulse and Prometheus usually become healthy within seconds. **Grafana can show `(health: starting)` for up to ~2 minutes on first start** while it runs database migrations; its healthcheck deliberately allows a 120 s start period and 8 retries. Re-run `docker compose ps` until all three say `(healthy)`.

### 5. Follow logs (optional)

`docker compose logs -f pulse` streams Pulse's JSON logs (`Ctrl+C` stops following; containers keep running). `docker compose logs -f grafana` shows Grafana startup (look for `HTTP Server Listen`); `docker compose logs --tail=50` shows all services.

### 6. Open the services

| Service | URL | Credentials |
| --- | --- | --- |
| Pulse dashboard | <http://localhost:8080> | none (no authentication — keep it local) |
| Prometheus | <http://localhost:9090> | none (bound to `127.0.0.1` only) |
| Grafana | <http://localhost:3000> (or `GRAFANA_PORT`) | `GRAFANA_ADMIN_USER` / `GRAFANA_ADMIN_PASSWORD` from `.env` |

### 7. Checkpoint — verify the stack

```bash
curl -s http://localhost:8080/healthz
curl -s 'http://localhost:9090/api/v1/query?query=up'
curl -s http://localhost:3000/api/health
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:3000/api/search    # 401 without login
```

Expected: `/healthz` returns `"status":"ok"` with `"version"` matching `PULSE_VERSION`; the Prometheus query contains `"job":"pulse"` with value `"1"` (target UP — wait 5–10 s after startup); Grafana health returns `"database":"ok"`; anonymous Grafana API access returns **401** because anonymous access is disabled. In Grafana, log in and open the **Pulse** folder (or the default home dashboard) → **Pulse / HTTP uptime and API**; the data source is already healthy and provisioned.

### 8. The first 15 minutes of data

On a fresh `pulse-data` volume with `PULSE_SEED_DEMO=true`, Pulse inserts three real httpbin.org monitors once: **HTTPBin status 200** (`https://httpbin.org/status/200`, every 15 s), **HTTPBin status 503** (`https://httpbin.org/status/503`, every 20 s, intentionally DOWN) and **HTTPBin delay 1s** (`https://httpbin.org/delay/1`, every 20 s). No history is faked: the rhythm strips start empty, the rightmost buckets fill immediately, and all 30 half-minute buckets are full after about **15 minutes** of runtime (verified). Demo monitors are seeded only once per database (`meta.demo_seeded`); deleting them does not bring them back — remove the `pulse-data` volume to re-seed.

## Verify SQLite persistence

The SQLite file lives at `/data/pulse.db` inside the container on the named volume `pulse-data`. Restarts and recreations keep the volume; only removing it deletes the data.

1. **Add a monitor** — in the dashboard (**Add endpoint** → `Persistence check` → `https://example.com/` → `30` s) or with `curl`:

   ```bash
   ID=$(curl -s -X POST http://localhost:8080/api/monitors -H 'Content-Type: application/json' \
     -d '{"name":"Persistence check","url":"https://example.com/","interval_seconds":30}' \
     | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
   echo "$ID"
   ```

2. **Wait for a check** (the engine triggers one immediately on create). After a few seconds confirm the monitor is `up` with at least one check:

   ```bash
   curl -s "http://localhost:8080/api/monitors/$ID" | grep -Eo '"status":"[^"]*"|"checks_total":[0-9]*' | head -2
   # expected: "status":"up" and "checks_total":1 (or more)
   ```

3. **Restart only the Pulse container:** `docker compose restart pulse`, then `docker compose ps pulse` and wait for `(healthy)`.
4. **Verify the data survived:**

   ```bash
   curl -s "http://localhost:8080/api/monitors/$ID" | grep -Eo '"name":"Persistence check"|"status":"[^"]*"|"checks_total":[0-9]*' | head -3
   ```

   **Checkpoint:** the same monitor ID returns `Persistence check`, its status and a `checks_total` that did not reset (it is now higher because Pulse runs an immediate check for every monitor on startup). `docker compose up -d --force-recreate pulse` gives the same result.

5. **Inspect the volume:**

   ```bash
   docker volume ls | grep pulse
   docker volume inspect pulse_pulse-data --format '{{ .Mountpoint }}'
   docker compose exec pulse ls -la /data     # pulse.db, pulse.db-wal, pulse.db-shm owned by 10001
   docker compose exec pulse id               # uid=10001(pulse) gid=10001(pulse)
   ```

   `docker volume inspect pulse_pulse-data` shows `"Name": "pulse_pulse-data"` and Compose labels (`com.docker.compose.project: pulse`, `com.docker.compose.volume: pulse-data`). The mountpoint is where Docker stores the data on the host.

**What keeps and what deletes data:** `docker compose restart pulse`, `docker compose stop`/`start`, `docker compose down` and `docker compose up -d --force-recreate pulse` all **keep** the named volumes. `docker compose down -v` **deletes** `pulse-data`, `prometheus-data` and `grafana-data`. For a manual backup, stop Pulse and copy `/data/pulse.db` out of the volume with a throwaway container (commands and Windows notes in [Operations, security and cleanup](08-operations-security-cleanup.md#backups-and-data-lifecycle)).

## Every-day command reference

| Task | Command |
| --- | --- |
| Build (if needed) and start detached | `docker compose up -d --build` |
| Start in foreground with logs | `docker compose up --build` (or `make up`) |
| Containers and health | `docker compose ps` |
| Follow logs | `docker compose logs -f pulse` (or `prometheus`, `grafana`, or no service for all; `make logs` follows all) |
| Restart / stop / start | `docker compose restart pulse` · `docker compose stop` · `docker compose start` |
| Rebuild / recreate Pulse only | `docker compose build pulse` (or `docker compose up -d --build pulse`); force recreation with `docker compose up -d --force-recreate pulse` |
| Pull upstream images | `docker compose pull prometheus grafana` (`pulse` is built locally) |
| Print the resolved configuration | `docker compose config` |
| Exec inside a container | `docker compose exec pulse curl -fsS http://127.0.0.1:8080/healthz` · `docker compose exec prometheus wget -qO- http://127.0.0.1:9090/-/healthy` |
| Stop and remove containers (keep volumes) | `docker compose down` (or `make down`) |
| Stop and remove containers **and volumes** | `docker compose down -v` |
| Remove the locally built image too | `docker compose down --rmi local` |

`.env` changes are picked up when containers are recreated (`docker compose up -d`); `PULSE_VERSION` is a build arg, so it also needs a rebuild.

## Version stamping with PULSE_VERSION

`PULSE_VERSION` is passed as Docker build arg `VERSION` and linked into the binary as `main.version`; it appears in `/healthz` and the `starting pulse` log line.

1. Set it in `.env`, for example `PULSE_VERSION=v1.0.0` (or a git SHA).
2. Rebuild and recreate Pulse: `docker compose build pulse && docker compose up -d pulse` — if the reported version did not change, run `docker compose up -d --force-recreate pulse`.
3. Verify with `curl -s http://localhost:8080/healthz` → `"version":"v1.0.0"`.

Without a rebuild, editing `PULSE_VERSION` changes nothing in the running binary. `VERSION=v1.0.0 make docker-build` does the same build outside Compose (it produces `pulse:local`, which the next `docker compose up -d --build` rebuilds from the Dockerfile and `.env`).

## Using the stack without AWS

Everything here runs on one machine with no cloud account: SQLite on `pulse-data` replaces EFS, local Prometheus and Grafana replace managed observability, and HTTP on `localhost` replaces the ALB — the cheapest, fastest way to explore the full application and dashboards. It is deliberately **not** a production deployment: Pulse has no authentication, there is no TLS, and Prometheus/Grafana are only safe here because Compose binds them to `127.0.0.1` (Grafana also requires login and disables sign-up and anonymous access). The AWS guides are separate; you do not need them for local work.

For metrics, PromQL queries, data-source provisioning and the Grafana dashboard panels, read **[Prometheus and Grafana](05-prometheus-grafana.md)**.

## Cleanup and reset

```bash
docker compose down              # stop and remove containers/network; volumes and data are kept
docker compose down -v           # stop and remove containers + pulse-data, prometheus-data, grafana-data
docker compose down --rmi local  # also remove the locally built pulse:local image
```

To reset **only Pulse's SQLite data** (keeping Grafana's admin password/settings and Prometheus history): `docker compose stop pulse && docker compose rm -f pulse && docker volume rm pulse_pulse-data && docker compose up -d pulse` — the fresh database re-seeds the demo monitors if `PULSE_SEED_DEMO=true`. Local leftovers (`bin/`, `data/`) are removed with `make clean` / `make clean-data`; they are unrelated to the containers.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `Cannot connect to the Docker daemon` / `error during connect ... dockerDesktopLinuxEngine` / `Is the docker daemon running?` | Docker Desktop or the Docker Engine service is not running | Start Docker Desktop (wait until it says running) or `sudo systemctl start docker`; re-run `docker info` |
| `Bind for 127.0.0.1:3000 failed: port is already allocated` or `ports are not available` | Another process or container uses the port | Override `GRAFANA_PORT` / `PULSE_PORT` / `PROMETHEUS_PORT` in `.env` or as a one-off env var, then `docker compose up -d`. On the test machine port 3000 was busy, so `GRAFANA_PORT=13001` was used |
| Grafana shows `(health: starting)` for 1–2 minutes | First start runs Grafana's database migrations; healthcheck allows 120 s start period and 8 retries | Wait up to ~2 minutes and re-check `docker compose ps`; if it turns `unhealthy`, read `docker compose logs grafana` |
| Grafana rejects the `.env` password (or the old password still works) | `GRAFANA_ADMIN_USER`/`GRAFANA_ADMIN_PASSWORD` apply only when `grafana-data` is first created; later `.env` edits are ignored | Change the password in the Grafana UI, or reset Grafana's volume only: `docker compose stop grafana && docker compose rm -f grafana && docker volume rm pulse_grafana-data && docker compose up -d grafana` (avoid `down -v` unless you also want to delete Pulse's SQLite data) |
| Prometheus target `pulse` is DOWN or Grafana panels are empty | Pulse is not healthy yet, crashed, or not on the Compose network | `docker compose ps`, `docker compose logs pulse`, `curl -s http://localhost:8080/metrics \| head`; wait one 5 s scrape interval; confirm `docker compose config` still targets `pulse:8080` |
| `exec /usr/local/bin/pulse: exec format error` in `docker compose logs pulse` (ARM host) | The Dockerfile builds `GOARCH=amd64` only | Run with `DOCKER_DEFAULT_PLATFORM=linux/amd64 docker compose up -d --build` (PowerShell: `$env:DOCKER_DEFAULT_PLATFORM = "linux/amd64"`), or change the Dockerfile to `GOARCH=arm64` and rebuild |
| `permission denied` / `unable to open database file` for `/data/pulse.db` | `/data` is not writable by UID 10001 — typically a host bind mount or a volume created by another UID | Keep the named volume; `docker compose exec pulse id` should show `uid=10001(pulse)`. For a Linux bind mount: `chown -R 10001:10001 ./data` |
| `docker compose down` did not delete `pulse-data` | `down` keeps named volumes by design | Use `docker compose down -v` (deletes all three volumes) or remove `pulse_pulse-data` only as shown under [Cleanup and reset](#cleanup-and-reset) |
| `out of order sample` / out-of-order warnings in `docker compose logs prometheus` after a restart | Prometheus already holds a newer sample for a series than the sample being ingested — commonly a host clock step backwards (sleep/NTP correction) or overlapping/duplicate Pulse targets | Usually harmless: only affected scrapes are rejected. Check `docker compose ps` for a single `pulse` container and keep the host clock synced. If warnings persist or graphs look odd, reset Prometheus history only: `docker compose stop prometheus && docker compose rm -f prometheus && docker volume rm pulse_prometheus-data && docker compose up -d prometheus` |
| `pulse` container is `unhealthy` | Pulse failed to start or `/healthz` fails (DB/dir/permission or bad env) | `docker compose logs pulse`; `docker compose exec pulse curl -fsS http://127.0.0.1:8080/healthz`; check `PULSE_LOG_LEVEL` is valid and the database path is writable |

## Next steps

- **Understand checks, SSRF and rhythm-strip buckets:** [Monitoring engine and SSRF](04-monitoring-and-ssrf.md) · **Metrics, PromQL and the Grafana dashboard:** [Prometheus and Grafana](05-prometheus-grafana.md)
- **Call the API running in Compose:** [API reference](03-api-reference.md) · **Run without Docker:** [Local development](01-local-development.md)
- **Deploy to AWS:** [AWS Terraform deployment](06-aws-terraform.md) · **Jenkins CI/CD:** [Jenkins CI/CD](07-jenkins-cicd.md) · **Operate, back up, secure and clean up:** [Operations, security and cleanup](08-operations-security-cleanup.md)
- **Do everything in order:** [Complete walkthrough](00-complete-walkthrough.md) · **All guides:** [Documentation index](README.md)
