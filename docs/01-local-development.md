# Local development guide

This guide takes you from a clean machine to a running Pulse instance built and started with the Go toolchain — no Docker, no AWS, no cloud account. You will install the tools, start the server, tour the dashboard, call the API, inspect SQLite, run the tests and fix the usual local problems.

Commands run from the project root (`pulse/`) in **bash** (Linux, macOS, WSL or Git Bash on Windows) unless stated. PowerShell equivalents are included where syntax differs.

## What you will learn

Why Pulse needs Go 1.27.5+, CGO and a C compiler · how to run the app natively and what first start does · how to use the dashboard (readout band, rhythm strips, filters, inspector, add/edit/delete) · how to smoke-test the API · every runtime environment variable and Make target · building a standalone binary · inspecting, backing up and resetting SQLite · running tests, `go vet` and `gofmt`.

## Install Go and a C compiler

Pulse stores data in SQLite through `github.com/mattn/go-sqlite3`, which compiles SQLite's C source via CGO. You need Go **1.27.5+** (the version in `go.mod`) and a C compiler; do **not** set `CGO_ENABLED=0`. Also useful: `make` (optional — not bundled with Git for Windows), `curl`, and the `sqlite3` CLI for inspection. The dashboard is embedded in the binary, so there is no Node.js or frontend build step.

| OS | Go | C compiler / CGO setup | Verify |
| --- | --- | --- | --- |
| Windows | Go 1.27.5+ from <https://go.dev/dl/> | MSYS2 MinGW-w64 GCC: `pacman -S mingw-w64-x86_64-gcc` (or `mingw-w64-ucrt-x86_64-gcc`) and add `C:\msys64\mingw64\bin` (or `ucrt64\bin`) to `PATH` | `gcc --version`, `go env CC` |
| Debian / Ubuntu | Go 1.27.5+ | `sudo apt-get install -y build-essential` (gcc, libc6-dev, make) | `gcc --version` |
| macOS | Go 1.27.5+ | `xcode-select --install` (Apple `clang`) | `clang --version` |
| Docker | nothing on host | builder image `golang:1.27.5-bookworm` installs `gcc` + `libc6-dev` | [Docker Compose](02-docker-compose.md) |

1. Run `go version` — expected `go version go1.27.5 ...` or newer.
2. Install the C compiler, then reopen the terminal (or refresh `PATH`) so `gcc` is found.
3. Verify. In bash: `go version && gcc --version && go env CC CGO_ENABLED`. In PowerShell run the same three commands on separate lines (or one line with `;`).
4. Optional: `go env -w CGO_ENABLED=1` persists CGO for your Go installation. Every command below still sets `CGO_ENABLED=1` explicitly, which is what the Makefile, Dockerfile and CI do.

**Checkpoint:** `gcc --version` prints a version (for example `gcc.exe (Rev8, Built by MSYS2 project) 15.2.0`), `go env CC` prints `gcc`, and `CGO_ENABLED` prints `1`.

## Run Pulse natively

**1. Open a terminal in the project root** (`cd /path/to/pulse`; in Git Bash `cd /c/Users/you/projects/pulse`). `go.mod` declares module `pulse`; all commands assume this directory.

**2. Start the server** (bash, then PowerShell — PowerShell has no inline `VAR=value command` syntax):

```bash
CGO_ENABLED=1 PULSE_SEED_DEMO=true go run ./cmd/pulse     # or: make run
```

```powershell
$env:CGO_ENABLED = "1"
$env:PULSE_SEED_DEMO = "true"
go run ./cmd/pulse
```

`PULSE_SEED_DEMO=true` is the application default; passing it explicitly makes first-run demo data obvious. The Go binary reads **environment variables only** — it does not parse `.env` (only Docker Compose does).

**3. What happens on first start**, in order:

1. Loads and validates `PULSE_*` configuration; invalid values exit with `load configuration: ...`.
2. Opens SQLite at `./data/pulse.db` (creating `data/` if needed) and applies the embedded migration `0001_init.sql` — tables `monitors`, `checks`, `meta`, `schema_migrations`. While running you also see `pulse.db-wal` and `pulse.db-shm`.
3. If `PULSE_SEED_DEMO=true` and the `meta` key `demo_seeded` is absent, inserts the three real httpbin.org demo monitors in one transaction and sets the marker. Later starts skip seeding.
4. Starts the monitoring engine, schedules every persisted monitor (`@every Ns`) and triggers an **immediate check** for each, including the freshly seeded ones.
5. Starts the HTTP server on `:8080` — dashboard, REST API, `/healthz`, `/metrics`.

Logs are JSON lines on stdout at `info` level. A first run looks like this (timestamps vary):

```json
{"time":"...","level":"INFO","msg":"starting pulse","version":"dev","addr":":8080","db_path":"./data/pulse.db","log_level":"INFO","check_timeout":"5s","default_interval_seconds":30,"min_interval_seconds":5,"max_interval_seconds":86400,"seed_demo":true,"shutdown_timeout":"15s"}
{"time":"...","level":"INFO","msg":"storage ready","db_path":"./data/pulse.db"}
{"time":"...","level":"INFO","msg":"demo monitors checked"}
{"time":"...","level":"INFO","msg":"monitoring engine started","monitors":3}
{"time":"...","level":"INFO","msg":"http server listening","addr":":8080"}
```

Routine reads like `GET /api/monitors` are not logged; API mutations and errors are. `PULSE_LOG_LEVEL=debug` adds cron chatter and `skipping overlapping check` messages.

**4. Checkpoint — verify it is alive** (second terminal):

```bash
curl -s http://localhost:8080/healthz
curl -s http://localhost:8080/api/stats
```

Expected (the `503` demo monitor counts as DOWN once its first check lands):

```json
{"status":"ok","version":"dev","time":"2026-12-18T17:11:36.975Z"}
{"total_monitors":3,"up":2,"down":1,"pending":0,"overall_uptime_percent":66.7,"total_checks":3,"up_checks":2,"down_checks":1,"avg_latency_ms":612.4,"last_check_at":"2026-12-18T17:11:38.120Z"}
```

Open <http://localhost:8080>. Within a few seconds the demo rows move from `PENDING` to `UP`, `DOWN`, `UP`. A fresh database has no fake history, so strips start nearly empty and fill as checks run.

**5. Stop it cleanly** with `Ctrl+C`. Shutdown is ordered and bounded by `PULSE_SHUTDOWN_TIMEOUT` (default `15s`): HTTP server stops accepting and drains requests → engine stops cron and **waits for in-flight checks without cancelling them** so results are still recorded → SQLite closes. Expected log lines: `shutdown signal received, draining`, `http server stopped`, `monitoring engine stopped`, `storage closed`, `pulse stopped`. A second `Ctrl+C` terminates immediately.

## Tour the dashboard

The UI is vanilla HTML/CSS/JS embedded in the binary (`web/embed.go`). Spline Sans / Spline Sans Mono load from Google Fonts online and fall back to system fonts offline.

- **Readout band** — **Monitors** (total, with last refresh time), **Operational** (latest check UP), **Failed** (latest check DOWN) and **Overall uptime** (all-time UP checks ÷ all checks; `—` until the first check). The header shows `Live · polling every 10s`; if the server is unreachable it switches to `Offline · retrying every 10s` with a stale-data banner and Retry button.
- **Rhythm strips** — each endpoint is **30 beats**, each beat a 30-second bucket of the **last 15 minutes** on a shared ruler (`-15m`, `-10m`, `-5m`, `now`; newest right). Jade beat = checks landed and all were UP. Vermilion hatched "missed beat" = at least one check in the bucket was DOWN. Empty grey = no check in that 30-second bucket. Hover for a tooltip like `14:32:00–14:32:30 · 1/2 checks up · last HTTP 503` or `... · last network error`. Rows sort **incident first**: DOWN, PENDING, UP, then creation time, then name.
- **Why the strip fills slowly** — a new endpoint has no history. The rightmost bucket fills immediately and the left side fills as time passes; all 30 buckets are populated only after about **15 minutes** of running (verified). It is real elapsed time, not missing data.
- **Filters and search** — segmented **All / Up / Down** (with counts) and a client-side search by name or URL (clear with × or `Esc`). No match shows a "No endpoints match your filters" panel with **Clear filters**.
- **Inspector** — click a strip row. The right rail shows status (`UP`/`DOWN`/`PENDING`) with a note (`Latest check passed`, `Waiting for first check`, `Down since <time>`, or `Down for at least <span>` when the failure predates the recent window), the last error when the latest check had no HTTP response, facts (**Uptime**, **Check interval**, **Last checked**, **Last HTTP code**, **Last latency**) and **Recent checks** — the latest **20**, newest first, with time, Up/Down, HTTP code, latency and an error line under transport failures (from `GET /api/monitors/{id}/checks?limit=20`).
- **Add / edit / delete** — **Add endpoint** asks for Name (1–80 chars), URL (`http`/`https`, public host) and Check every (the form accepts whole numbers 5–86400, default 30). The new row is `PENDING` until the immediate check finishes; server validation errors (including SSRF rejections) appear inline. **Edit endpoint** reschedules the cron entry, keeps history and triggers an immediate check. **Delete** asks for confirmation and removes the monitor plus its entire check history (`ON DELETE CASCADE`); no undo.

| Label | Rule |
| --- | --- |
| **UP** | Final HTTP status `200–399` received within the check timeout |
| **DOWN** | `4xx`/`5xx` response (HTTP code recorded, error empty), or timeout / network / DNS / TLS / blocked destination / redirect failure (HTTP code `—`, error recorded) |
| **PENDING** | The monitor has no completed checks yet |

**Deliberately missing:** no authentication, no manual "check now" button (edit and save, or `PUT` the monitor, to trigger an immediate check), no alerting, no history pruning. Do not expose port 8080 to untrusted networks. Full rules: [Monitoring engine and SSRF](04-monitoring-and-ssrf.md#check-result-rules).

## API quick smoke test

Responses are JSON with `Cache-Control: no-store`; `POST`/`PUT` require `Content-Type: application/json` (unknown fields rejected, body ≤ 64 KiB). With the native server running:

```bash
curl -s http://localhost:8080/healthz
curl -s http://localhost:8080/api/stats
curl -s http://localhost:8080/api/monitors

# Create (201, Location: /api/monitors/<id>) — copy "id" from the response
curl -s -X POST http://localhost:8080/api/monitors -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":30}'

curl -s http://localhost:8080/api/monitors/<id>                        # one monitor + recent checks
curl -s 'http://localhost:8080/api/monitors/<id>/checks?limit=20'      # newest first

# Update (reschedules + immediate check)
curl -s -X PUT http://localhost:8080/api/monitors/<id> -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":60}'

# Blocked destination: 422 with error.fields.url
curl -s -X POST http://localhost:8080/api/monitors -H 'Content-Type: application/json' \
  -d '{"name":"Local","url":"http://localhost:8080/healthz","interval_seconds":30}'

curl -s -o /dev/null -w '%{http_code}\n' -X DELETE http://localhost:8080/api/monitors/<id>   # 204
curl -s http://localhost:8080/metrics | grep '^pulse_'
```

**Checkpoint:** the blocked URL returns `422` with `{"error":{"code":"validation_error","message":"monitor validation failed","fields":{"url":"url host is not allowed"}}}`; the valid URL returns `201` with `"status":"pending"` and turns `up` within seconds. Every endpoint, field and error code: [API reference](03-api-reference.md).

## Environment variables

Read directly from the process environment. Empty/unset values fall back to defaults; an invalid value fails startup with `load configuration: ...`.

| Variable | Default | Accepted values / notes |
| --- | --- | --- |
| `PULSE_ADDR` | `:8080` | Listen address (`host:port`), no whitespace. Use `127.0.0.1:8080` to restrict to loopback |
| `PULSE_DB_PATH` | `./data/pulse.db` | SQLite file; parent directory is created automatically |
| `PULSE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` (case-insensitive) |
| `PULSE_CHECK_TIMEOUT` | `5s` | Go duration (`5s`, `500ms`, `2m`), `> 0`, `≤ 10m`; per-check HTTP timeout |
| `PULSE_DEFAULT_INTERVAL` | `30s` | Interval when a request omits `interval_seconds` (or sends `0`); whole seconds, within min..max |
| `PULSE_MIN_INTERVAL` | `5s` | Smallest allowed interval; whole seconds, `≥ 1s`, `≤ PULSE_MAX_INTERVAL` |
| `PULSE_MAX_INTERVAL` | `24h` | Largest allowed interval; whole seconds, at most 1 year (`31536000s`) |
| `PULSE_SEED_DEMO` | `true` | Boolean: seed the three httpbin.org demo monitors once per database |
| `PULSE_SHUTDOWN_TIMEOUT` | `15s` | Go duration, `> 0`, `≤ 10m`; shutdown budget for HTTP drain + in-flight checks |

There is **no environment variable to allow private/loopback targets**; SSRF protection is always on in production wiring.

### Customising timeouts and intervals

Set variables before `go run` (bash) or with `$env:` (PowerShell). The startup log prints the effective values — check them. The API enforces the configured min/max on create/update, but the dashboard form hard-codes 5–86400 in `web/js/app.js`; for intervals outside 5 s–24 h use the API (or edit the JS constants and rebuild). Changing settings does not rewrite stored monitors. Keep `PULSE_CHECK_TIMEOUT` below `PULSE_MIN_INTERVAL` and `PULSE_SHUTDOWN_TIMEOUT`, or slow checks can be skipped by the overlap guard ([Monitoring engine and SSRF](04-monitoring-and-ssrf.md#overlap-guard-and-shutdown)).

```bash
CGO_ENABLED=1 PULSE_ADDR=127.0.0.1:8081 PULSE_CHECK_TIMEOUT=10s PULSE_DEFAULT_INTERVAL=60s \
  PULSE_MIN_INTERVAL=10s PULSE_MAX_INTERVAL=1h PULSE_LOG_LEVEL=debug go run ./cmd/pulse
```

```powershell
$env:CGO_ENABLED = "1"; $env:PULSE_ADDR = "127.0.0.1:8081"; $env:PULSE_CHECK_TIMEOUT = "10s"
$env:PULSE_DEFAULT_INTERVAL = "60s"; $env:PULSE_MIN_INTERVAL = "10s"; $env:PULSE_MAX_INTERVAL = "1h"
$env:PULSE_LOG_LEVEL = "debug"; go run ./cmd/pulse
```

## Make targets

The `Makefile` uses `SHELL := /bin/sh` — run it from bash/Git Bash/WSL/macOS/Linux. `VERSION` defaults to `dev` (`VERSION=local make build` overrides it).

| Target | Effect |
| --- | --- |
| `make help` | Lists targets (default goal) |
| `make run` | `CGO_ENABLED=1 PULSE_SEED_DEMO=true go run ./cmd/pulse` |
| `make build` | `CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o bin/pulse ./cmd/pulse` |
| `make test` | `CGO_ENABLED=1 go test -count=1 ./...` |
| `make fmt` / `make fmt-check` | `gofmt -w` / fail if `gofmt -l cmd internal web/embed.go` prints anything |
| `make vet` | `CGO_ENABLED=1 go vet ./...` |
| `make check` | `fmt-check` + `vet` + `test` |
| `make docker-build` | `docker build --build-arg VERSION=$(VERSION) -t pulse:local .` |
| `make up` / `make down` / `make logs` | `docker compose up --build` (foreground) / `down` (volumes kept) / `logs -f` |
| `make clean` / `make clean-data` | Removes `bin/` only / removes `data/` (local SQLite) |

## Build a standalone binary

```bash
CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X main.version=local" -o bin/pulse ./cmd/pulse
./bin/pulse
```

```powershell
$env:CGO_ENABLED = "1"
go build -trimpath -ldflags "-s -w -X main.version=local" -o bin/pulse.exe ./cmd/pulse
.\bin\pulse.exe
```

`-X main.version=local` stamps the version reported by `/healthz` and logged at startup (default `dev`). Verify with `curl -s http://localhost:8080/healthz` → `"version":"local"`. The binary embeds migrations and the dashboard; it only needs a writable `data/` (or `PULSE_DB_PATH`). Stop it before rebuilding or deleting `bin/`.

## Inspect and back up SQLite

**Schema at a glance** — `monitors` (`id` UUID text PK, `name`, `url`, `interval_seconds`, `created_at`, `updated_at`); `checks` (`id` autoincrement, `monitor_id` → `monitors(id)` `ON DELETE CASCADE`, `checked_at`, nullable `status_code`, `latency_ms` REAL, `up` 0/1, `error`); `meta` (key/value; `demo_seeded`); `schema_migrations` (version, name, applied_at). Indexes: `idx_checks_monitor_checked_at (monitor_id, checked_at DESC, id DESC)` and `idx_checks_checked_at (checked_at DESC)`. Timestamps are fixed-width UTC text (`2006-01-02T15:04:05.000Z`) so text order equals chronological order. The DSN in `internal/storage/store.go` sets WAL, foreign keys on, `busy_timeout=5000`, `synchronous=NORMAL`, `txlock=immediate`; the pool holds 4 connections.

**Useful `sqlite3` queries** (CLI optional; DB Browser for SQLite works too):

```bash
sqlite3 data/pulse.db ".tables"        # checks  meta  monitors  schema_migrations
sqlite3 data/pulse.db ".schema monitors"
sqlite3 data/pulse.db "SELECT id, name, url, interval_seconds FROM monitors ORDER BY created_at;"
sqlite3 data/pulse.db "SELECT checked_at, status_code, latency_ms, up, error FROM checks ORDER BY id DESC LIMIT 10;"
sqlite3 data/pulse.db "SELECT * FROM meta; SELECT * FROM schema_migrations;"
sqlite3 data/pulse.db "PRAGMA journal_mode;"     # wal
```

`journal_mode=WAL` is stored in the database file, so the CLI shows `wal`. `foreign_keys`, `busy_timeout` and `synchronous` are **per-connection** settings Pulse applies through its DSN; a plain `sqlite3` session reports its own defaults unless you set them there (`PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;`).

**Backup and restore.** With WAL, recent checks sit in `data/pulse.db-wal` until checkpointed, so never copy only `pulse.db` while Pulse runs. Online-safe: `sqlite3 data/pulse.db ".backup 'backup.db'"` (includes WAL contents). Offline-safe: stop Pulse (`Ctrl+C`, wait for `pulse stopped`) and copy the whole `data/` directory, e.g. `cp -r data "data-backup-$(date +%Y%m%d-%H%M%S)"`. To restore: stop Pulse, put the backup in place (remove stale `pulse.db-wal`/`pulse.db-shm` if you restore a plain `.db` into an existing `data/`), start Pulse.

**Reset.** Stop Pulse first (Windows keeps locks on open SQLite/WAL files), then `rm -rf data/` (or `make clean-data`; PowerShell `Remove-Item -Recurse -Force data`). The next start recreates the schema and, with `PULSE_SEED_DEMO=true`, seeds the demo monitors again because `demo_seeded` is gone.

## Run tests, vet and formatting

**58 tests** across five packages. Tests never call the external network (monitor tests use `httptest` loopback servers with a test-only resolver/`AllowPrivateTargets` switch) and use temporary SQLite files.

```bash
CGO_ENABLED=1 go test -count=1 ./...            # all packages, cache disabled
CGO_ENABLED=1 go test -v ./internal/monitor     # one package, verbose
CGO_ENABLED=1 go test -run TestValidator -v ./internal/monitor
CGO_ENABLED=1 go vet ./...
gofmt -l cmd internal web/embed.go              # prints nothing when formatted
```

Or `make check`. Expected tail of `go test ./...`: `? pulse/cmd/pulse [no test files]`, `ok pulse/internal/api`, `ok pulse/internal/config`, `ok pulse/internal/metrics`, `ok pulse/internal/monitor`, `ok pulse/internal/storage`, `? pulse/web [no test files]`.

| Package | Tests | Coverage |
| --- | --- | --- |
| `internal/config` | 3 | Defaults, valid overrides, every invalid-value error path |
| `internal/storage` | 10 | Directory creation, PRAGMAs, idempotent migrations, CRUD + cascade, ordering, check limits, summaries, stats, idempotent demo seed via `meta`, persistence across reopen, timestamp format, invalid path |
| `internal/monitor` | 25 | SSRF URL/IP/host validation, boundaries, `AllowPrivate` test switch, `SafeDialer` rejections + pinned dialing; checker status rules, User-Agent, redirects (cross-host, validation, limit), timeout/network DOWN, DNS-rebinding block, error sanitization, latency rounding; engine start/immediate checks/metrics, overlap guard, stop draining, schedule/unschedule, mid-flight delete, lifecycle errors, canceled stop |
| `internal/api` | 15 | Static assets + security headers, CRUD/views, rune-length names, validation/body errors, 404/bad ID/405, checks, stats, `/healthz`, `/metrics`, gauge refresh on delete, nil/failing scheduler, access logging, panic recovery + 500 metrics |
| `internal/metrics` | 5 | Collector registration, label normalization, check counters/gauges, middleware scope, nil-safety |

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `gcc: command not found`, `C compiler "gcc" not found` or `go-sqlite3` C compile errors | No C compiler on `PATH`, or `CGO_ENABLED=0` | Install MSYS2 MinGW-w64 (Windows) / `build-essential` (Linux) / Xcode CLT (macOS); reopen the terminal; check `gcc --version` and `go env CC`; run with `CGO_ENABLED=1` |
| `go: go.mod requires go >= 1.27.5` | Older Go | Install Go 1.27.5+ and reopen the terminal |
| `listen tcp :8080: bind: address already in use` | Port 8080 is taken | Find the process (`netstat -ano \| findstr :8080`, `lsof -i :8080`) or use `PULSE_ADDR=127.0.0.1:8081` (bash) / `$env:PULSE_ADDR = ":8081"` (PowerShell) |
| `CGO_ENABLED=1 go run ...` fails in PowerShell | PowerShell has no inline `VAR=value command` syntax | Set `$env:CGO_ENABLED = "1"` (and any other variable) on its own line, then run `go run ./cmd/pulse` |
| `curl` in PowerShell returns an object or errors | Windows PowerShell 5.1 aliases `curl` to `Invoke-WebRequest` | Call `curl.exe` explicitly, or use `Invoke-RestMethod http://localhost:8080/healthz` |
| `make: command not found` in Git Bash | `make` is optional and not shipped with Git | Run the command from the Make targets table, or install `make` (MSYS2/Chocolatey) |
| Demo rows flip to DOWN; errors mention `429`, `5xx` or timeouts | `httpbin.org` rate limits, slowness or outages — these are real results | Wait and watch, monitor your own reliable public endpoint, keep `PULSE_CHECK_TIMEOUT` above 1s for `delay/1`, or delete the demo monitors |
| `http://localhost`, `127.0.0.1`, `10.x`, `192.168.x`, `169.254.169.254`, `metadata.google.internal` rejected with 422 / inline URL error | SSRF protection (intended; no env flag disables it) | Monitor a public URL; see [Monitoring engine and SSRF](04-monitoring-and-ssrf.md#ssrf-protection-in-detail) |
| "No endpoints yet" after start | `PULSE_SEED_DEMO=false`, or the DB already has the `demo_seeded` marker (deleting demo monitors never re-seeds) | Add endpoints in the UI/API, or stop Pulse, delete `data/` and start with `PULSE_SEED_DEMO=true` |
| `unable to open database file`, `readonly database`, `permission denied` | `PULSE_DB_PATH` not writable, wrong ownership on `data/` | Use default `./data/pulse.db` or a directory your user can write; fix permissions; never share one DB file between two Pulse processes |
| `database is locked` (SQLITE_BUSY) | Another process holds a long write transaction, or a second Pulse writes the same file | Run one Pulse per DB file; keep interactive `sqlite3` sessions short; Pulse already sets `busy_timeout=5000` |
| Cannot delete `data/` or rebuild `bin/pulse.exe` on Windows | Pulse is still running and holds SQLite / the binary open | `Ctrl+C` Pulse, wait for the prompt, then delete or rebuild |

## Next steps

- **Run the full local stack:** [Docker and Docker Compose](02-docker-compose.md)
- **Understand checks, intervals and SSRF:** [Monitoring engine and SSRF](04-monitoring-and-ssrf.md)
- **Call every endpoint:** [API reference](03-api-reference.md)
- **Metrics and dashboards:** [Prometheus and Grafana](05-prometheus-grafana.md) · **Do everything in order:** [Complete walkthrough](00-complete-walkthrough.md) · **All guides:** [Documentation index](README.md)
