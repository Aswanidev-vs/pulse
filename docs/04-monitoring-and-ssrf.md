# Monitoring engine and SSRF protection guide

Pulse's core job is small but subtle: probe HTTP endpoints on a schedule, decide UP or DOWN honestly, and never let a user turn the prober into a weapon against internal networks. This guide follows one check end to end, explains every rule and limit, then dissects the SSRF defences layer by layer and shows how to test them.

## What you will learn

The check lifecycle from cron tick to dashboard bucket · exact UP/DOWN/timeout/error rules · intervals, timeouts, redirects, overlap guard, deletion and graceful shutdown · the SSRF threat model and its five defensive layers, with the exact blocked ranges and messages · how to try blocked and allowed URLs via the UI and `curl` · demo monitors · history, uptime and the 15-minute rhythm-strip algorithm (and how to tweak it) · how to run the monitor/validator/checker tests and where to extend the engine.

## Where the code lives

| File | Responsibility |
| --- | --- |
| `internal/monitor/validate.go` | `Validator.Validate`, hostname blocklist, `disallowedPrefixes`, `DisallowedIP`, normalized host rules |
| `internal/monitor/dialer.go` | `SafeDialer.DialContext`: re-resolve at dial time, validate every IP, dial only validated IP literals |
| `internal/monitor/checker.go` | `Checker.Check`: GET request, User-Agent, timeout, redirect limit + revalidation, status classification, latency, error sanitizing |
| `internal/monitor/engine.go` | `Engine`: one robfig/cron entry per monitor, overlap guard, immediate checks, recording, metrics, `Stop` drain |
| `cmd/pulse/main.go` | Wiring: config → storage → seed → engine → API/HTTP server → ordered shutdown. `AllowPrivateTargets` is left `false` |
| `internal/api/json.go` | Request validation with a 3 s DNS timeout; maps URL errors to `422 fields.url` |
| `internal/storage/seed.go` | Demo monitors and the `demo_seeded` marker |
| `web/js/app.js` | Polling, 15-minute bucket computation, inspector checks |

## End-to-end check lifecycle

```mermaid
sequenceDiagram
    participant UI as Dashboard, 10s poll
    participant API as REST API
    participant E as Engine, robfig/cron v3
    participant C as Checker + SafeDialer
    participant T as Target
    participant DB as SQLite
    participant P as Prometheus

    Note over API,E: Create/Update call Schedule(); Start() loads persisted monitors
    E->>E: add @every Ns entry + trigger immediate check
    E->>E: overlap guard: is monitor already running?
    E->>DB: load monitor (3s context)
    E->>C: Check(ctx, URL) with per-check timeout
    C->>C: Validator.Validate: parse + hostname + all DNS IPs
    C->>C: SafeDialer: re-resolve, validate, dial pinned IP
    C->>T: GET (UA Pulse-Uptime-Monitor/1.0, redirects <= 5, revalidated)
    T-->>C: final status or transport error
    C-->>E: CheckResult (Up, status, latency, error, CheckedAt)
    E->>DB: RecordCheck with separate 3s context
    E->>P: counters/histogram + refresh monitor gauges
    UI->>API: GET /api/monitors + /api/stats
    API->>DB: summaries + up to 120 recent checks each
    API-->>UI: JSON + generated_at
    UI->>UI: 30 buckets x 30s, newest on the right
```

1. **Trigger.** `Engine.Start` loads all persisted monitors, schedules each and triggers an immediate check. Creating or updating a monitor calls `Engine.Schedule`, which replaces the monitor's cron entry (`@every <interval_seconds>s`, UTC, with panic recovery) and triggers an immediate check. Every cron tick calls the same `trigger(id)`.
2. **Overlap guard.** `trigger` checks an in-memory `running` set under a mutex. If a check for that monitor ID is already in flight, the new tick is skipped and logged at `debug` as `skipping overlapping check`. Otherwise the ID is marked running and a goroutine starts (tracked by a `WaitGroup` for shutdown).
3. **Load.** The goroutine reloads the monitor from SQLite with its own 3 s context. If the monitor was deleted before loading, the check quietly ends.
4. **Probe.** `executeCheck` creates a check context with timeout `PULSE_CHECK_TIMEOUT` (default 5 s) rooted at `context.Background()` and calls `Checker.Check`. Section [Check result rules](#check-result-rules) lists everything the checker does.
5. **Record.** The result is stored with a **separate** 3 s context so the check's own deadline can never discard an already-measured result. `RecordCheck` truncates `checked_at` to UTC milliseconds and rounds latency to 0.1 ms. If the monitor was deleted mid-flight, the insert fails the foreign key and the result is **dropped silently**.
6. **Metrics.** After a successful record, `ObserveCheck` increments `pulse_uptime_checks_total{result="up"|"down"}`, `pulse_uptime_check_failures_total` (DOWN only) and observes `pulse_uptime_check_duration_seconds`; `refreshGauges` recomputes `pulse_monitor_up` and `pulse_monitors_total` from SQLite. Dropped results for deleted monitors are not observed.
7. **Render.** Ten seconds later (or on the next poll) the dashboard fetches the list and stats and redraws the buckets and inspector — see [The 15-minute strip](#the-15-minute-strip-one-shared-clock).

## Check result rules

| Outcome | Status | `status_code` | `error` | When |
| --- | --- | --- | --- | --- |
| **UP** | `up` | final status (`200`–`399`) | `""` | Final HTTP response status is 200–399 and was received within the timeout |
| **DOWN (HTTP)** | `down` | `4xx` or `5xx` status | `""` | The server answered with an error status; the code is recorded, no error text |
| **DOWN (timeout)** | `down` | `null` | `request timed out after 5s` (uses configured timeout) | DNS, connect, TLS, headers or client deadline exceeded |
| **DOWN (transport/blocked)** | `down` | `null` | non-empty, sanitized, ≤ 500 runes | Connection refused/reset, DNS failure, TLS error, disallowed destination at validation (plain reason) or dial time (`blocked: ...`), blocked redirect (`redirect blocked: ...`), more than 5 redirects (`stopped after 5 redirects`) |

Details that make the table exact:

- **Request shape.** `GET` only, headers `User-Agent: Pulse-Uptime-Monitor/1.0` and `Accept: */*`. The client has `Timeout` = check timeout and `ForceAttemptHTTP2: false`. The response body is drained through `io.LimitReader` up to **1 MiB** and closed so connections can be reused; bodies are never stored or returned.
- **Redirects.** Up to **5 redirects are followed**; the 6th is refused with `stopped after 5 redirects`. Before each redirect request, `CheckRedirect` runs the full URL validator (scheme, credentials, hostname blocklist, DNS/IP policy) on the new target, and the dialer validates again at connect time. A blocked hop becomes `redirect blocked: <reason>` with status `null`. A `3xx` without a `Location` header is a final response and counts as UP.
- **Latency.** Measured from the start of `Check` to after the bounded body drain, rounded to one decimal (`math.Round(ms*10)/10`) with a floor of `0.1` for any completed attempt. `checked_at` is the UTC completion time truncated to milliseconds (`2006-01-02T15:04:05.000Z`).
- **Error text.** Trimmed, coerced to valid UTF-8, capped at 500 runes, and `unknown error` if blank. Timeouts are normalized to `request timed out after <timeout>`.
- **Pending.** A monitor with no stored checks reports `"status":"pending"`, `null` last figures and `uptime_percent`; `/api/stats` counts it under `pending`. The first completed check (immediate on create) normally moves it to `up`/`down` within seconds.
- **What is not checked:** TLS certificate expiry, response body content, response time thresholds (only the timeout), custom headers, or non-HTTP protocols.

## Intervals, scheduling and overlap

### Intervals

Each monitor stores `interval_seconds` (integer). The defaults come from `PULSE_MIN_INTERVAL=5s`, `PULSE_DEFAULT_INTERVAL=30s` and `PULSE_MAX_INTERVAL=24h`; the API accepts an integer between the configured min and max, and an omitted or `0` value uses the default. Out-of-range values return `422` with `fields.interval_seconds` (`interval_seconds must be between 5 and 86400` by default). The engine only requires `interval_seconds ≥ 1` when scheduling stored rows; the dashboard form hard-codes whole numbers 5–86400 (see [Customising timeouts and intervals](01-local-development.md#customising-timeouts-and-intervals) if you change env bounds).

### Scheduling and immediate checks

There is no "check now" endpoint or button. Immediate checks happen on `Start` (every persisted monitor), on `Schedule` (after `POST /api/monitors` and `PUT /api/monitors/{id}`) and then on each cron tick. If an update arrives while a check for that same monitor is still running, the cron entry is replaced but the immediate check is skipped by the overlap guard; the new interval applies from the next tick.

### Overlap guard and shutdown

- **Overlap guard.** At most one check per monitor runs at a time; ticks that arrive while it is running are skipped (not queued). With the default timeout (5 s) and minimum interval (5 s) overlaps are rare; if you raise `PULSE_CHECK_TIMEOUT` above the monitor's interval, slow checks will show skipped ticks in `debug` logs.
- **Deletion and mid-flight checks.** `DELETE` removes the monitor (and via `ON DELETE CASCADE` its history) and unschedules it. An in-flight check is **not cancelled**; when it finishes, `RecordCheck` hits the foreign-key constraint, `ErrNotFound` is returned, and the result is dropped without metrics.
- **Graceful shutdown.** On `SIGINT`/`SIGTERM` the HTTP server drains first, then `Engine.Stop` stops cron and waits for every in-flight check (its `WaitGroup`) without cancelling them, then storage closes. The whole sequence is bounded by `PULSE_SHUTDOWN_TIMEOUT` (default 15 s, above the 5 s check timeout); if the budget expires, a warning is logged and shutdown continues. Tests cover `Stop` waiting for an in-flight check, honoring a canceled context, and dropping results for deleted monitors.

## Persistence, history and uptime semantics

Each check is one row in `checks` (`monitor_id`, `checked_at`, nullable `status_code`, `latency_ms`, `up` 0/1, `error`), indexed by `(monitor_id, checked_at DESC, id DESC)` and `(checked_at DESC)`. Reads take consistent snapshots in read-only transactions; WAL lets them proceed while a check writes. `GET /api/monitors` returns each monitor's aggregate counts plus up to **120** `recent_checks` ordered oldest → newest; `GET /api/monitors/{id}/checks?limit=N` returns newest first (1–200, default 50).

- **Uptime** is all-time successful checks ÷ all-time checks (rounded to 0.1, `null`/`—` until a check exists). It is check-weighted, not time-weighted: a 5-second monitor contributes four times as many checks as a 20-second one. `overall_uptime_percent` in `/api/stats` pools every check; `avg_latency_ms` averages all checks.
- **No automatic pruning (honest limitation).** The `checks` table grows forever. The three demo monitors alone produce about **14,400 rows/day** (5,760 + 4,320 + 4,320) as long as Pulse runs. There is no retention job or downsample table — reset `data/` (or the `pulse-data` volume) to start fresh. For a long-running real deployment you would add a pruning job or move history to another store.

## SSRF protection in detail

### Threat model

Pulse lets anyone who can reach its API register a URL that the **server** will call. Without defences, that is Server-Side Request Forgery: pointing Pulse at `http://169.254.169.254/latest/meta-data/...` (cloud instance credentials), `http://127.0.0.1:<port>/admin`, internal RFC 1918 services or a router admin page. Pulse never returns response bodies, but it still leaks an oracle through the recorded HTTP status code, latency, error text and uptime history — enough to scan ports and services, and any response-triggering side effect still happens. Three classic bypasses must also be closed: **DNS rebinding** (a name resolves to a public IP at validation and to `127.0.0.1` at connect time), **redirects** to internal targets, and **environment HTTP proxies** silently routing requests elsewhere. Pulse has no authentication by design, so these URL-level controls are the barrier — keep the API on loopback or behind an authenticating proxy.

### The five layers

1. **Parsing and hygiene (`Validator.Validate`).** Trim; require non-empty; reject URLs longer than **2048** bytes; reject whitespace and backslashes (parser-differential defence); `url.Parse`; require scheme `http` or `https` (case-insensitive); reject opaque forms like `http:example.com`; reject any userinfo (`user:pass@`, `user@`, even `@`); require a non-empty host; reject an empty port (`host:`) and non-numeric/out-of-range ports (must be 1–65535; Go 1.27 rejects malformed authorities such as `:80:90` inside `url.Parse`, and Pulse maps those parse errors to the specific `url port must be a number between 1 and 65535` message); reject IPv6 zone IDs (`%`); reject leftover `[`/`]`; normalize the host (lowercase, strip trailing dots, reject empty, leading dot or `..`). The API performs this validation with a **3 s DNS timeout**; failures become `422 validation_error` with `fields.url`.
2. **Hostname blocklist (before DNS).** `localhost` and any name ending in `.localhost` (covers `localhost.`, `api.localhost`, `API.LOCALHOST.`), plus `metadata.google.internal`, `metadata` and `instance-data`. These are rejected by name even if DNS would return a public address.
3. **IP policy on every resolved address.** If the host is an IP literal, it is checked directly. If it is a hostname, Pulse resolves it and checks **every** returned IPv4/IPv6 address; if **any** address is disallowed (mixed public + private answers, empty answers, zone IDs), the whole host is rejected. `DisallowedIP` first unwraps IPv4-mapped IPv6 (`::ffff:10.0.0.1` → `10.0.0.1`), rejects anything in the prefix table below, and as a fallback rejects anything where `netip.Addr.IsGlobalUnicast()` is false (unspecified, loopback, link-local, multicast, broadcast). Failure messages: `url host must be a public internet address` (literal IP) or `url host resolves to a non-public address` (resolved hostname).
4. **Dial-time re-resolution and IP pinning (`SafeDialer`).** The HTTP transport's `DialContext` is `SafeDialer`: it splits host/port, validates the port and rejects `%` zones; for hostnames it resolves **again at dial time**, applies the hostname blocklist and `DisallowedIP` to every answer, and then calls `net.Dialer.DialContext` with the validated **IP literal** and original port (trying candidates in order). The resolver is never consulted again for that connection, so a DNS-rebinding answer cannot be dialed. The transport sets `Proxy: nil`, so `HTTP_PROXY`/`HTTPS_PROXY`/`NO_PROXY` are ignored, and HTTP/2 is disabled. Literal-IP dials are re-checked here too.
5. **Redirect revalidation.** `CheckRedirect` runs `Validator.Validate` on every redirect target (scheme, credentials, blocklist, DNS resolution and IP policy) before the request is issued, and the redirect request dials through `SafeDialer` again. Together with layers 1–4 this blocks `public.example → 302 → http://169.254.169.254/` and redirect chains longer than 5 hops.

### Blocked address ranges

IPv4 prefixes in `disallowedPrefixes`: `0.0.0.0/8` ("this" network/unspecified), `10.0.0.0/8`, `100.64.0.0/10` (CGNAT), `127.0.0.0/8` (loopback), `169.254.0.0/16` (link-local, includes `169.254.169.254`), `172.16.0.0/12`, `192.0.0.0/24` (IETF protocol assignments), `192.0.2.0/24` (TEST-NET-1), `192.88.99.0/24` (deprecated 6to4 relay anycast), `192.168.0.0/16`, `198.18.0.0/15` (benchmarking), `198.51.100.0/24` (TEST-NET-2), `203.0.113.0/24` (TEST-NET-3), `224.0.0.0/4` (multicast), `240.0.0.0/4` (reserved + broadcast `255.255.255.255`).

IPv6 prefixes: `::/128` (unspecified), `::1/128` (loopback), `::/96` (deprecated IPv4-compatible), `64:ff9b::/96` and `64:ff9b:1::/48` (NAT64), `100::/64` (discard-only), `2001::/23` (IETF protocol assignments incl. Teredo/benchmarking/ORCHID), `2001:db8::/32` (documentation), `2002::/16` (6to4), `fc00::/7` (unique local / ULA), `fe80::/10` (link-local), `fec0::/10` (deprecated site-local), `ff00::/8` (multicast). Anything failing `IsGlobalUnicast()` is blocked as well. Public resolvers such as `1.1.1.1`, `8.8.8.8` and real public hostnames pass (if your resolver returns only public addresses).

### Examples: blocked vs allowed

Messages are the exact `error.fields.url` strings returned with HTTP `422` (the same reasons appear in dialer and checker errors prefixed as `blocked: <reason>` and `redirect blocked: <reason>`).

| URL | Result | Message / outcome |
| --- | --- | --- |
| `https://example.com/` | Allowed | `201`, becomes `up` if reachable |
| `https://httpbin.org/status/503` | Allowed | Check records DOWN with `status_code: 503` and empty error |
| `http://localhost/`, `http://localhost:8080/`, `http://api.localhost/` | Blocked (hostname) | `url host is not allowed` |
| `http://metadata.google.internal/computeMetadata/v1/` | Blocked (hostname) | `url host is not allowed` |
| `http://metadata/`, `http://instance-data/` | Blocked (hostname) | `url host is not allowed` |
| `http://127.0.0.1/`, `http://10.0.0.5/`, `http://172.16.5.4/`, `http://192.168.1.1/` | Blocked (IP) | `url host must be a public internet address` |
| `http://169.254.169.254/latest/meta-data/`, `http://100.64.0.1/`, `http://[::1]/`, `http://[fd00::1]/`, `http://[fe80::1]/` | Blocked (IP) | `url host must be a public internet address` |
| `http://[fe80::1%25eth0]/` | Blocked (zone ID) | `url host is not allowed` |
| `file:///etc/passwd`, `ftp://example.com/`, `javascript:alert(1)` | Blocked (scheme) | `url scheme must be http or https` |
| `http://user:pass@example.com/` | Blocked (userinfo) | `url must not include credentials` |
| `http://example.com:0/`, `http://example.com:99999/`, `http://example.com:80:90/` | Blocked (port) | `url port must be a number between 1 and 65535` |
| `http://example.com/a b`, `http://1.1.1.1\@8.8.8.8/` | Blocked (hygiene) | `url is not a valid URL` |
| A 2049+ character URL | Blocked (length) | `url must be at most 2048 characters` |
| `http://internal.example/` resolving to `10.0.0.5`, or mixed public + `192.168.1.10` | Blocked (DNS) | `url host resolves to a non-public address` |
| `http://does-not-exist.invalid/` | Blocked (DNS) | `url host could not be resolved` |

### How to test it with the UI and curl

**UI:** click **Add endpoint**, enter any name and try these URLs with interval 30: `http://127.0.0.1/`, `http://localhost/`, `http://10.0.0.5/`, `http://169.254.169.254/latest/meta-data/`, `http://metadata.google.internal/`, `http://user:pass@example.com/`. Each passes the browser's basic URL check, is sent to the API, and is rejected inline under the URL field with the server message from the table — **no row is created**. (`file:///etc/passwd` is already stopped in the browser with "Enter a full URL starting with http:// or https://"; the server enforces the same rule.) Then add `https://example.com/`: the row appears as `PENDING` and turns `UP` within seconds.

**curl (bash; PowerShell 5.1 users should call `curl.exe`):**

```bash
for u in 'http://localhost:8080/' 'http://127.0.0.1/' 'http://10.0.0.5/' \
         'http://169.254.169.254/latest/meta-data/' 'http://metadata.google.internal/' \
         'file:///etc/passwd' 'http://user:pass@example.com/'; do
  printf '%s -> ' "$u"
  curl -s -o /tmp/pulse-ssrf.json -w '%{http_code} ' -X POST http://localhost:8080/api/monitors \
    -H 'Content-Type: application/json' \
    -d "{\"name\":\"SSRF test\",\"url\":\"$u\",\"interval_seconds\":30}"
  cat /tmp/pulse-ssrf.json
done
```

Every iteration should print `422` followed by `{"error":{"code":"validation_error","message":"monitor validation failed","fields":{"url":"..."}}}`. Then try an allowed URL:

```bash
curl -s -X POST http://localhost:8080/api/monitors -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":30}'
# 201 with "status":"pending"; after a few seconds GET /api/monitors shows "up" and status_code 200
```

A blocked **redirect** is different: the monitor URL itself is valid (public), so creation succeeds, but the check fails with `redirect blocked: <reason>`, `status_code: null`, and status DOWN. That is exactly what the redirect revalidation layer is for.

### Private monitoring is intentionally disallowed

There is **no environment variable, API parameter or UI toggle** to monitor private, loopback or link-local targets. `main.go` and the API always construct validators with `AllowPrivate: false`. The only switch is in Go code for tests: `monitor.EngineConfig.AllowPrivateTargets` (used by `engine_test.go` together with `httptest.NewServer` loopback servers) and `Validator.AllowPrivate` (used by checker/validator tests). Even with that switch, scheme, credentials and port hygiene still apply. If you genuinely need to watch internal services, run a separate Pulse instance inside that network with an explicit code change — and think hard before removing the protection from an internet-facing instance.

## Demo monitors

`storage.SeedDemo` inserts these three real monitors in one transaction on a fresh database when `PULSE_SEED_DEMO=true`, then records `meta.demo_seeded`. Their `created_at` values are strictly increasing so list order is stable. No checks are seeded.

| Name | URL | Interval | Expected behaviour |
| --- | --- | --- | --- |
| `HTTPBin status 200` | `https://httpbin.org/status/200` | 15 s | UP, HTTP 200; jade beats |
| `HTTPBin status 503` | `https://httpbin.org/status/503` | 20 s | Intentionally **DOWN**, HTTP 503, empty error; vermilion beats and "Down since …" in the inspector |
| `HTTPBin delay 1s` | `https://httpbin.org/delay/1` | 20 s | UP, HTTP 200 after about 1 s; demonstrates latency |

Deleting a demo monitor never recreates it (the marker is permanent for that database), and `httpbin.org` rate limits or outages show up as genuine check results — for example the 200 endpoint turning DOWN with `429` or a timeout. To get the demo set back, reset the database (`data/` or the `pulse-data` volume). All 30 strip buckets fill after about 15 minutes; fewer than that is not an error.

## The 15-minute strip: one shared clock

`web/js/app.js` computes the strip **client-side** from the data the list endpoint already returns; there is no bucket API. Constants at the top of the file are `POLL_MS = 10000`, `BUCKET_MS = 30000`, `BUCKET_COUNT = 30`, with `WINDOW_MS = BUCKET_MS * BUCKET_COUNT` (15 minutes).

1. **Polling.** The page fetches `/api/monitors` and `/api/stats` every 10 s (and immediately on load, tab focus, `online`, after add/edit/delete, or Retry). It also refetches the selected monitor's checks with `GET /api/monitors/{id}/checks?limit=20` (`CHECKS_LIMIT = 20`).
2. **Shared window.** From the list response's `generated_at` (server clock, UTC), `windowEnd = floor(serverNow / BUCKET_MS) * BUCKET_MS + BUCKET_MS` — the end of the current 30-second bucket, slightly in the future — and `windowStart = windowEnd - 15 minutes`. Every row uses this same window, so all strips align on one ruler; the rightmost bucket is "now".
3. **Bucketing.** For each monitor, each of its up to 120 `recent_checks` gets `idx = floor((checked_at - windowStart) / 30 s)`; checks outside `0..29` are ignored. A bucket is **DOWN** if any check in it failed, **UP** if at least one check landed and none failed, and **empty** otherwise. Hover text adds the count and the last failing code, e.g. `14:32:00–14:32:30 · 1/2 checks up · last HTTP 503` or `last network error`.
4. **Pending and "Down since".** A monitor with no checks is `PENDING`; its inspector says "Waiting for first check". For DOWN monitors the inspector scans the trailing consecutive DOWN checks in `recent_checks`: it shows `Down since <first failure time>`, or `Down for at least <span>` when all 120 recent checks are DOWN and older checks exist.

**Two honesty notes.** (a) Because the list returns at most 120 recent checks, the strip can display the full 15 minutes only if the monitor checks at most once every 7.5 s on average — the 15 s and 20 s demo monitors fit easily, but a 5 s monitor produces 180 checks in 15 minutes, so its oldest ~5 minutes of buckets appear empty even though the history exists. (b) Buckets are drawn only from stored checks; a Pulse restart leaves a real gap (empty buckets) for the downtime, which is accurate.

### Tweaking `POLL_MS`, `BUCKET_MS`, `BUCKET_COUNT`

Edit the constants near the top of `web/js/app.js` (`POLL_MS`, `BUCKET_MS`, `BUCKET_COUNT`; `WINDOW_MS` is derived) and rebuild, because the file is embedded in the binary at compile time:

```bash
# example: a 5-minute strip of 30 x 10s buckets, polling every 5s
#   const POLL_MS = 5000; const BUCKET_MS = 10000; const BUCKET_COUNT = 30;
# native:
CGO_ENABLED=1 go run ./cmd/pulse            # stop and restart; the browser reload gets the new JS
# or binary: CGO_ENABLED=1 go build -o bin/pulse ./cmd/pulse
# Compose: docker compose up -d --build pulse
```

Practical notes: the ruler labels `-15m`, `-10m`, `-5m`, `now` are static markup in `web/index.html` — update them if you change the window length. `BUCKET_MS`/`BUCKET_COUNT` only change drawing; the server still keeps every check and returns up to 120 recent checks per monitor for the list, so a much shorter window is safe while a longer window is limited by that 120-check cap. Hard-refresh the browser if it cached assets (static files are served `Cache-Control: no-cache`).

## Running and reading the tests

```bash
CGO_ENABLED=1 go test -v ./internal/monitor
CGO_ENABLED=1 go test -run TestValidator -v ./internal/monitor
CGO_ENABLED=1 go test -run 'TestChecker|TestSafeDialer' -v ./internal/monitor
CGO_ENABLED=1 go test -run TestEngine -v ./internal/monitor
```

`./internal/monitor` contains **25 tests** (58 across the whole repo, all passing on Go 1.27.5). None of them touch the internet: tests inject a fake resolver via `Validator.LookupIP` and use `httptest` servers on loopback with `AllowPrivate: true` / `AllowPrivateTargets: true`.

| Test file | What the tests pin down |
| --- | --- |
| `validate_test.go` (8 tests) | Bad URLs (empty, >2048, garbage, wrong/opaque schemes, spaces, backslashes, userinfo, missing host, port 0/too large/non-numeric/empty/negative/double colon, localhost + `.localhost` variants, `metadata.google.internal`, `metadata`, `instance-data`, zone IDs, dot rules); disallowed and allowed literal IPs; hostname resolution (public, private, mixed public+private, IPv4-mapped, loopback, ULA, doc, CGNAT, empty answers, DNS errors); `AllowPrivate` test-only switch (still enforces hygiene); `DisallowedIP` boundary addresses; `SafeDialer` rejecting private/metadata/rebound/mixed/blocked/bad-port destinations before dialing; `SafeDialer` dialing validated IP literals and failing over candidates |
| `checker_test.go` (10 tests) | Status classification + User-Agent (`200`, `204`, `399`, bare `302`, redirects, `404`, `500`, `503`); cross-host redirect; timeout → DOWN with `nil` status; network error → DOWN with `nil` status; disallowed URL rejected before any request; DNS rebinding blocked at dial time; redirect targets validated; redirect limit; error sanitization (UTF-8, ≤500 runes, blank → `unknown error`); latency rounding helpers |
| `engine_test.go` (7 tests) | `Start` records checks + metrics + gauges; overlapping ticks are skipped; `Stop` waits for an in-flight check and still records it; `Schedule` triggers an immediate check, `Unschedule` removes it; check for a monitor deleted mid-flight is dropped; construction/lifecycle errors (`Start` twice, use after `Stop`); `Stop` honors a canceled context |

The broader verification for this project also covered the API end to end (40/40 checks) and the browser UI end to end (27/27 checks: filters, search, the SSRF error shown inline, add/edit/delete, polling, layout overflow at 375–1920 px, dialog fit). Those are manual/scripted verification runs, not part of `go test`.

## Extending the engine

- **Add or change a blocked range:** edit `disallowedPrefixes` in `internal/monitor/validate.go` (add `netip.MustParsePrefix("x.x.x.x/n")` with a comment; `DisallowedIP` checks the table and then `IsGlobalUnicast()`), add cases to `TestDisallowedIPBoundaries` and `TestValidatorRejectsDisallowedLiteralIPs` in `validate_test.go`, then run `CGO_ENABLED=1 go test ./internal/monitor` and rebuild. No other file hard-codes the ranges.
- **Add a blocked hostname:** add it to `blockedHostnames` in `validate.go` (the `.localhost` suffix rule is separate) and add a case to `TestValidatorRejectsBadURLs`.
- **Change what counts as UP:** the single line `Up: status >= 200 && status <= 399` in `Checker.Check` (`internal/monitor/checker.go`). Timeout/budget default lives in `internal/config/config.go`; request headers, redirect limit (`maxRedirects`), body drain (`maxBodyDrain`) and error cap (`maxErrorLength`) are constants at the top of `checker.go`.
- **Change scheduling behaviour:** the cron expression is built in `Engine.scheduleLocked` (`@every %ds`); the overlap map and immediate triggers are in `trigger`, `Start` and `Schedule` in `internal/monitor/engine.go`.
- **Change demo monitors:** `demoMonitors` in `internal/storage/seed.go` (remember existing databases keep their `demo_seeded` marker).

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| New endpoint stays `PENDING` for more than a few seconds | The immediate check has not finished yet (slow DNS/target, or the server just started), or checks are failing to record — look for `failed to load monitor for check` / `failed to record check` in logs | Wait up to the check timeout (default 5 s); run with `PULSE_LOG_LEVEL=debug`; verify `/healthz` and the SQLite path; refresh the dashboard after the next 10 s poll |
| Endpoint shows DOWN with HTTP 503 (or 4xx/5xx) and no error text | By design: any final `4xx`/`5xx` is DOWN, status code recorded, `error` empty | Check the target yourself; for the demo, `HTTPBin status 503` is intentionally failing — delete it if you want only green rows |
| DOWN with error `request timed out after 5s` and HTTP `—` | Target slower than the timeout (congested `httpbin.org/delay/1`, slow server, blocked egress) | Verify from the same host with `curl -v`; raise `PULSE_CHECK_TIMEOUT` (≤ 10m) and keep it below the monitor interval or ticks overlap and get skipped |
| DOWN with `dial tcp ...`, `no such host`, TLS or connection-refused errors | Real network/DNS/TLS failure, or target blocks the `Pulse-Uptime-Monitor/1.0` User-Agent | Fix the target/URL; read the error line under the check in the inspector; transient httpbin failures are real results |
| DOWN with `redirect blocked: ...` | The URL redirects to a private/blocked target (or redirects more than 5 times → `stopped after 5 redirects`) | Point the monitor at the final public URL; this is SSRF protection working |
| Creating a monitor returns `422` with `url host could not be resolved` | DNS lookup failed during validation (3 s budget) or the name genuinely does not exist | Check the spelling/DNS from the Pulse host; retry; use an IP literal or a hostname that resolves to public addresses only |
| `skipping overlapping check` in debug logs | A tick fired while the previous check for that monitor was still running (timeout > interval or very slow checks) | Raise the interval or lower `PULSE_CHECK_TIMEOUT` |
| Strip is mostly grey / "not enough data" | The 15-minute window needs ~15 minutes of elapsed runtime; fast monitors exceed the 120-check list cap; or JS edits were not rebuilt | Wait ~15 minutes; use intervals ≥ 8 s for a full window; restart/rebuild Pulse after editing `web/js/app.js` |
| Every URL is rejected, even public ones | DNS is broken on the host (all lookups fail → `could not be resolved`) or a misconfigured resolver returns private IPs | Check `nslookup`/`dig` on the machine running Pulse; fix DNS or use a public IP/hostname that resolves publicly |

## Next steps

- **Call the API:** [API reference](03-api-reference.md) · **Watch checks in Prometheus/Grafana:** [Prometheus and Grafana](05-prometheus-grafana.md)
- **Run the stack in Docker:** [Docker and Docker Compose](02-docker-compose.md) · **Run natively:** [Local development](01-local-development.md)
- **Security model, backups and cleanup:** [Operations, security and cleanup](08-operations-security-cleanup.md) · **Do everything in order:** [Complete walkthrough](00-complete-walkthrough.md) · **All guides:** [Documentation index](README.md)
