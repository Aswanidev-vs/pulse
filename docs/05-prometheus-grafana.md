# Prometheus and Grafana guide

This guide covers the local observability half of Pulse: the metrics the Go app exposes at `/metrics`, how Prometheus scrapes and stores them, how to query them with PromQL, and how Grafana loads the provisioned datasource and 12-panel dashboard from files. Everything here runs locally with `docker compose` — no AWS account is needed. The AWS section at the end explains why Prometheus and Grafana are **not** deployed in AWS and how `/metrics` is protected there.

**What you will learn:** the exact Pulse metric names, types, labels and buckets; how to scrape and explore them with Prometheus; a PromQL cookbook with expected values for the three seeded demo monitors; how Grafana provisioning works; how to verify, customize and troubleshoot the dashboard; and the security posture (loopback-only locally, ALB allowlist in AWS).

> **Prerequisites:** Docker running and the Compose stack from [Docker Compose](02-docker-compose.md). Commands run from the project root in Git Bash / Linux / macOS bash. On Windows PowerShell use `curl.exe` instead of `curl`.

---

## 1. How observability fits together locally

```text
Browser ──► http://localhost:8080 ──► Pulse (Go) ──► SQLite (pulse-data)
                                          │
                                          │ GET /metrics  (Prometheus scrapes every 5 s)
                                          ▼
                 Prometheus  http://127.0.0.1:9090  ──stores──► prometheus-data volume
                                          ▲
                                          │ PromQL via datasource uid: pulse-prometheus
                                          │ (server-side proxy: http://prometheus:9090)
                 Grafana     http://127.0.0.1:3000  ◄── your browser (login required)
```

1. **Pulse** handles checks and API requests and updates in-memory Prometheus collectors. On startup the engine loads monitors from SQLite, schedules them, triggers an immediate check for each and refreshes the monitor gauges from the database.
2. **Prometheus** scrapes `http://pulse:8080/metrics` over the Compose network every 5 seconds (`scrape_timeout: 4s`) and stores samples in the `prometheus-data` volume.
3. **Grafana** loads its datasource `Prometheus` (uid `pulse-prometheus`, URL `http://prometheus:9090`) and dashboard `pulse-overview` from provisioned files. The browser only talks to Grafana; Grafana's server queries Prometheus. The dashboard refreshes every 10 seconds with a default range of the last hour.
4. **Scope:** the dashboard uses `pulse_*` metrics only. The 15-minute rhythm strip on the Pulse dashboard is computed in the browser from `/api/monitors` and is **not** a Prometheus metric.

---

## 2. Quick start

1. Create your local env file and change the Grafana password (and any busy ports):

```bash
cp .env.example .env
# edit .env: GRAFANA_ADMIN_PASSWORD=...   optional: GRAFANA_PORT=13001, PROMETHEUS_PORT=9091, PULSE_PORT=8081
```

> **Port 3000 may already be in use.** On the machine this project was tested on, port 3000 was occupied by another program, so Grafana was run with `GRAFANA_PORT=13001` in `.env` (`http://localhost:13001`). Any free port works.

2. Start the stack and wait for health:

```bash
docker compose up -d --build
docker compose ps
```

3. Checkpoints:

| Service | URL | Healthy when |
| --- | --- | --- |
| Pulse | <http://localhost:8080> | `docker compose ps` shows `healthy` (`/healthz`) |
| Prometheus | <http://localhost:9090> (or `PROMETHEUS_PORT`) | `healthy` (`wget /-/healthy`) |
| Grafana | <http://localhost:3000> (or `GRAFANA_PORT`) | `healthy` (`/api/health`); **first start can take up to ~2 minutes** while the database initializes |

If you changed ports, confirm the host bindings with `docker compose port grafana 3000`, `docker compose port prometheus 9090` and `docker compose port pulse 8080`.

4. Open Prometheus → **Status → Targets**: the `pulse` target (`http://pulse:8080/metrics`) should be **UP**.
5. Open Grafana, log in with `GRAFANA_ADMIN_USER` / `GRAFANA_ADMIN_PASSWORD` from `.env` (defaults `admin` / `pulse-local-admin`), then open **Dashboards → Pulse → Pulse / HTTP uptime and API** (Compose also sets this dashboard file as the home dashboard path).
6. Checkpoint: with the three demo monitors and `httpbin.org` reachable, the top row shows **Endpoint availability 66.7 %**, **Monitors up 2**, **Monitors total 3**; the time-series panels fill in after 15–60 seconds. Give rates at least a minute to settle.

---

## 3. Metrics reference

All Pulse metrics are registered on a **private** Prometheus registry (`internal/metrics/metrics.go`) together with the standard Go runtime collector (`go_*`) and process collector (`process_*`). `/metrics` is served by `promhttp` with a 10-second timeout and `ContinueOnError`.

| Metric | Type | Labels | Meaning | When it changes | Cardinality notes |
| --- | --- | --- | --- | --- | --- |
| `pulse_http_requests_total` | counter | `method`, `route`, `status` | Instrumented HTTP requests (API + health only) | +1 when an instrumented request finishes | `method` is one of `GET POST PUT DELETE PATCH HEAD OPTIONS OTHER`; `route` is the chi pattern (e.g. `/api/monitors/{id}`) or `unmatched`; `status` is a 3-digit string |
| `pulse_http_request_duration_seconds` | histogram | `method`, `route` | Duration of those requests, in seconds | Observed with every instrumented request | Same bounded `method`/`route` labels; buckets below |
| `pulse_uptime_checks_total` | counter | `result` (`up` \| `down`) | Uptime checks observed, by result | +1 per check outcome the engine observes | Both `up` and `down` series are pre-initialized to `0`, so they exist from process start |
| `pulse_uptime_check_failures_total` | counter | — | Failed uptime checks | +1 whenever a check result is `down` (same event as `result="down"`) | No labels |
| `pulse_uptime_check_duration_seconds` | histogram | — | End-to-end probe duration in seconds | Observed with every check outcome | Buckets below; value is the measured check latency (ms → seconds), not just Go processing time |
| `pulse_monitor_up` | gauge | — | Number of monitors whose **latest** recorded check is UP | Set from DB stats after engine start, schedule/update, each completed check, and deletes | No labels; value can lag a few seconds behind an in-flight check |
| `pulse_monitors_total` | gauge | — | Number of registered monitors | Same refresh points as `pulse_monitor_up` | No labels |

**Histogram buckets**

- `pulse_http_request_duration_seconds`: `0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5` (plus implicit `+Inf`).
- `pulse_uptime_check_duration_seconds`: `0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10` (plus implicit `+Inf`).

**Important details**

- **HTTP instrumentation covers only `/api...` and `/healthz`.** Static dashboard files and `/metrics` scrapes are skipped entirely, so scraper traffic never inflates `pulse_http_requests_total`. Unknown paths under `/api` (404) and wrong methods (405) *are* counted, with `route="unmatched"` when no route pattern matched. Raw paths, monitor IDs, URLs and arbitrary methods never appear as labels.
- **Check metrics and storage.** A check that is recorded normally increments `pulse_uptime_checks_total` and (if down) `pulse_uptime_check_failures_total`, observes `pulse_uptime_check_duration_seconds`, and refreshes the gauges. A check whose monitor was deleted mid-flight is dropped without counting. If writing the check to SQLite fails for another reason, the error is logged and the result is still observed.
- **Check duration is observed for UP and DOWN results alike** (including timeouts, which land near the timeout value, default 5 s). `pulse_uptime_check_failures_total` is the failure side used by the dashboard's "failed" series.
- **Counters reset when the Pulse process restarts** because they live in memory. Prometheus handles counter resets in `rate()`/`increase()`; SQLite history and `/api/stats` are unaffected. Prometheus's stored samples survive a restart via the `prometheus-data` volume.
- **Gauges vs API counts:** after a check, `pulse_monitor_up` and `pulse_monitors_total` come from the same storage statistics that `/api/stats` uses (`up` and `total_monitors`).

**Inspect a scrape locally**

```bash
curl -s http://localhost:8080/metrics | grep '^# HELP pulse_'
curl -s http://localhost:8080/metrics | grep '^pulse_' | head -n 20
curl -s http://localhost:8080/metrics | grep -E '^pulse_(monitor_up|monitors_total|uptime_checks_total|uptime_check_failures_total)'
```

On an empty database in a brand-new process, the last command shows zero-initialized values, for example:

```text
pulse_monitor_up 0
pulse_monitors_total 0
pulse_uptime_check_failures_total 0
pulse_uptime_checks_total{result="down"} 0
pulse_uptime_checks_total{result="up"} 0
```

With the demo monitors seeded, `pulse_monitors_total` is already `3` right after startup while `pulse_monitor_up` starts at `0` and rises to `2` as the first checks finish.

`curl -s http://localhost:8080/metrics` also works from inside the Pulse container: `docker compose exec pulse curl -s http://127.0.0.1:8080/metrics | grep '^pulse_'`.

---

## 4. Prometheus configuration and targets

`deploy/prometheus/prometheus.yml` is mounted read-only into the container at `/etc/prometheus/prometheus.yml`:

```yaml
global:
  scrape_interval: 5s        # each target is scraped every 5 seconds
  evaluation_interval: 15s   # rule evaluation cadence (no rule files are configured)
  scrape_timeout: 4s

scrape_configs:
  - job_name: pulse
    metrics_path: /metrics
    static_configs:
      - targets:
          - pulse:8080       # Compose service name + container port (NOT localhost)
```

- **Why `pulse:8080`?** Prometheus runs in its own container; `pulse` is the Compose service DNS name. `localhost:8080` inside the Prometheus container would point at Prometheus itself.
- **Container flags** (`docker-compose.yml`): `--config.file=/etc/prometheus/prometheus.yml`, `--storage.tsdb.path=/prometheus` backed by the `prometheus-data` volume, and `--web.enable-lifecycle`, which enables `POST /-/reload`.
- **Port:** published only on `127.0.0.1:${PROMETHEUS_PORT:-9090}:9090`.
- **Healthcheck:** `wget -q --spider http://127.0.0.1:9090/-/healthy` (the Prometheus image is BusyBox-based and has `wget`, not `curl`).

**Verify targets** in the UI (<http://localhost:9090/targets>) or via the API:

```bash
curl -s http://localhost:9090/api/v1/targets | grep -o '"health":"[^"]*"' | head -n 1   # "health":"up"
curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=up{job="pulse"}'  # value "1"
```

**Add a scrape target and reload**

1. Edit `deploy/prometheus/prometheus.yml` and add another entry under `scrape_configs`, for example:

```yaml
  - job_name: my-service
    metrics_path: /metrics
    static_configs:
      - targets: ["my-service:9100"]   # must be resolvable/reachable from the Prometheus container
```

2. Validate the file inside the container (bundled `promtool`):

```bash
docker compose exec prometheus promtool check config /etc/prometheus/prometheus.yml
```

3. Reload without restarting (works because of `--web.enable-lifecycle`):

```bash
curl -s -i -X POST http://127.0.0.1:9090/-/reload     # HTTP/1.1 200 OK
# or: docker compose restart prometheus
```

4. Refresh `/targets` and confirm the new target appears. If the new target is DOWN, check that the host:port is reachable from inside the Prometheus container (for example `docker compose exec prometheus wget -qO- http://my-service:9100/metrics | head`).

---

## 5. PromQL cookbook

Use Prometheus's **Query** tab in the UI, or the HTTP API shown for each query. The examples use `curl -sG` with `--data-urlencode`, which URL-encodes the PromQL safely. Raw API responses look like `{"status":"success","data":{"resultType":"vector","result":[{"metric":{...},"value":[<unix_time>,"<value>"]}]}}`; a missing series yields `"result":[]`.

**Expected values** assume the three seeded demo monitors are running and `httpbin.org` is healthy: `HTTPBin status 200` every 15 s (UP), `HTTPBin status 503` every 20 s (DOWN), `HTTPBin delay 1s` every 20 s (UP). That means 2 of 3 monitors up, ~0.167 checks/s (~10/min), ~0.117 up-checks/s, 0.05 down-checks/s, and a 30 % failure ratio. Give Prometheus 30–60 seconds of samples first; short windows need at least two scrapes (5 s apart). If `httpbin.org` is slow or down, the numbers change — that is a real measurement, not a bug.

> **`$__rate_interval` is Grafana-only.** Dashboard panels use `[$__rate_interval]`; in raw Prometheus use an explicit range such as `[1m]` or `[5m]`. If you changed `PROMETHEUS_PORT` in `.env`, replace `9090` in the URLs below with that port.

**1. Endpoint availability (%)** — dashboard panel 1:

```promql
100 * pulse_monitor_up / clamp_min(pulse_monitors_total, 1)
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=100 * pulse_monitor_up / clamp_min(pulse_monitors_total, 1)'` → `66.66666666666667` (2 of 3; dashboard rounds to `66.7 %`). With no monitors it is `0`.

**2. Monitors up and total:**

```promql
pulse_monitor_up
pulse_monitors_total
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=pulse_monitor_up'` → `2`; repeat with `pulse_monitors_total` → `3`. This is the verified sample result with the demo monitors.

**3. Uptime check rate by result (checks/s):**

```promql
sum by (result) (rate(pulse_uptime_checks_total[1m]))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=sum by (result) (rate(pulse_uptime_checks_total[1m]))'` → `result="up"` ≈ `0.117`, `result="down"` ≈ `0.05`.

**4. Failure rate and failure ratio over 5 minutes:**

```promql
sum(rate(pulse_uptime_check_failures_total[5m]))
sum(rate(pulse_uptime_check_failures_total[5m])) / sum(rate(pulse_uptime_checks_total[5m]))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=sum(rate(pulse_uptime_check_failures_total[5m])) / sum(rate(pulse_uptime_checks_total[5m]))'` → ≈ `0.30` (30 %). The first query alone returns ≈ `0.05` checks/s.

**5. Total checks in the last hour (approximate, extrapolated by `increase`):**

```promql
sum(increase(pulse_uptime_checks_total[1h]))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=sum(increase(pulse_uptime_checks_total[1h]))'` → ≈ `600` after an hour of demo traffic; if Pulse started two minutes ago, expect roughly the checks completed since then (~20).

**6. Uptime check duration percentiles (seconds):**

```promql
histogram_quantile(0.95, sum by (le) (rate(pulse_uptime_check_duration_seconds_bucket[5m])))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=histogram_quantile(0.95, sum by (le) (rate(pulse_uptime_check_duration_seconds_bucket[5m])))'` → roughly `1–2` s with the 1-second delay endpoint in the mix; swap `0.95` for `0.50` or `0.99` for p50/p99. If `httpbin.org` times out, expect values near the 5-second check timeout.

**7. API request rate by route:**

```promql
sum by (route) (rate(pulse_http_requests_total[1m]))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=sum by (route) (rate(pulse_http_requests_total[1m]))'` → with the dashboard open: `/api/monitors` and `/api/stats` ≈ `0.1` each (polled every 10 s), maybe `/api/monitors/{id}/checks`; `/healthz` ≈ `0.067` (Compose healthcheck every 15 s). With no browser open, only `/healthz` (and any API calls you make) appear — `/metrics` scrapes are excluded.

**8. API 5xx error ratio:**

```promql
(sum(rate(pulse_http_requests_total{status=~"5.."}[5m])) or vector(0))
  / clamp_min(sum(rate(pulse_http_requests_total[5m])), 1e-9)
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=(sum(rate(pulse_http_requests_total{status=~"5.."}[5m])) or vector(0)) / clamp_min(sum(rate(pulse_http_requests_total[5m])), 1e-9)'` → `0` in normal operation; a non-zero value means Pulse returned 5xx (check `docker compose logs pulse`; 5xx API responses use the `internal_error` envelope).

**9. API request latency p50 / p95 / p99 (seconds):**

```promql
histogram_quantile(0.95, sum by (le) (rate(pulse_http_request_duration_seconds_bucket[5m])))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=histogram_quantile(0.95, sum by (le) (rate(pulse_http_request_duration_seconds_bucket[5m])))'` → a few milliseconds or less locally (most requests fall in the first bucket, `le="0.005"`; the result is interpolated within the bucket). Swap `0.95` for `0.50` or `0.99`.

**10. API latency p95 by route (seconds):**

```promql
histogram_quantile(0.95, sum by (le, route) (rate(pulse_http_request_duration_seconds_bucket[5m])))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=histogram_quantile(0.95, sum by (le, route) (rate(pulse_http_request_duration_seconds_bucket[5m])))'` → one result per active route; routes that query SQLite for history (such as `/api/monitors/{id}/checks`) can be the slowest — still milliseconds locally.

**11. Busiest routes (top 5 by request rate):**

```promql
topk(5, sum by (route) (rate(pulse_http_requests_total[5m])))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=topk(5, sum by (route) (rate(pulse_http_requests_total[5m])))'` → `/api/monitors`, `/api/stats`, `/healthz` and, with a monitor selected, `/api/monitors/{id}/checks`.

**12. Monitoring activity — uptime checks vs HTTP requests (ops/s):**

```promql
sum(rate(pulse_uptime_checks_total[1m]))
sum(rate(pulse_http_requests_total[1m]))
```
`curl -sG 'http://localhost:9090/api/v1/query' --data-urlencode 'query=sum(rate(pulse_uptime_checks_total[1m]))'` → ≈ `0.167` checks/s; replace the metric with `pulse_http_requests_total` to see instrumented API/health traffic (dashboard polling makes this noticeably higher when the UI is open).

---

## 6. Grafana: provisioning, datasource and dashboard

### 6.1 Provisioning file tree

```text
deploy/grafana/
├── provisioning/
│   ├── datasources/prometheus.yml    # datasource: Prometheus, uid pulse-prometheus
│   └── dashboards/dashboards.yml     # file provider: Pulse → folder Pulse
└── dashboards/pulse.json             # dashboard: uid pulse-overview, 12 panels
```

Compose mounts these into Grafana (`docker-compose.yml`):

| Host path | Container path | Mode |
| --- | --- | --- |
| `./deploy/grafana/provisioning/datasources` | `/etc/grafana/provisioning/datasources` | read-only |
| `./deploy/grafana/provisioning/dashboards` | `/etc/grafana/provisioning/dashboards` | read-only |
| `./deploy/grafana/dashboards` | `/var/lib/grafana/dashboards` | read-only |
| named volume `grafana-data` | `/var/lib/grafana` | read-write (Grafana state) |

Only the project's own provisioning subfolders are mounted, so the image's built-in `plugins/` and `alerting/` provisioning folders stay intact. Grafana environment: `GF_SECURITY_ADMIN_USER`, `GF_SECURITY_ADMIN_PASSWORD`, `GF_USERS_ALLOW_SIGN_UP=false`, `GF_AUTH_ANONYMOUS_ENABLED=false`, `GF_DASHBOARDS_DEFAULT_HOME_DASHBOARD_PATH=/var/lib/grafana/dashboards/pulse.json`.

### 6.2 Datasource (`datasources/prometheus.yml`)

| Setting | Value | Why it matters |
| --- | --- | --- |
| `name` | `Prometheus` | Display name in the UI |
| `type` | `prometheus` | Prometheus query editor |
| `uid` | `pulse-prometheus` | Referenced by every panel in `pulse.json`; keep it stable |
| `access` | `proxy` | Grafana's server queries Prometheus over the Compose network — the browser never needs direct access to Prometheus |
| `url` | `http://prometheus:9090` | Compose service DNS name and internal port |
| `isDefault` | `true` | Default datasource for new panels |
| `editable` | `false` | The datasource is read-only in the UI; change the YAML file |
| `jsonData.timeInterval` | `5s` | Matches the scrape interval; used by Grafana for `$__rate_interval` |

### 6.3 Dashboard provider (`dashboards/dashboards.yml`) and dashboard

Provider `Pulse`: `orgId: 1`, `folder: Pulse`, `type: file`, `disableDeletion: true`, `allowUiUpdates: false`, `updateIntervalSeconds: 30`, `options.path: /var/lib/grafana/dashboards`.

`pulse.json` defines **title** `Pulse / HTTP uptime and API`, **uid** `pulse-overview`, **refresh** `10s`, default time range `now-1h` to `now`, tags `pulse`, `uptime`, `prometheus`, no template variables and 12 panels. Every panel's `datasource` is `{"type":"prometheus","uid":"pulse-prometheus"}`.

### 6.4 The 12 panels

| # | Panel | Type | What it shows | Query (exact expressions in `pulse.json`; panel 10 has one target per quantile) |
| --- | --- | --- | --- | --- |
| 1 | Endpoint availability | stat | % of monitors currently up; jade at 100, ochre ≥ 50, vermilion below; "No data yet" before the first scrape | `100 * pulse_monitor_up / clamp_min(pulse_monitors_total, 1)` |
| 2 | Monitors up | stat | Count of monitors whose latest check is UP | `pulse_monitor_up` |
| 3 | Monitors total | stat | Registered monitors | `pulse_monitors_total` |
| 4 | HTTP request rate | stat | All instrumented requests/s (API + `/healthz`) | `sum(rate(pulse_http_requests_total[$__rate_interval]))` |
| 5 | Uptime checks — successful vs failed | timeseries | Rate of successful checks (jade) vs failed checks (vermilion); zero line = no failures | A: `sum(rate(pulse_uptime_checks_total{result="up"}[$__rate_interval]))` · B: `sum(rate(pulse_uptime_check_failures_total[$__rate_interval]))` |
| 6 | Uptime checks rate by result | timeseries | Checks/s split by `result` label (`up` jade, `down` vermilion) | `sum by (result) (rate(pulse_uptime_checks_total[$__rate_interval]))` |
| 7 | Monitoring activity — checks and HTTP requests | timeseries | Uptime checks/s alongside instrumented HTTP requests/s | A: `sum(rate(pulse_uptime_checks_total[$__rate_interval]))` · B: `sum(rate(pulse_http_requests_total[$__rate_interval]))` |
| 8 | HTTP requests by status class | timeseries (stacked bars) | Request rate by 3-digit status; 2xx jade, 3xx neutral, 4xx ochre, 5xx vermilion | `sum by (status) (rate(pulse_http_requests_total[$__rate_interval]))` |
| 9 | HTTP request rate by route | timeseries | Requests/s per route pattern (or `unmatched`) | `sum by (route) (rate(pulse_http_requests_total[$__rate_interval]))` |
| 10 | HTTP request latency — p50 / p95 / p99 | timeseries | Latency percentiles across all routes and methods (seconds) | `histogram_quantile(0.50, sum by (le) (rate(pulse_http_request_duration_seconds_bucket[$__rate_interval])))` · same with `0.95` and `0.99` — three targets, legends `p50`, `p95`, `p99` |
| 11 | HTTP request latency p95 by route | timeseries | p95 latency per route pattern (seconds) | `histogram_quantile(0.95, sum by (le, route) (rate(pulse_http_request_duration_seconds_bucket[$__rate_interval])))` |
| 12 | Uptime check duration — p50 / p95 | timeseries | How long Pulse waits for monitored endpoints (seconds) from the check-duration histogram | `histogram_quantile(0.50, sum by (le) (rate(pulse_uptime_check_duration_seconds_bucket[$__rate_interval])))` · same with `0.95` — two targets, legends `p50`, `p95` |

Notes: panel 8 groups by the exact three-digit `status` label (colors are assigned by regex to 2xx/3xx/4xx/5xx). Panels 10 and 12 use separate target expressions for each quantile (e.g. `0.50`, `0.95`, `0.99`); all 17 target expressions are valid PromQL and were executed successfully against Prometheus during verification. There are no alert rules or notification channels provisioned in this repository.

### 6.5 Open and verify

1. In the browser: log in, open **Dashboards → Pulse → Pulse / HTTP uptime and API**. Set the time picker to **Last 1 hour** (or Last 15 minutes) if a panel looks empty; refresh is every 10 s.
2. Checkpoints with demo monitors: panels 1–3 show `66.7 %`, `2`, `3`; panels 5–7 show two non-zero check series and a `failed` line ≈ `0.05` ops/s; panel 8 shows 2xx bars from API/health traffic; panels 10–11 show sub-second API latency, and panel 12 shows check latency around 1–2 s at p95.
3. Verify with `curl` (set your port and password first; shells do not read `.env` automatically):

```bash
GPORT="${GRAFANA_PORT:-3000}"
ADMIN_PASS="${GRAFANA_ADMIN_PASSWORD:-pulse-local-admin}"

# Anonymous access is disabled → 401
curl -s -o /dev/null -w '%{http_code}\n' "http://localhost:$GPORT/api/dashboards/uid/pulse-overview"

# With admin basic auth: dashboard present in folder Pulse with 12 panels
curl -s -u "admin:$ADMIN_PASS" "http://localhost:$GPORT/api/dashboards/uid/pulse-overview" \
  | bun -e 'const j = await Bun.stdin.json(); console.log(j.dashboard.title, "|", j.meta.folderTitle, "|", j.dashboard.panels.length, "panels")'
# → Pulse / HTTP uptime and API | Pulse | 12 panels

# Datasource health
curl -s -u "admin:$ADMIN_PASS" "http://localhost:$GPORT/api/datasources/uid/pulse-prometheus/health"
# → {"message":"Successfully queried the Prometheus API.","status":"OK"}
```

Use `-u "admin:<password>"` with `curl.exe` on PowerShell as well (replace `$GPORT` with the port number). If you changed `GRAFANA_PORT=13001` in `.env`, set `GPORT=13001` in your shell.

### 6.6 Customize the dashboard and datasource

- **Edit the dashboard JSON:** change `deploy/grafana/dashboards/pulse.json` on the host. Grafana polls the mounted folder every 30 s (`updateIntervalSeconds: 30`), or apply immediately with `docker compose restart grafana`. Validate first: `bun -e 'JSON.parse(await Bun.file("deploy/grafana/dashboards/pulse.json").text()); console.log("valid JSON")'`.
- **UI edits are blocked:** with `allowUiUpdates: false`, Grafana refuses to save UI changes to a provisioned dashboard ("Cannot save provisioned dashboard"); `disableDeletion: true` prevents deleting it in the UI. Make changes in the JSON file instead.
- **Keep UIDs stable:** every panel references datasource uid `pulse-prometheus`. If you change the datasource `uid` in `prometheus.yml`, update every panel/target datasource reference in `pulse.json` too — or keep the uid and change only `url`. Keep dashboard uid `pulse-overview` unless you also update anything that refers to it (bookmarks, API checks, scripts); changing it gives the dashboard a new identity/URL.
- **Add a panel in JSON:** copy an existing panel object, give it a new unique `id` (e.g. max + 1), choose a free `gridPos` (24-column grid, e.g. `{"x":0,"y":38,"w":12,"h":8}`), edit `title`, target `expr` and `legendFormat`, keep `datasource` as `{"type":"prometheus","uid":"pulse-prometheus"}`, save, validate, wait ≤ 30 s or restart Grafana, then reload the browser.
- **Change the datasource:** edit `deploy/grafana/provisioning/datasources/prometheus.yml` (for example a new Prometheus URL) and run `docker compose restart grafana`. Datasource provisioning is applied at startup; `editable: false` means UI changes are not kept.
- **Grafana admin password:** `GRAFANA_ADMIN_PASSWORD` in `.env` is applied only when the `grafana-data` volume is first initialized. To change it later, use the Grafana UI or reset it from the CLI:

```bash
docker compose exec grafana grafana cli admin reset-admin-password '<new-password>'
```

Editing `.env` afterwards has no effect on the existing volume unless you delete `grafana-data` (which resets all Grafana state; dashboards and the datasource are re-provisioned from files).

### 6.7 Local security posture

- **Loopback only:** Compose publishes Pulse, Prometheus and Grafana on `127.0.0.1` only (`"127.0.0.1:${PORT:-...}:..."`). Nothing is reachable from other machines by default; keep it that way and never change the bind address to `0.0.0.0` on a shared network.
- **Pulse has no auth; Grafana does.** Anonymous access and sign-up are disabled (`GF_AUTH_ANONYMOUS_ENABLED=false`, `GF_USERS_ALLOW_SIGN_UP=false`), and the admin password comes from `.env` — change the default `pulse-local-admin` before sharing your screen or machine. `.env` is git-ignored; `.env.example` only documents the default.
- **Prometheus has no auth.** Its UI, query API and `/-/reload` endpoint are unauthenticated (the lifecycle flag is on for local convenience), which is acceptable only because it is bound to loopback. Do not expose port 9090 publicly.

---

## 7. Metrics in AWS: private by design

Prometheus and Grafana are **not** deployed as AWS services by this repository's Terraform, and there are no public Grafana/Prometheus endpoints. Only Pulse runs in AWS (ECS Fargate behind an ALB); see [AWS Terraform deployment](06-aws-terraform.md), [Jenkins CI/CD](07-jenkins-cicd.md) and [Operations, security and cleanup](08-operations-security-cleanup.md).

The ALB protects `/metrics` with two listener rules (`terraform/modules/ecs/main.tf`):

1. **Priority 10** (created only when `prometheus_allowed_cidr` is non-empty): path `/metrics` **and** source IP in `prometheus_allowed_cidr` → forward to Pulse.
2. **Priority 20** (always): path `/metrics` → fixed `403 Forbidden` (`text/plain`, body `Forbidden`).

`prometheus_allowed_cidr` defaults to `[]`, so out of the box **every** `/metrics` request through the ALB gets `403`. It accepts at most 5 IPv4 CIDRs (ALB source-IP condition limit). There is no IAM or other authentication on `/metrics` — the source-IP allowlist is the control.

**To scrape the AWS deployment:** run Prometheus privately (in the VPC, or on a host with a stable egress IP), add that egress IP/CIDR to `prometheus_allowed_cidr` in `terraform.tfvars` and `terraform apply`, then add a job such as:

```yaml
scrape_configs:
  - job_name: pulse-aws
    metrics_path: /metrics
    scheme: http
    static_configs:
      - targets: ["<alb_dns_name>:80"]   # terraform output -raw alb_dns_name
```

Point the same Grafana (with the same dashboard JSON) at that Prometheus. Alternatively use Amazon Managed Service for Prometheus and Amazon Managed Grafana — neither is provisioned here, and both add cost. Keep `/metrics` blocked from the public internet; verify with `curl -i http://<alb_dns_name>/metrics` from a non-allowlisted network (expect `403`).

---

## 8. Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| Prometheus target `pulse` is DOWN | Pulse not healthy, wrong target, or config not reloaded | `docker compose ps`; `docker compose logs pulse`; from Prometheus: `docker compose exec prometheus wget -qO- http://pulse:8080/metrics \| head`; fix config, `curl -X POST http://127.0.0.1:9090/-/reload` |
| Grafana panels say "No data yet" / stay empty | No scrape yet, or wrong time range | Wait for ≥ 1 scrape (5 s); rates need 30–60 s of samples; set time picker to Last 15 minutes or Last 1 hour; confirm the query works in Prometheus's Query tab |
| Anonymous Grafana API returns `401` | Expected — anonymous access is disabled | Log in in the browser or send admin basic auth (`-u "admin:$ADMIN_PASS"`) |
| Grafana login fails | Password in `.env` was changed after `grafana-data` existed, or shell variable differs | Use the original password; reset with `docker compose exec grafana grafana cli admin reset-admin-password '<new>'`; check `.env` values match `docker compose config` |
| Grafana container stays "starting" / unhealthy for 1–2 min | First start runs database initialization (up to ~2 min) | Wait; the healthcheck allows a 120 s start period. Watch `docker compose logs -f grafana` |
| Port 3000 conflict (`bind: address already in use`) | Another program owns host port 3000 (true on the machine used for verification) | Set `GRAFANA_PORT=13001` (or another free port) in `.env`; `docker compose up -d grafana`; open `http://localhost:<port>`; verify with `docker compose port grafana 3000` |
| Datasource health fails (DNS / connection refused) | Prometheus container is down/unhealthy, or the datasource URL is wrong | URL must be `http://prometheus:9090` (Compose service name, not `localhost`). `docker compose ps`; `docker compose logs prometheus`; fix YAML and `docker compose restart grafana` |
| `out-of-order samples` warnings in Prometheus logs right after a restart | Transient ingestion warning while new series samples settle; harmless | Usually clears on its own and new series ingestion resumes; Pulse's check history in SQLite is unaffected. Investigate only if warnings persist |
| Counters suddenly drop to 0 (or `rate()` shows a reset) | Pulse process restarted; counters live in memory | Expected. Prometheus `rate()`/`increase()` handle resets; gauges are recomputed from SQLite on startup; `/api/stats` history is intact |
| `pulse_http_requests_total` never shows static files or `/metrics` | By design — only `/api...` and `/healthz` are instrumented | Generate API traffic (`curl` the API or open the dashboard); unknown API paths appear as `route="unmatched"` |
| Availability panel shows 0 % with no monitors, or "Monitors up" turns red | Gauges are 0 when no monitors exist | Create a monitor via the API/dashboard; expect `66.7 %` with the three demo monitors |
| Dashboard not in folder Pulse / 404 after editing JSON | Invalid JSON or provider mount missing | Validate JSON (`bun -e 'JSON.parse(...)'`); `docker compose logs grafana`; `docker compose restart grafana` |
| Need to wipe Prometheus samples (`corruption`, stale data) | Prometheus TSDB volume problem | **Destructive (metrics only):** `docker compose down`, then `docker volume rm pulse_prometheus-data`, then `docker compose up -d`. **`docker compose down -v` is broader** — it deletes `pulse-data` (SQLite history), `prometheus-data` and `grafana-data` |

---

## Related guides

[API reference](03-api-reference.md) · [Monitoring and SSRF](04-monitoring-and-ssrf.md) · [Docker Compose](02-docker-compose.md) · [AWS Terraform deployment](06-aws-terraform.md) · [Jenkins CI/CD](07-jenkins-cicd.md) · [Operations, security and cleanup](08-operations-security-cleanup.md) · [Documentation index](README.md) · [README](../README.md)
