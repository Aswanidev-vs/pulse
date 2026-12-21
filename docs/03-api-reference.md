# API reference and hands-on guide

Pulse exposes one small, unversioned REST API for everything the dashboard does: creating monitors, reading status and check history, updating, deleting and reading statistics. The same process also serves `/healthz` and `/metrics`.

**Prerequisites:** a running Pulse ([Local development](01-local-development.md) or [Docker Compose](02-docker-compose.md)). Commands run from the project root in Git Bash / Linux / macOS bash; Windows notes are in [§2.1](#21-windows--powershell-notes).

## 1. Conventions

| Topic | Rule |
| --- | --- |
| Base URL (local) | `http://localhost:8080` (also `http://127.0.0.1:8080`). If `PULSE_PORT` is overridden in `.env`, use that host port. |
| Versioning | None. Paths are `/api/...` — there is no `/api/v1` (`/api/v1/monitors` → `404 not_found`). |
| JSON responses | `Content-Type: application/json; charset=utf-8`, `Cache-Control: no-store`; success bodies end with a newline. `DELETE` returns `204` with an empty body and no `Content-Type`. |
| Timestamps | Fixed-width UTC with milliseconds and literal `Z`: `YYYY-MM-DDTHH:MM:SS.sssZ` (e.g. `2026-12-18T17:11:51.455Z`). Storage and JSON use the same format, so lexical order is chronological order. |
| Request bodies | `POST`/`PUT` only: max **64 KiB**, exactly **one JSON object**, unknown fields rejected, field types must match (`interval_seconds` must be a JSON integer). |
| Content-Type | `POST`/`PUT` must send `Content-Type: application/json`; parameters such as `; charset=utf-8` are accepted case-insensitively. Anything else, including no header, is `415`. |
| IDs | Server-generated UUIDs (canonical lowercase 36-character form). `{id}` must parse as a UUID (`400 invalid_id` otherwise); a well-formed but unknown UUID is `404 not_found`. Reuse the exact `id` string the API returned. |
| Auth, rate limits, CORS | **None** — no login, keys, tokens, rate limiting or CORS headers. The dashboard calls the API same-origin with relative paths. Keep Pulse on localhost or behind an authenticating proxy; never expose it directly to the internet ([Operations, security and cleanup](08-operations-security-cleanup.md)). |
| Headers and paths | Every response carries `X-Request-Id` (also in server logs), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer` and a strict `Content-Security-Policy`. Trailing slashes are not redirected (`/api/monitors/` → `404`). |

## 2. Quick start with `curl`

```bash
BASE=http://localhost:8080
```

**1. Health** — `curl -s "$BASE/healthz"` → `200` and `{"status":"ok","version":"dev","time":"2026-12-18T17:11:51.455Z"}` (`version` is `dev` unless built with a version).

**2. List monitors** — `curl -s "$BASE/api/monitors"` → `{"monitors":[...],"generated_at":"..."}`. A fresh database returns `"monitors":[]`; Compose seeds three `httpbin.org` demo monitors unless `PULSE_SEED_DEMO=false`.

**3. Create a monitor** — the immediate check runs asynchronously, so the response is normally still `"status":"pending"`:

```bash
curl -s -i -X POST "$BASE/api/monitors" \
  -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":30}'
```

Checkpoint: `201 Created`, `Location: /api/monitors/<uuid>`, `"status":"pending"`, null `last_*`/`uptime_percent`, `checks_total: 0`, `recent_checks: []`. Capture the ID with `bun` (installed on this machine; `jq` works too):

```bash
ID=$(curl -s "$BASE/api/monitors" \
  | bun -e 'const j = await Bun.stdin.json(); console.log(j.monitors.find(m => m.name === "Example homepage").id)')
# jq: ... | jq -r '.monitors[] | select(.name == "Example homepage") | .id'
```

**4. Wait for the first check** — an unreachable target can take up to the 5-second timeout:

```bash
for i in $(seq 1 10); do
  STATUS=$(curl -s "$BASE/api/monitors/$ID" | bun -e 'const j = await Bun.stdin.json(); console.log(j.status)')
  [ "$STATUS" != "pending" ] && break
  sleep 1
done
echo "status=$STATUS"   # up if example.com is reachable, otherwise down with last_error set
```

**5. Details and checks** — `curl -s "$BASE/api/monitors/$ID"` and `curl -s "$BASE/api/monitors/$ID/checks?limit=5"`. Checkpoint: `last_checked_at`, `last_latency_ms`, `checks_total >= 1` and `recent_checks` (oldest → newest) are populated; `/checks` returns the same data newest first in `{"checks":[...]}`.

**6. Stats** — `curl -s "$BASE/api/stats"` → counts, `overall_uptime_percent`, `avg_latency_ms`, `last_check_at`; metrics that need checks are `null` until one exists.

**7. Update with `PUT`** — full replace: `created_at` stays, `updated_at` moves, check history is kept, the cron entry is replaced and an immediate check starts.

```bash
curl -s -X PUT "$BASE/api/monitors/$ID" -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage (60s)","url":"https://example.com/","interval_seconds":60}'
```

**8. Delete** — `curl -s -i -X DELETE "$BASE/api/monitors/$ID"` → `204 No Content`, empty body; a following `curl -s -i "$BASE/api/monitors/$ID"` → `404 not_found`. All of the monitor's checks are deleted with it.

### 2.1 Windows / PowerShell notes

- **Git Bash (recommended):** the bash commands work as written, including `curl` and `$BASE`.
- **PowerShell / cmd:** `curl` is an alias for `Invoke-WebRequest` in Windows PowerShell 5.1, so call **`curl.exe`**: `curl.exe -s http://localhost:8080/healthz`. Passing JSON quoting to `curl.exe` is fiddly; `Invoke-RestMethod` is easier for mutations:

```powershell
$base = 'http://localhost:8080'
$body = @{ name = 'Example homepage'; url = 'https://example.com/'; interval_seconds = 30 } | ConvertTo-Json
$created = Invoke-RestMethod -Method Post -Uri "$base/api/monitors" -ContentType 'application/json' -Body $body
$created.id
Invoke-RestMethod "$base/api/monitors/$($created.id)" | ConvertTo-Json -Depth 5
Invoke-RestMethod -Method Delete -Uri "$base/api/monitors/$($created.id)"   # 204, no output
```

- `jq` is optional. Where you see `bun -e`, any JSON tool works; `bun` was chosen because it is available on the machine this project was tested on. Plain `grep`/`sed` or reading the JSON by eye also works.

## 3. Endpoints at a glance

| Method | Path | Success | Purpose |
| --- | --- | --- | --- |
| `GET` | `/api/monitors` | `200` | All monitors as `MonitorView`, each with up to 120 `recent_checks` |
| `POST` | `/api/monitors` | `201` + `Location` | Create; schedules the monitor and triggers an immediate check |
| `GET` | `/api/monitors/{id}` | `200` | One `MonitorView` |
| `PUT` | `/api/monitors/{id}` | `200` | Full replace of `name`, `url`, `interval_seconds`; reschedules + immediate check |
| `DELETE` | `/api/monitors/{id}` | `204` | Delete monitor + checks (cascade); unschedule |
| `GET` | `/api/monitors/{id}/checks?limit=50` | `200` | Check history, newest first (`limit` 1–200) |
| `GET` | `/api/stats` | `200` | Global counts, uptime, average latency, last check time |
| `GET` | `/healthz` | `200` / `503` | Liveness + SQLite ping |
| `GET` | `/metrics` | `200` | Prometheus text exposition ([guide 05](05-prometheus-grafana.md)) |

All `/api/...` routes — including `404` and `405` — return JSON errors. The dashboard uses only these endpoints: `GET /api/monitors` and `GET /api/stats` every 10 s, `GET /api/monitors/{id}/checks?limit=20` for the selected monitor, and `POST`/`PUT`/`DELETE` for edits. Fields it reads: `generated_at`; each monitor's `id`, `name`, `url`, `interval_seconds`, `status`, `last_checked_at`, `last_status_code`, `last_latency_ms`, `last_error`, `uptime_percent`, `checks_total`, `checks_up`, `recent_checks` (plus `checked_at`, `status`, `status_code`, `latency_ms`, `error` inside checks); and stats `total_monitors`, `up`, `down`, `total_checks`, `up_checks`, `overall_uptime_percent`.

## 4. Endpoint reference

### 4.1 `GET /api/monitors`

- **Returns:** every monitor ordered by `created_at ASC, id ASC`. Each `MonitorView` includes all-time totals and up to 120 `recent_checks` in **oldest → newest** order. All reads share one read-only transaction, so the list is a consistent snapshot.
- **`generated_at`:** server time when the response was built (truncated to ms). The dashboard uses it as the shared "now" for every 15-minute strip.
- **Status codes:** `200`, `500 internal_error`.

```bash
curl -s "$BASE/api/monitors"
```

```json
{
  "monitors": [
    {
      "id": "a88605cb-c342-495b-a637-8fde38b828d3",
      "name": "Example homepage",
      "url": "https://example.com/",
      "interval_seconds": 30,
      "created_at": "2026-12-18T17:11:51.623Z",
      "updated_at": "2026-12-18T17:11:51.623Z",
      "status": "up",
      "last_checked_at": "2026-12-18T17:11:51.651Z",
      "last_status_code": 200,
      "last_latency_ms": 27.5,
      "last_error": "",
      "uptime_percent": 100,
      "checks_total": 1,
      "checks_up": 1,
      "recent_checks": [
        {"id": 3, "monitor_id": "a88605cb-c342-495b-a637-8fde38b828d3", "checked_at": "2026-12-18T17:11:51.651Z", "status": "up", "status_code": 200, "latency_ms": 27.5, "error": ""}
      ]
    }
  ],
  "generated_at": "2026-12-18T17:11:55.558Z"
}
```

### 4.2 `POST /api/monitors`

- **Body:** one JSON object with `name` (required), `url` (required) and optional integer `interval_seconds`. Omitted, `null` or `0` uses the configured default (30). See [§6](#6-validation-rules).
- **Side effects:** inserts the monitor; the engine adds an `@every <interval_seconds>s` cron entry and triggers a check immediately (asynchronously; skipped if a check for that monitor is already running). Duplicate names and duplicate URLs are allowed.
- **Status codes:** `201` + `Location: /api/monitors/{id}`; `400 invalid_json`; `415 unsupported_media_type`; `422 validation_error`; `500 internal_error`.
- **Order:** content type → body decode → field validation → insert.

```bash
curl -s -i -X POST "$BASE/api/monitors" -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":30}'
```

Pending response body (what a fresh monitor always looks like):

```json
{"id":"a88605cb-c342-495b-a637-8fde38b828d3","name":"Example homepage","url":"https://example.com/","interval_seconds":30,"created_at":"2026-12-18T17:11:51.623Z","updated_at":"2026-12-18T17:11:51.623Z","status":"pending","last_checked_at":null,"last_status_code":null,"last_latency_ms":null,"last_error":"","uptime_percent":null,"checks_total":0,"checks_up":0,"recent_checks":[]}
```

For a deliberately failing monitor, `https://httpbin.org/status/503` returns HTTP 503 (DOWN with `status_code: 503`, `error: ""`).

### 4.3 `GET /api/monitors/{id}`

- **Returns:** one `MonitorView` (same shape as in 4.1) or an error.
- **Status codes:** `200`; `400 invalid_id`; `404 not_found`; `500 internal_error`.

```bash
curl -s "$BASE/api/monitors/$ID"
```

Excerpts after a check has run — HTTP 503 (server answered, so `error` is empty):

```json
{"status":"down","last_checked_at":"2026-12-18T17:14:02.140Z","last_status_code":503,"last_latency_ms":142.7,"last_error":"","uptime_percent":50}
```

Timeout or network failure (`status_code` null, `last_error` non-empty):

```json
{"status":"down","last_checked_at":"2026-12-18T17:14:07.391Z","last_status_code":null,"last_latency_ms":5000.3,"last_error":"request timed out after 5s","uptime_percent":50}
```

### 4.4 `PUT /api/monitors/{id}`

- **Body:** same schema and rules as `POST`. This is a **full replace**, not a patch: if `interval_seconds` is omitted, `null` or `0`, it resets to the default (30) — the old interval is not kept.
- **Effects:** `created_at` is preserved, `updated_at` is refreshed, existing checks are kept, the cron entry is replaced and an immediate check is triggered. The response is loaded right after rescheduling, so it may still show the previous `last_*` values until the async check finishes; re-fetch to see the result.
- **Status codes:** `200`; `400 invalid_id`; `400 invalid_json`; `404 not_found`; `415 unsupported_media_type`; `422 validation_error`; `500 internal_error`.
- **Order:** path UUID → content type → body decode → field validation → monitor exists / update. A malformed UUID wins over a bad body.

```bash
curl -s -X PUT "$BASE/api/monitors/$ID" -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage (60s)","url":"https://example.com/","interval_seconds":60}'
```

Checkpoint: `200 OK` with the updated `MonitorView` (`interval_seconds: 60`, new `updated_at`, same `id` and `created_at`). Unknown UUID with a valid body → `404`.

### 4.5 `DELETE /api/monitors/{id}`

- **Effects:** deletes the monitor; `ON DELETE CASCADE` removes all its checks in the same statement; the engine removes the cron entry; the API refreshes the `pulse_monitor_up` / `pulse_monitors_total` gauges from storage. A check already in flight is not cancelled — when it finishes its result is dropped because the monitor no longer exists. History cannot be recovered.
- **Status codes:** `204` (empty body); `400 invalid_id`; `404 not_found`; `500 internal_error`.

```bash
curl -s -i -X DELETE "$BASE/api/monitors/$ID"
```

Checkpoint: `204 No Content`; a repeated `DELETE` or a `GET` returns `404 not_found`. Re-adding the same URL creates a new UUID with empty history.

### 4.6 `GET /api/monitors/{id}/checks?limit=50`

- **Query:** `limit` optional integer `1..200`, default `50`; empty (`?limit=`) = default. `0`, `201`, `-1`, `abc`, `1.5` and overflow are rejected.
- **Returns:** `{"checks":[CheckView...]}` ordered newest first (`checked_at DESC, id DESC`). `[]` (not `null`) for a pending monitor. This is the full stored history, not just the 120 checks in `recent_checks`.
- **Status codes:** `200`; `400 invalid_id`; `422 validation_error` (`fields.limit`); `404 not_found`; `500 internal_error`.
- **Order:** UUID → `limit` → monitor existence. A bad limit on an unknown UUID returns `422`; a valid limit on an unknown UUID returns `404`.

```bash
curl -s "$BASE/api/monitors/$ID/checks?limit=2"
```

```json
{
  "checks": [
    {"id": 4, "monitor_id": "d4d3bb89-d0f4-4ed9-aabb-9b9ac1239698", "checked_at": "2026-12-18T17:12:55.307Z", "status": "up", "status_code": 200, "latency_ms": 94.4, "error": ""},
    {"id": 1, "monitor_id": "d4d3bb89-d0f4-4ed9-aabb-9b9ac1239698", "checked_at": "2026-12-18T17:12:52.471Z", "status": "up", "status_code": 200, "latency_ms": 125.6, "error": ""}
  ]
}
```

Invalid limit response:

```json
{"error":{"code":"validation_error","message":"invalid query parameter","fields":{"limit":"limit must be an integer between 1 and 200"}}}
```

### 4.7 `GET /api/stats`

- **Returns:** global aggregates across all monitors from one read-only transaction: monitor counts by latest check state, all-time check counts, overall uptime, average latency and latest check time.
- **Status codes:** `200`; `500 internal_error`.

```bash
curl -s "$BASE/api/stats"
```

Empty database:

```json
{"total_monitors":0,"up":0,"down":0,"pending":0,"overall_uptime_percent":null,"total_checks":0,"up_checks":0,"down_checks":0,"avg_latency_ms":null,"last_check_at":null}
```

Populated example (illustrative values):

```json
{
  "total_monitors": 3, "up": 2, "down": 1, "pending": 0,
  "overall_uptime_percent": 97.7, "total_checks": 130, "up_checks": 127, "down_checks": 3,
  "avg_latency_ms": 321.4, "last_check_at": "2026-12-18T17:14:02.140Z"
}
```

Checkpoint: `total_monitors = up + down + pending` and `total_checks = up_checks + down_checks`; `up`/`down`/`pending` reflect each monitor's **latest** check.

### 4.8 `GET /healthz`

- **Purpose:** liveness/readiness probe used by Docker, ECS and the ALB; pings SQLite with a 2-second timeout. `Cache-Control: no-store`.
- **Responses:** `200` → exactly `{"status":"ok","version":"<version>","time":"<timestamp>"}` (version from `-X main.version`, default `dev`, Compose passes `${PULSE_VERSION:-dev}`). `503` → exactly `{"status":"degraded"}` (not the error envelope) when the database ping fails. Only `GET` is supported.

```bash
curl -s -i "$BASE/healthz"
# HTTP/1.1 200 OK ... {"status":"ok","version":"dev","time":"2026-12-18T17:11:51.455Z"}
```

### 4.9 `GET /metrics`

- **Purpose:** Prometheus text exposition (plain text, not JSON) from a private registry containing the Pulse collectors plus Go runtime (`go_*`) and process (`process_*`) collectors. Scrapes have a 10-second timeout and use `ContinueOnError`, so a misbehaving collector produces partial output with an error comment instead of an empty response.
- **Not instrumented:** scrapes of `/metrics` and static dashboard assets never appear in the HTTP request metrics. `Cache-Control: no-store`.

```bash
curl -s "$BASE/metrics" | grep '^pulse_'
```

With an empty database, `/metrics` already contains `pulse_uptime_checks_total{result="up"} 0`, `pulse_uptime_checks_total{result="down"} 0`, `pulse_uptime_check_failures_total 0`, `pulse_monitor_up 0` and `pulse_monitors_total 0`; HTTP series appear after API/health traffic. Full metric reference and PromQL: [Prometheus and Grafana](05-prometheus-grafana.md).

## 5. Data model reference

### 5.1 `MonitorView`

| Field | Type | Null? | Meaning |
| --- | --- | --- | --- |
| `id` | string (UUID) | no | Server-generated monitor ID |
| `name` | string | no | Trimmed display name (1–80 Unicode code points) |
| `url` | string | no | Trimmed, validated target URL |
| `interval_seconds` | integer | no | Seconds between scheduled checks |
| `created_at` | timestamp | no | Creation time; never changes |
| `updated_at` | timestamp | no | Last `PUT` time (equals `created_at` until updated) |
| `status` | `"up"` \| `"down"` \| `"pending"` | no | Derived from the latest check; `pending` = no checks |
| `last_checked_at` | timestamp | yes | Completion time of the latest check; `null` while pending |
| `last_status_code` | integer | yes | Final HTTP status of the latest check; `null` on transport failure or while pending |
| `last_latency_ms` | number | yes | Latest check duration in ms, 1 decimal; `null` while pending |
| `last_error` | string | no | `""` unless the latest check failed below HTTP; failure text (max 500 runes) |
| `uptime_percent` | number | yes | All-time `checks_up / checks_total * 100`, 1 decimal; `null` while pending |
| `checks_total` | integer | no | All-time recorded checks |
| `checks_up` | integer | no | All-time checks with `status: "up"` |
| `recent_checks` | `CheckView[]` | no | Up to **120** newest checks, **oldest → newest**; `[]` while pending |

### 5.2 `CheckView`

| Field | Type | Null? | Meaning |
| --- | --- | --- | --- |
| `id` | integer | no | SQLite auto-increment check ID (unique across monitors) |
| `monitor_id` | string (UUID) | no | Owning monitor |
| `checked_at` | timestamp | no | Probe completion time (UTC, ms) |
| `status` | `"up"` \| `"down"` | no | Probe result |
| `status_code` | integer | yes | Final HTTP status after redirects; `null` when no HTTP response arrived |
| `latency_ms` | number | no | Probe duration in ms, 1 decimal, minimum `0.1` |
| `error` | string | no | `""` for UP and HTTP 4xx/5xx DOWN; non-empty reason for timeout/DNS/dial/TLS/redirect/blocked failures |

### 5.3 `GET /api/stats` fields

| Field | Type | Null? | Meaning |
| --- | --- | --- | --- |
| `total_monitors` | integer | no | Number of monitors |
| `up` / `down` / `pending` | integer | no | Monitors whose latest check is UP / DOWN / none yet |
| `overall_uptime_percent` | number | yes | `up_checks / total_checks * 100`, 1 decimal; `null` when no checks |
| `total_checks` / `up_checks` / `down_checks` | integer | no | All-time check counts |
| `avg_latency_ms` | number | yes | Mean `latency_ms` over all checks, 1 decimal; `null` when no checks |
| `last_check_at` | timestamp | yes | Most recent `checked_at` across all checks; `null` when no checks |

## 6. Validation rules

Field failures return `422 validation_error` with a `fields` map; all invalid fields are reported together (empty `{}` reports both `name` and `url`). Shape/format problems are rejected earlier as `415` or `400 invalid_json`.

| Input | Rule | Error |
| --- | --- | --- |
| `Content-Type` | Media type `application/json` (parameters allowed) | `415 unsupported_media_type` — `"Content-Type must be application/json"` |
| Body | Non-empty, ≤ 64 KiB, one JSON object, only `name`/`url`/`interval_seconds`, correct JSON types | `400 invalid_json` (messages in [§7](#7-errors)) |
| `name` | Required after trimming; 1–80 Unicode code points (runes: 80 `é` pass, 81 fail) | `fields.name`: `"name is required"` or `"name must be 80 characters or fewer"` |
| `url` | Required after trimming; ≤ 2048 chars; no spaces, tabs, newlines or backslashes; scheme `http`/`https`; host required; no credentials; port `1–65535` if present; no statically blocked hostnames; IP literals must be public unicast; hostnames must resolve (blocking lookup, 3 s timeout) to **only** public unicast addresses | `fields.url`: `"url is required"` or the validator message, e.g. `"url scheme must be http or https"`, `"url must not include credentials"`, `"url host is not allowed"`, `"url host must be a public internet address"`, `"url host resolves to a non-public address"`, `"url host could not be resolved"` |
| `interval_seconds` | Optional JSON integer; omitted/`null`/`0` → default interval; otherwise between configured min and max (defaults `5..86400`). Non-integers (`30.5`, `"30"`) are JSON type errors | `fields.interval_seconds`: `"interval_seconds must be between 5 and 86400"` (numbers show configured min/max); wrong type → `400 invalid_json` |
| `{id}` | Must parse as a UUID | `400 invalid_id` — `"monitor id must be a valid UUID"` |
| `limit` | Optional integer `1..200`; absent/empty → 50 | `422 validation_error` — `fields.limit`: `"limit must be an integer between 1 and 200"` |

**URL policy in one line:** public `http`/`https` URLs only, no credentials, and no loopback, private, link-local/metadata, CGNAT, multicast or special-use/reserved destinations. There is no API or environment switch to allow private targets (the bypass exists only for Go tests). How validation, dial-time IP pinning and redirect re-checks work is covered in [Monitoring and SSRF](04-monitoring-and-ssrf.md).

## 7. Errors

Every `/api/...` error uses one envelope; `fields` is omitted when there are no field errors. Branch on `code` and `fields` keys, not on prose.

```json
{"error":{"code":"validation_error","message":"monitor validation failed","fields":{"name":"name is required","url":"url host must be a public internet address","interval_seconds":"interval_seconds must be between 5 and 86400"}}}
```

| HTTP | `code` | Actual `message` | Trigger |
| --- | --- | --- | --- |
| `400` | `invalid_json` | `"request body must not be empty"` · `"request body is not valid JSON"` · `"request body must be a JSON object"` · `"request body contains an unknown field; allowed fields are name, url and interval_seconds"` · `"request body must contain a single JSON object"` · `"request body must not exceed 64 KiB"` | Empty, malformed, > 64 KiB, trailing value/text, `null`, wrong shape or field type, unknown field |
| `400` | `invalid_id` | `"monitor id must be a valid UUID"` | `{id}` on any monitor route is not a parseable UUID |
| `404` | `not_found` | `"resource not found"` | Unknown monitor UUID, or unknown `/api...` path (`/api`, `/api/v1/monitors`, `/api/monitors/`, `/api/nope`) |
| `405` | `method_not_allowed` | `"method not allowed"` | Unsupported method on an existing API route (e.g. `PATCH /api/monitors`, `POST /api/stats`, `PUT /api/monitors`, `POST /api/monitors/{id}`, `HEAD /api/stats`) |
| `415` | `unsupported_media_type` | `"Content-Type must be application/json"` | `POST`/`PUT` without JSON content type |
| `422` | `validation_error` | `"monitor validation failed"` or `"invalid query parameter"` | Field validation failed; details in `fields` (`name`, `url`, `interval_seconds`, `limit`) |
| `500` | `internal_error` | `"internal server error"` | Unexpected DB error or recovered panic; cause is logged with the request ID, never returned |
| `503` | — | Body `{"status":"degraded"}` (no envelope) | `/healthz` only: SQLite ping failed or exceeded 2 s |

More real envelopes:

```json
{"error":{"code":"invalid_json","message":"request body contains an unknown field; allowed fields are name, url and interval_seconds"}}
{"error":{"code":"invalid_json","message":"request body must be a JSON object"}}
{"error":{"code":"invalid_id","message":"monitor id must be a valid UUID"}}
{"error":{"code":"not_found","message":"resource not found"}}
{"error":{"code":"method_not_allowed","message":"method not allowed"}}
{"error":{"code":"unsupported_media_type","message":"Content-Type must be application/json"}}
{"error":{"code":"internal_error","message":"internal server error"}}
```

## 8. Edge cases and behavior notes

| Case | What Pulse does |
| --- | --- |
| Bad UUID on any `{id}` route | `400 invalid_id`, no `fields`. For `PUT` the UUID is checked before content type/body. |
| Valid but unknown UUID | `404 not_found` on `GET`, `PUT`, `DELETE` and `GET .../checks`. |
| Unknown `/api` route or trailing slash | `404 not_found` JSON; no redirects. |
| Wrong method on a known API route | `405` JSON envelope with `code: "method_not_allowed"`. Only the listed methods exist — no implicit `HEAD`/`OPTIONS` on `/api/...`. |
| `POST /healthz` or `POST /metrics` | `405` plain text from the router (not the JSON envelope). |
| Empty body (`application/json`) | `400 invalid_json` — `"request body must not be empty"`. |
| Body `null` | `400 invalid_json` — `"request body must be a JSON object"`. |
| Body `[]`, `"hello"`, malformed JSON | `400 invalid_json` — `"request body is not valid JSON"`. |
| Wrong field type (`"interval_seconds":"30"`, `30.5`) | `400 invalid_json` — `"request body is not valid JSON"`. |
| Unknown field (`"enabled":true`) | `400 invalid_json` with the allowed-fields message. |
| Two JSON objects or trailing garbage | `400 invalid_json` — `"request body must contain a single JSON object"`. |
| Missing or non-JSON `Content-Type` | `415` before the body is read; `application/json; charset=utf-8` is accepted. |
| Body > 64 KiB | `400 invalid_json` — `"request body must not exceed 64 KiB"`. |
| Duplicate name or duplicate URL | Allowed; each monitor gets its own UUID and checks independently. |
| `PUT` without `interval_seconds` (or `0`/`null`) | Resets to the default (30); full replace. Changing only the name still re-validates the URL and reschedules. |
| `DELETE` while a check is in flight | The check is not cancelled; its result is dropped when recording, so it never reappears. |
| Scheduler error during create/update/delete | Logged as a warning; the HTTP request still succeeds with its normal status and the database change stands. |
| Invalid `limit` on unknown monitor | `422` first (`fields.limit`), because limit is validated before existence. |
| Unresolvable hostname | `422` with `fields.url = "url host could not be resolved"`. |
| HTTP 4xx/5xx answer | DOWN with `status_code` set and `error: ""`. |
| Timeout / DNS / dial / TLS / blocked target / > 5 redirects | DOWN with `status_code: null` and non-empty `error` (e.g. `"request timed out after 5s"`, `"redirect blocked: ..."`, `"blocked: ..."`). |
| `recent_checks` vs `/checks` | `recent_checks` = max 120, oldest → newest, embedded in each monitor; `/checks` = newest first, `limit` 1–200, full history. |
| Dashboard strip | Not an API field: the browser builds 30 × 30-second buckets (15 minutes) from `generated_at`. Any DOWN check → DOWN bucket, else any UP → UP, else empty. |

## 9. Status, uptime and check semantics

- **UP** — final HTTP response with status `200–399` within the check timeout (default `5s`, `PULSE_CHECK_TIMEOUT`). Redirects are followed up to 5 times and every target is re-validated. The probe sends `GET` with `User-Agent: Pulse-Uptime-Monitor/1.0`, drains up to 1 MiB of body, and records the final status code.
- **DOWN** — HTTP `4xx`/`5xx` (`status_code` set, `error: ""`), or a failure below HTTP: timeout, DNS, connection/TLS, redirect limit, blocked destination (`status_code: null`, non-empty `error`, truncated to 500 runes).
- **pending** — no checks recorded yet: `last_checked_at`, `last_status_code`, `last_latency_ms`, `uptime_percent` are `null`; totals are `0`; `recent_checks` is `[]`.
- **Latency** — wall-clock probe duration rounded to 0.1 ms, minimum 0.1; a timeout reports roughly the timeout value.
- **Uptime** — all-time `checks_up / checks_total * 100`, rounded to 1 decimal (`null` until the first check). The API has no time windows; windowed rates live in Prometheus.
- **Scheduling** — create/update triggers an immediate check, then cron runs it `@every <interval_seconds>s`. At most one check per monitor runs at a time; a trigger while one is running is skipped, not queued. On startup every persisted monitor is scheduled and checked immediately.

## 10. Test the API from scratch

```bash
#!/usr/bin/env bash
set -euo pipefail
BASE="${BASE:-http://localhost:8080}"
# Dotted-path JSON extractor, e.g. `jget monitors.0.id`. jq alternative: jget() { jq -r ".$1"; }
jget() { bun -e 'const j = await Bun.stdin.json(); const v = process.argv[1].split(".").reduce((o, k) => o?.[k], j); console.log(typeof v === "object" ? JSON.stringify(v) : v);' "$1"; }

echo "1) Health: $(curl -s "$BASE/healthz" | jget status)"                       # ok
CREATED=$(curl -s -X POST "$BASE/api/monitors" -H 'Content-Type: application/json' \
  -d '{"name":"Script check","url":"https://example.com/","interval_seconds":15}')
echo "2) Created: status=$(printf '%s' "$CREATED" | jget status)"                 # pending
ID=$(printf '%s' "$CREATED" | jget id); echo "   ID=$ID"
for i in $(seq 1 10); do
  STATUS=$(curl -s "$BASE/api/monitors/$ID" | jget status)
  [ "$STATUS" != "pending" ] && break
  sleep 1
done
echo "3) After first check: status=$STATUS"                                       # up (if example.com reachable)
echo "4) Newest check: $(curl -s "$BASE/api/monitors/$ID/checks?limit=3" | jget checks.0.status)"
echo "5) Stats total_monitors: $(curl -s "$BASE/api/stats" | jget total_monitors)"
echo "6) PUT interval=60 -> $(curl -s -X PUT "$BASE/api/monitors/$ID" -H 'Content-Type: application/json' \
  -d '{"name":"Script check (updated)","url":"https://example.com/","interval_seconds":60}' | jget interval_seconds)"
echo "7) DELETE: HTTP $(curl -s -o /dev/null -w '%{http_code}' -X DELETE "$BASE/api/monitors/$ID")"    # 204
echo "8) GET after delete: HTTP $(curl -s -o /dev/null -w '%{http_code}' "$BASE/api/monitors/$ID")"    # 404
```

Actual output from a local run (example.com was reachable):

```text
1) Health: ok
2) Created: status=pending
   ID=a9321626-5ffe-4d26-bdc3-283b44ec12c5
3) After first check: status=up
4) Newest check: up
5) Stats total_monitors: 1
6) PUT interval=60 -> 60
7) DELETE: HTTP 204
8) GET after delete: HTTP 404
```

Error paths worth trying:

```bash
curl -s -X POST "$BASE/api/monitors" -H 'Content-Type: application/json' \
  -d '{"name":"","url":"http://127.0.0.1:8080/healthz","interval_seconds":1}'   # 422 validation_error (3 fields)
curl -s -X POST "$BASE/api/monitors" -H 'Content-Type: text/plain' -d '{}'        # 415 unsupported_media_type
curl -s -X POST "$BASE/api/monitors" -H 'Content-Type: application/json' \
  -d '{"name":"x","url":"https://example.com/","enabled":true}'                  # 400 invalid_json (unknown field)
curl -s "$BASE/api/monitors/not-a-uuid"; echo                                   # 400 invalid_id
curl -s "$BASE/api/nope"; echo                                                  # 404 not_found
curl -s -X PATCH "$BASE/api/monitors"; echo                                     # 405 method_not_allowed
```

## Related guides

[Monitoring and SSRF](04-monitoring-and-ssrf.md) · [Prometheus and Grafana](05-prometheus-grafana.md) · [Docker Compose](02-docker-compose.md) · [Operations, security and cleanup](08-operations-security-cleanup.md) · [Documentation index](README.md) · [README](../README.md)
