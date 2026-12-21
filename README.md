# Pulse

**HTTP uptime monitoring on one shared clock.**

Pulse is a small, fully functional uptime monitoring platform. It checks HTTP/HTTPS endpoints on a schedule, records status codes, latency and failures in SQLite, and shows every endpoint's last 15 minutes on a single time ruler so a broken run of checks is visible at a glance.

It is built as a practical portfolio project: a Go backend with CGO-enabled SQLite, a vanilla HTML/CSS/JavaScript dashboard embedded into the binary, a local Docker Compose stack with Prometheus and Grafana, and reproducible AWS infrastructure with Terraform, ECS Fargate and a Jenkins pipeline.

![Pulse dashboard](docs/screenshots/dashboard-desktop.png)

## Documentation

The full step-by-step guides live in [`docs/`](docs/README.md). New here? Follow the **[Complete walkthrough](docs/00-complete-walkthrough.md)** — it goes from local Go run → Docker Compose → observability → AWS Terraform → Jenkins deploy → verification → cleanup.

| Guide | What it covers |
| --- | --- |
| [Documentation index](docs/README.md) | Learning path, guide overview, conventions, what has been verified |
| [Complete walkthrough](docs/00-complete-walkthrough.md) | Do everything in order, with every AWS CLI command inline plus an end-to-end AWS CLI runbook and a checkpoint after every step |
| [Local development](docs/01-local-development.md) | Go 1.27.5 + CGO + GCC, running natively, env vars, SQLite, Make targets, tests, Windows notes |
| [Docker and Docker Compose](docs/02-docker-compose.md) | Multi-stage CGO image, Compose services, healthchecks, persistence test, resets, troubleshooting |
| [API reference](docs/03-api-reference.md) | Every endpoint, JSON models, validation, error codes, curl walkthrough |
| [Monitoring engine and SSRF](docs/04-monitoring-and-ssrf.md) | Scheduler, overlap guard, UP/DOWN rules, redirects, SSRF layers, dashboard buckets |
| [Prometheus and Grafana](docs/05-prometheus-grafana.md) | Metrics reference, PromQL cookbook, provisioning, dashboard panels, private scraping |
| [AWS Terraform deployment](docs/06-aws-terraform.md) | Step-by-step VPC/NAT/ALB/ECR/ECS/EFS/Jenkins provisioning, outputs, remote state, destroy |
| [Terraform in Docker](docs/09-terraform-in-docker.md) | Docker runner with Terraform 1.10.5 + AWS CLI v2 + jq, bash/PowerShell wrappers, SSO login inside the container, Make targets |
| [Jenkins CI/CD](docs/07-jenkins-cicd.md) | SSM access, Jenkins setup, pipeline job, parameters, stages, deploy verification, rollback |
| [Operations, security and cleanup](docs/08-operations-security-cleanup.md) | Health checks, logs, backups, security model, cost, cleanup checklist, troubleshooting matrix |

## Design

The interface follows [`DIRECTION.md`](DIRECTION.md): a chart-recorder **rhythm strip** on mineral paper.

- **Dial 2, operate surface.** The product is a daily tool, so chrome stays quiet and the one deliberate idea lives in the main panel.
- **Engine — one live trace.** Every endpoint is 30 half-minute beats on the same 15-minute ruler. Jade beats are steady, empty beats are still waiting for data, and a failed beat is a hatched **missed-beat** gap in signal vermilion. The same gap-and-tick motif forms the Pulse mark and favicon.
- **Structure.** A ruled readout band sits above the strip stack; selecting a strip opens its inspector rail with a timestamped check chronology. The layout is asymmetric on purpose — the timeline owns the page, it is not a grid of equal stat cards.
- **Type and colour.** Spline Sans for voice and controls, Spline Sans Mono for figures, times, codes and URLs. Mineral paper (`#EDF1EC`), ink (`#14201B`), signal vermilion (`#BF3E2A`), jade for UP (`#0E7356`). No dark ops-room theme, no gradients, no chart library.
- **Honest data.** Demo endpoints are real httpbin.org URLs and checks are genuinely measured. Check history starts empty and fills in as the engine runs; nothing is faked.

## Architecture

```mermaid
flowchart LR
    subgraph Local["Local — docker compose up --build"]
        B[Browser] -->|:8080| P[Pulse<br/>Go + chi + embedded UI]
        P --> DB[(SQLite<br/>WAL · named volume)]
        E[Monitor engine<br/>robfig/cron] -->|HTTP(S) checks| T[Public endpoints]
        E --> DB
        PR[Prometheus] -->|GET /metrics| P
        GR[Grafana] -->|PromQL| PR
        B -.->|127.0.0.1:3000| GR
        B -.->|127.0.0.1:9090| PR
    end

    subgraph AWS["AWS — Terraform + Jenkins"]
        GH[Git commit] --> J[Jenkins on EC2<br/>private subnet · SSM only]
        J -->|build · scan · push SHA tag| ECR[(Amazon ECR<br/>immutable tags)]
        J -->|register task def · update service| ECS[ECS Fargate service<br/>private subnet · 1 task]
        ECR --> ECS
        ECS --> EFS[(Amazon EFS<br/>SQLite /data)]
        ECS --> CW[CloudWatch Logs + Alarms]
        IGW[Internet] --> ALB[Application Load Balancer :80] --> ECS
        PRIVATE[Allowlisted Prometheus] -.->|/metrics only| ALB
        ALB -.->|everyone else: 403| BLOCK[/metrics blocked/]
    end
```

**Request path.** The Go binary serves the embedded dashboard, REST API, `/healthz` and `/metrics` from one process. A `robfig/cron/v3` scheduler runs one job per monitor; each check is guarded against overlap, validated against SSRF, recorded in SQLite in WAL mode, and reflected in Prometheus metrics.

**Local observability.** Prometheus scrapes Pulse every 5 seconds and Grafana loads its data source and dashboard from provisioned files. Both bind to `127.0.0.1`; Grafana requires login.

**AWS.** Jenkins builds the commit-SHA image, scans it, pushes to an immutable ECR repository, registers a new ECS task definition and waits for the ECS service to stabilize. The task runs in a private subnet with an EFS access point mounted at `/data`, so SQLite survives task replacement. An internet-facing ALB is the only public entry point; `/metrics` returns 403 unless the caller matches `prometheus_allowed_cidr`.

## Technology stack

| Layer | Choice |
| --- | --- |
| Backend | Go 1.27.5, standard library (`net/http`, `log/slog`, `context`, `embed`, `database/sql`) |
| Router | `github.com/go-chi/chi/v5` |
| Database | SQLite via `github.com/mattn/go-sqlite3` (CGO), WAL mode, embedded migrations |
| Scheduling | `github.com/robfig/cron/v3` (`@every` schedules, per-monitor overlap guard) |
| IDs | `github.com/google/uuid` |
| Metrics | `github.com/prometheus/client_golang` |
| Frontend | Vanilla HTML5, CSS3 and ES2022 JavaScript, Fetch API, native `<dialog>`, embedded with `embed.FS`. No framework, no Node build step, no Chart.js. |
| Local stack | Docker multi-stage build, Docker Compose, Prometheus, Grafana |
| AWS | Terraform (modular), VPC, ALB, ECR, ECS Fargate, EFS, CloudWatch, EC2, IAM, SSM |
| CI/CD | Declarative Jenkinsfile, Trivy image scan, immutable Git SHA tags |
| Testing | Go `testing` package — unit tests for monitoring engine, API, storage and SSRF checks |

## Project structure

```text
pulse/
├── cmd/pulse/main.go              # wiring, HTTP server, graceful shutdown
├── internal/
│   ├── api/                       # chi router, REST handlers, JSON errors, tests
│   ├── config/                    # environment configuration
│   ├── metrics/                   # Prometheus registry, collectors, HTTP middleware
│   ├── monitor/                   # SSRF-safe checker, cron engine, tests
│   └── storage/                   # SQLite open/pool/PRAGMAs, migrations, queries, seed
├── web/                           # embedded dashboard: index.html, css/, js/, favicon.svg, embed.go
├── docs/
│   ├── README.md                  # documentation index and learning path
│   ├── 00-complete-walkthrough.md # do everything, in order, with checkpoints
│   ├── 01-local-development.md
│   ├── 02-docker-compose.md
│   ├── 03-api-reference.md
│   ├── 04-monitoring-and-ssrf.md
│   ├── 05-prometheus-grafana.md
│   ├── 06-aws-terraform.md
│   ├── 07-jenkins-cicd.md
│   ├── 08-operations-security-cleanup.md
│   ├── 09-terraform-in-docker.md
│   └── screenshots/               # real dashboard screenshots used in the docs
├── deploy/
│   ├── prometheus/prometheus.yml  # scrape config
│   └── grafana/
│       ├── provisioning/          # auto-provisioned data source + dashboard provider
│       └── dashboards/pulse.json  # Grafana dashboard JSON
├── terraform/                     # root module + network, ecr, ecs, jenkins modules
│   ├── Dockerfile                 # Terraform 1.10.5 + AWS CLI v2 + jq runner image
│   ├── tf-docker.sh / .ps1       # run Terraform in Docker (bash/PowerShell wrappers)
├── Dockerfile
├── docker-compose.yml
├── Jenkinsfile
├── Makefile
├── .env.example
├── DIRECTION.md                   # locked frontend design brief
└── README.md
```

## Quick start — local Go binary

### Prerequisites

- Go **1.27.5+** (the Docker builder uses `golang:1.27.5-bookworm`).
- A C compiler and `CGO_ENABLED=1` — `go-sqlite3` is a CGO package. See [SQLite and CGO](#sqlite-cgo-and-database-persistence).
- Optional: `make` (Unix shell). Windows users can run the equivalent commands directly.

```bash
# Linux / macOS / Git Bash on Windows
export CGO_ENABLED=1
export PULSE_SEED_DEMO=true   # optional: seed three httpbin.org demo endpoints on first start
go run ./cmd/pulse
```

```powershell
# PowerShell
$env:CGO_ENABLED = "1"
$env:PULSE_SEED_DEMO = "true"
go run ./cmd/pulse
```

Or `make run`. Open:

- Dashboard: <http://localhost:8080>
- Health: <http://localhost:8080/healthz>
- Metrics: <http://localhost:8080/metrics>

The database is created at `./data/pulse.db` (override with `PULSE_DB_PATH`). Stop with `Ctrl+C`; the server stops accepting requests, waits for in-flight checks to finish, and closes SQLite.

> Demo endpoints are inserted only once (tracked in the `meta` table) when `PULSE_SEED_DEMO=true`. Deleting them does not cause them to reappear on restart. `https://httpbin.org/status/503` is intentionally failing so the dashboard demonstrates a DOWN strip; `https://httpbin.org/delay/1` adds latency.

### Make targets

| Target | What it does |
| --- | --- |
| `make run` | `CGO_ENABLED=1 PULSE_SEED_DEMO=true go run ./cmd/pulse` |
| `make build` | builds `bin/pulse` with CGO enabled |
| `make test` | `CGO_ENABLED=1 go test -count=1 ./...` |
| `make fmt` / `make fmt-check` | formats / verifies formatting with `gofmt` |
| `make vet` | `CGO_ENABLED=1 go vet ./...` |
| `make check` | format check, vet, and tests |
| `make docker-build` | builds the `pulse:local` image |
| `make up` / `make down` | `docker compose up --build` / `docker compose down` |
| `make logs` | follows Compose logs |

## Run everything with Docker Compose

```bash
cp .env.example .env          # edit GRAFANA_ADMIN_PASSWORD before sharing your screen
docker compose up --build
```

| Service | URL | Notes |
| --- | --- | --- |
| Pulse | <http://localhost:8080> | Dashboard, API, `/healthz`, `/metrics` |
| Prometheus | <http://localhost:9090> | Bound to `127.0.0.1` only; scrapes `pulse:8080` every 5s |
| Grafana | <http://localhost:3000> | Bound to `127.0.0.1` only; `admin` / `GRAFANA_ADMIN_PASSWORD` (default `pulse-local-admin`) |

Images are pinned (`prom/prometheus:v3.17.0`, `grafana/grafana:13.3.3`). Useful commands:

```bash
docker compose ps                     # health states
docker compose logs -f pulse
docker compose down                   # stop; named volume pulse-data is kept
docker compose down -v                # stop and delete SQLite, Prometheus and Grafana data
```

**SQLite persistence.** Compose mounts the named volume `pulse-data` at `/data`; `PULSE_DB_PATH=/data/pulse.db`. To verify it:

1. Open the dashboard, add an endpoint (for example `https://example.com/`).
2. Run `docker compose restart pulse`.
3. Reload the dashboard — the endpoint and its check history are still there.

If a port is already in use on your machine, override `PULSE_PORT`, `PROMETHEUS_PORT` or `GRAFANA_PORT` in `.env` (for example `GRAFANA_PORT=3001`). The complete stack works locally without any AWS credentials.

## API

Base URL: `http://localhost:8080`. All API responses are JSON with `Cache-Control: no-store`. Timestamps are UTC RFC 3339. Request bodies are limited to 64 KiB.

### Status semantics

- **UP** — the final response status is `200–399` and arrived within the check timeout. Redirects are followed up to 5 times, and every redirect target is validated.
- **DOWN** — a `4xx`/`5xx` response, timeout, network error, DNS failure, or a blocked destination. A `DOWN` check with `status_code: null` has a non-empty `error`.
- **pending** — the monitor has no checks yet.
- **Uptime** — all-time successful checks ÷ all-time checks. `overall_uptime_percent` is `null` until the first check exists.
- **Check interval** — `interval_seconds`, between `PULSE_MIN_INTERVAL` and `PULSE_MAX_INTERVAL` (defaults: 5 seconds to 24 hours).

### Endpoints

| Method | Path | Success | Description |
| --- | --- | --- | --- |
| `GET` | `/api/monitors` | `200` | `{"monitors":[MonitorView…],"generated_at":"…"}` — each with summary and up to 120 `recent_checks` (oldest → newest) |
| `POST` | `/api/monitors` | `201` + `Location` | Create a monitor; schedules it and triggers an immediate check |
| `GET` | `/api/monitors/{id}` | `200` | One `MonitorView` |
| `PUT` | `/api/monitors/{id}` | `200` | Replace name, URL and interval; reschedules and checks immediately |
| `DELETE` | `/api/monitors/{id}` | `204` | Delete monitor and its check history (cascade) |
| `GET` | `/api/monitors/{id}/checks?limit=50` | `200` | `{"checks":[CheckView…]}` newest first; `limit` 1–200 |
| `GET` | `/api/stats` | `200` | Aggregate counts, all-time uptime, average latency |
| `GET` | `/healthz` | `200` / `503` | Liveness + database ping: `{"status":"ok","version":"…","time":"…"}` |
| `GET` | `/metrics` | `200` | Prometheus text exposition |

Request body for `POST` and `PUT`:

```json
{ "name": "Example homepage", "url": "https://example.com/health", "interval_seconds": 30 }
```

- `name`: trimmed, 1–80 characters.
- `url`: trimmed, `http` or `https`, no credentials in the URL, must resolve only to public addresses. URLs pointing at loopback, private networks, link-local/cloud metadata (`169.254.169.254`), CGNAT, multicast, documentation or other special-use ranges are rejected with `422` and a `fields.url` message.
- `interval_seconds`: integer; omitted or `0` uses `PULSE_DEFAULT_INTERVAL`. Values outside the configured range are rejected.
- Unknown JSON fields are rejected.

`MonitorView`:

```json
{
  "id": "0b0f0d9e-6e7e-4d5f-9a0e-8f6e4f0d3a11",
  "name": "Example homepage",
  "url": "https://example.com/health",
  "interval_seconds": 30,
  "created_at": "2026-12-18T12:00:00.000Z",
  "updated_at": "2026-12-18T12:00:00.000Z",
  "status": "up",
  "last_checked_at": "2026-12-18T12:03:30.000Z",
  "last_status_code": 200,
  "last_latency_ms": 184.2,
  "last_error": "",
  "uptime_percent": 99.5,
  "checks_total": 201,
  "checks_up": 200,
  "recent_checks": [
    {
      "id": 418,
      "monitor_id": "0b0f0d9e-6e7e-4d5f-9a0e-8f6e4f0d3a11",
      "checked_at": "2026-12-18T12:03:30.000Z",
      "status": "up",
      "status_code": 200,
      "latency_ms": 184.2,
      "error": ""
    }
  ]
}
```

`GET /api/stats`:

```json
{
  "total_monitors": 3,
  "up": 2,
  "down": 1,
  "pending": 0,
  "overall_uptime_percent": 98.5,
  "total_checks": 130,
  "up_checks": 128,
  "down_checks": 2,
  "avg_latency_ms": 321.4,
  "last_check_at": "2026-12-18T12:03:30.000Z"
}
```

### Error responses

Every API error uses one shape:

```json
{
  "error": {
    "code": "validation_error",
    "message": "monitor validation failed",
    "fields": { "url": "url host must be a public internet address" }
  }
}
```

| HTTP | `code` | When |
| --- | --- | --- |
| `400` | `invalid_json` | Malformed or oversized JSON, unknown fields |
| `400` | `invalid_id` | Path ID is not a UUID |
| `404` | `not_found` | Unknown monitor or unknown API route |
| `405` | `method_not_allowed` | Unsupported method on an API route |
| `415` | `unsupported_media_type` | `POST`/`PUT` without `Content-Type: application/json` |
| `422` | `validation_error` | Field validation failed (`fields` maps field → message, including `limit` for the checks endpoint) |
| `500` | `internal_error` | Unexpected server error; details are logged, never returned |

`GET /healthz` is the one non-envelope status response: when SQLite is unreachable it returns `503` with `{"status":"degraded"}` (still JSON, no `error` object).

### Examples

```bash
# List monitors
curl -s http://localhost:8080/api/monitors

# Add an endpoint
curl -s -X POST http://localhost:8080/api/monitors \
  -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":30}'

# Update it
curl -s -X PUT http://localhost:8080/api/monitors/<id> \
  -H 'Content-Type: application/json' \
  -d '{"name":"Example homepage","url":"https://example.com/","interval_seconds":60}'

# Recent checks (newest first)
curl -s 'http://localhost:8080/api/monitors/<id>/checks?limit=20'

# Stats, health and metrics
curl -s http://localhost:8080/api/stats
curl -s http://localhost:8080/healthz
curl -s http://localhost:8080/metrics
```

## Prometheus, Grafana and observability

### Application metrics (`/metrics`)

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `pulse_http_requests_total` | counter | `method`, `route`, `status` | Instrumented HTTP requests to `/api/*` and `/healthz` (`/metrics` scrapes and static files excluded) |
| `pulse_http_request_duration_seconds` | histogram | `method`, `route` | Request latency; buckets 5ms–5s |
| `pulse_uptime_checks_total` | counter | `result` (`up`/`down`) | Completed checks recorded |
| `pulse_uptime_check_failures_total` | counter | — | Failed checks recorded |
| `pulse_uptime_check_duration_seconds` | histogram | — | End-to-end check duration; buckets 50ms–10s |
| `pulse_monitor_up` | gauge | — | Number of monitors whose latest check is UP |
| `pulse_monitors_total` | gauge | — | Number of registered monitors |

**Cardinality is bounded.** No metric uses endpoint IDs, URLs, raw paths or arbitrary HTTP methods as labels. Route labels are chi patterns (`/api/monitors/{id}`, `/api/stats`, `unmatched`, …), methods are normalized to a fixed set, and status labels are numeric codes. Unmatched paths share `unmatched`.

The registry is custom and also exposes Go and process collectors. `/metrics` is served with a 10-second timeout.

### Prometheus

`deploy/prometheus/prometheus.yml` scrapes `pulse:8080/metrics` every 5 seconds inside Compose. Read it locally at <http://localhost:9090/targets> — the `pulse` target should be **UP**. Locally Prometheus is published only on `127.0.0.1:9090`.

### Grafana

Provisioned automatically — no manual clicking:

- `deploy/grafana/provisioning/datasources/prometheus.yml` — Prometheus at `http://prometheus:9090`, UID `pulse-prometheus`, default data source.
- `deploy/grafana/provisioning/dashboards/dashboards.yml` — file provider loading dashboards into the **Pulse** folder.
- `deploy/grafana/dashboards/pulse.json` — dashboard **Pulse / HTTP uptime and API**, UID `pulse-overview`.

What the dashboard shows:

1. **Endpoint availability** — `100 * pulse_monitor_up / clamp_min(pulse_monitors_total, 1)`, plus monitors up/total.
2. **HTTP request rate** — rate of `pulse_http_requests_total` grouped by route.
3. **API latency** — p50 and p95 from `pulse_http_request_duration_seconds_bucket`.
4. **Successful vs failed uptime checks** — `pulse_uptime_checks_total{result="up"}` against `pulse_uptime_check_failures_total`.
5. **Monitoring activity over time** — total checks over time and request mix by status.
6. **Uptime check duration** — p95 of `pulse_uptime_check_duration_seconds`.

Grafana disables anonymous access and sign-up; credentials come from `.env`. Do not publish ports 3000 or 9090 publicly — Compose binds them to loopback, and the AWS setup keeps metrics private (see below).

## Testing

```bash
CGO_ENABLED=1 go test -count=1 ./...
CGO_ENABLED=1 go vet ./...
gofmt -l cmd internal web/embed.go
```

The tests avoid external network calls and cover:

- **Monitoring engine** — UP/DOWN status rules, timeout and network failure handling, redirect validation, latency recording, immediate check on schedule, skipped overlapping checks, stop/drain behavior.
- **SSRF validation** — scheme, credentials, localhost, private/link-local/metadata IPs, hostname resolution, IPv4-mapped IPv6, redirects to forbidden targets, dial-time IP pinning.
- **REST API** — CRUD status codes and response shapes, validation, error consistency, checks pagination, stats, health, Prometheus metrics, security headers, static serving, scheduler hooks.
- **Storage** — migrations, persistence across reopen, cascade deletion, check ordering, stats, idempotent demo seed.

## AWS deployment with Terraform

> The configuration is modular and validated with `terraform validate`; it has not been applied to a live AWS account from this repository. Review the plan before applying. You pay for the resources it creates — see [AWS cost considerations](#aws-cost-considerations).

### What Terraform provisions

| Module | Resources |
| --- | --- |
| `modules/network` | VPC across 2 AZs, 2 public + 2 private subnets, Internet Gateway, public/private route tables, single NAT Gateway + EIP for private egress (cost-optimised single-AZ NAT) |
| `modules/ecr` | ECR repository `${project}-${env}` with **immutable tags**, scan-on-push, AES-256 encryption, lifecycle rules (untagged images expire; up to 30 images kept), `force_delete` for cleanup |
| `modules/ecs` | Internet-facing ALB + target group + listener, security groups, EFS file system + mount targets + access point, CloudWatch log group, ECS execution/task roles, ECS cluster, Fargate task definition and service, three CloudWatch alarms, optional SNS email alarm topic |
| `modules/jenkins` | Private-subnet EC2 (Amazon Linux 2023) with Docker, Go 1.27.5, gcc, Java 21, Jenkins, AWS CLI v2, jq; no inbound ports; instance profile with SSM core + least-privilege ECR/ECS deploy policy |

**Networking and access**

- ALB lives in the public subnets and listens on HTTP port 80 from `app_allowed_cidr` (default `["0.0.0.0/0"]`; narrow it for real use).
- ECS tasks live in private subnets with `assign_public_ip = false`; the ECS security group accepts the container port from the ALB security group only.
- EFS accepts NFS (2049) from the ECS security group only.
- Jenkins has **no ingress rules**. Reach its UI through AWS Systems Manager Session Manager port forwarding (the instance profile includes `AmazonSSMManagedInstanceCore`). No SSH key pair or public Jenkins port exists.
- Everything in private subnets reaches ECR, CloudWatch and the internet through the single NAT Gateway, so the ECS service can pull images and perform outbound uptime checks.

**Persistence on ECS Fargate**

Fargate task storage is ephemeral, so Pulse does not rely on the container filesystem for SQLite. An EFS file system is mounted at `/data` through an EFS access point (`/pulse`, POSIX UID/GID 10001) and the task writes `/data/pulse.db` there. The database and its WAL files survive task replacement and redeployments.

SQLite is single-writer, so the service runs with `desired_count = 1`, `deployment_minimum_healthy_percent = 0` and `deployment_maximum_percent = 100`: during a deploy the old task stops before the new one starts, so two tasks never write the same database. `desired_count` is a variable, validated to `1` with an explanatory error. To run multiple tasks, replace SQLite with a client-server database first. SQLite on EFS/NFS is suitable here for a single-writer demo deployment; validate it against your own durability requirements before production use.

**CloudWatch**

- Container logs go to `/ecs/${project}-${env}` via the `awslogs` driver (retention controlled by `log_retention_days`).
- The container health check runs `curl -fsS http://127.0.0.1:8080/healthz` every 15 seconds; the ALB target group checks `/healthz` and only routes to healthy tasks.
- ECS service health is monitored by three CloudWatch alarms: ALB `UnHealthyHostCount`, target `HTTPCode_Target_5XX_Count`, and `HealthyHostCount < 1` (no healthy target). Set `alarm_email` to create an SNS topic and email subscription and wire it to the alarms.
- `PULSE_SEED_DEMO` is forced to `false` in AWS so production starts empty.

**Keeping `/metrics` private**

The ALB forwards normal traffic to Pulse, but it has two listener rules for `/metrics`:

1. Priority 10 (only when `prometheus_allowed_cidr` is non-empty): path `/metrics` **and** source IP in `prometheus_allowed_cidr` → forward to Pulse.
2. Priority 20: path `/metrics` → fixed `403 Forbidden` for everyone else.

By default `prometheus_allowed_cidr = []`, so `/metrics` is not reachable from the internet at all. To scrape the AWS deployment, run Prometheus in a private network with a stable egress IP, add that CIDR to `prometheus_allowed_cidr`, point a Prometheus job at `http://<alb_dns_name>/metrics`, and attach the same Grafana dashboard. The repository does not deploy Prometheus or Grafana as public AWS services; use a private Prometheus/Grafana host or Amazon Managed Service for Prometheus/Grafana if you need managed observability (additional cost). Locally, Compose provides both, authenticated/loopback-bound.

### Prerequisites

- AWS account and credentials with permission to create the resources above (for example via AWS SSO or an admin profile). **Never put credentials in Terraform files.**
- Terraform **≥ 1.9** (cross-variable validation). Use **≥ 1.10** for the S3 native lockfile `use_lockfile = true`; on 1.9.x use a DynamoDB lock table instead (see `terraform/backend.tf.example`).
- AWS CLI v2 and the [Session Manager plugin](https://docs.aws.amazon.com/systems-manager/latest/userguide/session-manager-working-with-install-plugin.html) for Jenkins access.

### Configure and apply

Prefer containers? The included Docker runner runs Terraform 1.10.5 + AWS CLI v2 + jq inside Docker with your `terraform/` and `~/.aws` folders mounted — see [Terraform in Docker](docs/09-terraform-in-docker.md) (`./terraform/tf-docker.sh init|plan|apply|output|destroy`). The commands below use a local Terraform CLI.

```bash
cd terraform
cp terraform.tfvars.example terraform.tfvars   # edit region, project, env, alarm_email, CIDRs
terraform init
terraform fmt -check -recursive
terraform validate
terraform plan -out=tfplan
terraform apply tfplan
```

Key inputs (`terraform/variables.tf`):

| Variable | Default | Purpose |
| --- | --- | --- |
| `aws_region` | `us-east-1` | AWS region |
| `project_name` | `pulse` | Name prefix (lowercase, 2–16 chars) |
| `environment` | `dev` | Environment suffix |
| `vpc_cidr` | `10.0.0.0/16` | VPC CIDR block (/16–/20) |
| `instance_type` | `t3.medium` | Jenkins EC2 instance type |
| `jenkins_volume_size` | `30` | Jenkins gp3 root volume size (GiB) |
| `ecs_cpu` | `256` | Fargate task CPU units |
| `ecs_memory` | `512` | Fargate task memory (MiB) |
| `desired_count` | `1` | ECS task count (validated to 1 for single-writer SQLite) |
| `container_port` | `8080` | Pulse container port (the stock image always listens on 8080 unless rebuilt with a different `PULSE_ADDR`) |
| `image_tag` | `latest` | Bootstrap image tag for the first apply; Jenkins deploys Git SHA tags afterwards |
| `app_allowed_cidr` | `["0.0.0.0/0"]` | Who can reach ALB port 80 |
| `prometheus_allowed_cidr` | `[]` | Source CIDRs (max 5) allowed to scrape `/metrics` through the ALB |
| `alarm_email` | `""` | Optional email for CloudWatch alarm notifications |
| `log_retention_days` | `14` | CloudWatch Logs retention |

Useful outputs: `app_url`, `alb_dns_name`, `metrics_endpoint_note`, `ecr_repository_url`, `ecr_repository_name`, `ecs_cluster_name`, `ecs_service_name`, `task_definition_family`, `container_name`, `cloudwatch_log_group`, `efs_file_system_id`, `alarm_topic_arn`, `jenkins_instance_id`, `jenkins_port_forward_command`, `jenkins_ssm_session_command`, `jenkins_initial_password_command`, `jenkins_notes`.

> **First apply and bootstrap image.** The ECR repository is empty on first apply. Terraform registers a task definition pointing at `pulse-dev:latest`, and the ECS service exists with `desired_count = 1`, but tasks cannot start until an image is pushed. The Jenkins pipeline's first successful run builds, scans, pushes the first SHA-tagged image, registers a new task definition and stabilizes the service. `image_tag = "latest"` is only a bootstrap placeholder; the pipeline never pushes `latest` (the immutable repository permits it once if you choose to push a bootstrap image manually). The service's `task_definition` is ignored by Terraform after creation (`ignore_changes = [task_definition]`) because Jenkins owns subsequent revisions.

### Remote state (S3 backend)

State configuration is kept separate from the main configuration so local `terraform validate` works without a bucket. To use S3:

1. Create a versioned, encrypted S3 bucket for state. Pick state locking: Terraform ≥ 1.10 can use the S3 native lockfile (`use_lockfile = true`); Terraform 1.9.x needs a DynamoDB table with a string partition key `LockID` (uncomment `dynamodb_table` in the example).
2. Copy `terraform/backend.tf.example` to `terraform/backend.tf` and fill in bucket, key, region and lock settings.
3. Run `terraform init -migrate-state` from `terraform/` and confirm the copy to S3.
4. Commit `backend.tf.example`; **never commit** `backend.tf`, `terraform.tfvars`, or `*.tfstate*` — they are in `.gitignore`.

Example backend block:

```hcl
terraform {
  backend "s3" {
    bucket       = "my-pulse-terraform-state"
    key          = "pulse/dev/terraform.tfstate"
    region       = "us-east-1"
    encrypt      = true
    use_lockfile = true
  }
}
```

### Access Jenkins through SSM

Jenkins runs in a private subnet with no inbound security group rules. Terraform outputs ready-to-run helper values:

```bash
cd terraform
terraform output -raw jenkins_port_forward_command    # run this, then open http://127.0.0.1:8080
terraform output -raw jenkins_initial_password_command # sends the cat command via SSM; read output with get-command-invocation
terraform output -raw jenkins_ssm_session_command      # interactive SSM shell instead
```

The port-forward command looks like this (it requires the AWS CLI, `ssm:StartSession` permission and the Session Manager plugin on your machine):

```bash
aws ssm start-session \
  --target <jenkins-instance-id> \
  --document-name AWS-StartPortForwardingSession \
  --parameters '{"portNumber":["8080"],"localPortNumber":["8080"]}' \
  --region us-east-1
```

Retrieve the first-run admin password without SSH by starting the SSM session and running `sudo cat /var/lib/jenkins/secrets/initialAdminPassword`, or by running the output command above and then:

```bash
aws ssm get-command-invocation --region us-east-1 --command-id <CommandId> \
  --instance-id <jenkins-instance-id> --query StandardOutputContent --output text
```

Complete the Jenkins setup wizard, then create a **Pipeline** job with *Pipeline script from SCM* pointing at your fork of this repository (branch and `Jenkinsfile` path `Jenkinsfile`). The EC2 instance is sized to build CGO binaries and Docker images locally; it reaches GitHub, Docker Hub (for the Trivy image), Go module proxy, ECR and AWS APIs through the NAT Gateway. The pipeline runs Trivy via `aquasec/trivy:0.77.0`; no extra Jenkins plugins or credentials are required beyond the Git plugin and the EC2 instance profile.

### Jenkins CI/CD pipeline (`Jenkinsfile`)

Declarative pipeline with parameters: `AWS_REGION`, `ECR_REPOSITORY` (default `pulse-dev`), `ECS_CLUSTER` (`pulse-dev`), `ECS_SERVICE` (`pulse-dev`), `TASK_DEFINITION_FAMILY` (`pulse-dev`), `CONTAINER_NAME` (`pulse`), `APP_URL` (optional, e.g. Terraform's `app_url`).

| Stage | What it does |
| --- | --- |
| Checkout | Checks out the commit from SCM |
| Format check | Fails if `gofmt -l cmd internal web/embed.go` reports any file |
| Go tests | `CGO_ENABLED=1 go test -count=1 ./...` on the host (Go 1.27.5 + gcc installed by EC2 user data) |
| Static analysis | `CGO_ENABLED=1 go vet ./...` |
| Build image | `docker build --build-arg VERSION=$GIT_SHA -t pulse-ci:$GIT_SHA .` — multi-stage builder runs with `CGO_ENABLED=1` and gcc |
| Vulnerability scan | `aquasec/trivy:0.77.0` inspects the local image via the Docker socket; fails on fixable HIGH/CRITICAL vulnerabilities. The Go 1.27.5 toolchain and current Debian bookworm slim runtime scanned with 0 findings when this was verified. |
| Push to ECR | Uses the EC2 instance profile (`aws sts get-caller-identity`, no Jenkins credentials stored); logs in to ECR and pushes **only** the immutable tag `$ECR_REGISTRY/$ECR_REPOSITORY:$GIT_SHA` |
| Register task definition | Reads the current task definition, replaces the `pulse` container image via `jq` while preserving EFS mount, env, logs and health check, strips read-only fields, registers a new revision |
| Deploy to ECS | `aws ecs update-service --task-definition <new ARN>`, `aws ecs wait services-stable`, verifies the new revision is running with `runningCount == desiredCount` and a completed rollout, and if `APP_URL` is set curls `${APP_URL}/healthz` with retries |

Authentication uses the Jenkins EC2 instance profile. No AWS keys, passwords or secrets live in `Jenkinsfile`. Required permissions (ECR push, ECS register/update/describe, `iam:PassRole` on the two task roles) are granted by the Jenkins IAM role created in `modules/jenkins`.

**Deployment behaviour.** With SQLite on EFS the service deploys with minimum healthy percent 0, so each deployment briefly replaces the single task; expect a short gap while the new task starts and passes its health check. The ECS deployment circuit breaker rolls back a failed deployment.

### AWS observability summary

| Concern | Where to look |
| --- | --- |
| Container stdout/stderr | CloudWatch Logs `/ecs/${project}-${env}` (JSON structured logs from `log/slog`) |
| Container health | ECS task health (`curl /healthz`), ALB target health (`/healthz`) |
| ECS service health | ECS service events, CloudWatch alarms `UnHealthyHostCount`, `HTTPCode_Target_5XX_Count`, and `HealthyHostCount < 1` (SNS email when `alarm_email` is set) |
| App metrics | CloudWatch Logs for logs; Prometheus scrape via allowlisted `/metrics`; local Prometheus/Grafana dashboard in Compose |
| Jenkins | SSM Session Manager; Jenkins console |

## Environment variables

| Variable | Default | Used by | Description |
| --- | --- | --- | --- |
| `PULSE_ADDR` | `:8080` | App | Listen address |
| `PULSE_DB_PATH` | `./data/pulse.db` | App | SQLite file path (`/data/pulse.db` in containers/AWS) |
| `PULSE_LOG_LEVEL` | `info` | App | `debug`, `info`, `warn`, `error` |
| `PULSE_CHECK_TIMEOUT` | `5s` | App | Per-check HTTP timeout (Go duration) |
| `PULSE_DEFAULT_INTERVAL` | `30s` | App | Interval used when a request omits `interval_seconds` |
| `PULSE_MIN_INTERVAL` | `5s` | App | Minimum allowed check interval |
| `PULSE_MAX_INTERVAL` | `24h` | App | Maximum allowed check interval |
| `PULSE_SEED_DEMO` | `true` (app), `true` (Compose), `false` (AWS) | App | Seed three httpbin.org demo endpoints once on a fresh database |
| `PULSE_SHUTDOWN_TIMEOUT` | `15s` | App | Graceful shutdown budget |
| `PULSE_VERSION` | `dev` | Compose | Build arg passed as `-X main.version`, reported by `/healthz` and logged at startup |
| `PULSE_PORT` | `8080` | Compose | Host loopback port for Pulse |
| `PROMETHEUS_PORT` | `9090` | Compose | Host loopback port for Prometheus |
| `GRAFANA_PORT` | `3000` | Compose | Host loopback port for Grafana |
| `GRAFANA_ADMIN_USER` | `admin` | Compose | Grafana admin user |
| `GRAFANA_ADMIN_PASSWORD` | `pulse-local-admin` | Compose | Grafana admin password — change it in `.env` |

Copy `.env.example` to `.env` for Compose. The Go binary reads environment variables directly; it does not parse `.env` files.

## SQLite, CGO and database persistence

### Why CGO and what is needed

`github.com/mattn/go-sqlite3` compiles SQLite's C amalgamation through CGO. Set `CGO_ENABLED=1` and have a C compiler available:

| Environment | Requirement |
| --- | --- |
| Linux (Debian/Ubuntu) | `build-essential` (gcc, libc6-dev, make) |
| macOS | Xcode Command Line Tools (`clang`) |
| Windows | MSYS2 MinGW-w64 gcc (for example `pacman -S mingw-w64-x86_64-gcc`) on `PATH`; verify with `gcc --version` |
| Docker | Builder image `golang:1.27.5-bookworm` installs `gcc` and `libc6-dev`; build runs with `CGO_ENABLED=1 GOOS=linux` |
| Jenkins EC2 | User data installs `gcc`, `make`, Go 1.27.5; pipeline sets `CGO_ENABLED=1` |
| Runtime container | `debian:bookworm-slim` (glibc) — matches the builder's libc, includes `ca-certificates` and `curl`; **not** scratch or an incompatible distroless image |

Without CGO the build fails or the SQLite driver is unavailable. Do not disable CGO for this project.

### SQLite configuration

- Driver: `database/sql` + `github.com/mattn/go-sqlite3`.
- DSN: `_foreign_keys=on`, `_journal_mode=WAL`, `_busy_timeout=5000`, `_synchronous=NORMAL`, `_txlock=immediate`.
- Pool: `SetMaxOpenConns(4)`, `SetMaxIdleConns(4)`, `SetConnMaxIdleTime(5m)`, `SetConnMaxLifetime(1h)` — WAL lets readers proceed while a check writes.
- Schema migrations are embedded SQL files applied in transactions and tracked in `schema_migrations`.
- Checks reference monitors with `ON DELETE CASCADE`; deleting a monitor removes its history atomically.
- All timestamps are stored as fixed-width UTC text (millisecond precision) so lexical order is chronological.
- Graceful shutdown order: HTTP server drains → monitoring engine stops cron and waits for in-flight checks → database closes.

### Persistence and backup notes

- **Local binary:** `./data/pulse.db` (plus `-wal` and `-shm` while running). Stop Pulse before copying the file, or use `sqlite3 data/pulse.db ".backup 'backup.db'"` so WAL contents are included.
- **Docker Compose:** named volume `pulse-data` mounted at `/data`; `docker compose down` keeps it, `docker compose down -v` deletes it. If you switch Compose to a bind mount on Linux, make sure the mounted directory is writable by UID `10001`.
- **AWS ECS Fargate:** EFS access point `/pulse` mounted at `/data`; data persists across task replacement and redeployments, and is deleted when the EFS file system is destroyed (`terraform destroy`). Only one task may write the database at a time.
- **Limitations:** this is a single-node SQLite design for a portfolio/demo deployment. For multi-task or high-availability production use, move to a client-server database and remove the single-task constraint.

## Security considerations

- **SSRF protection.** Creating or updating a monitor validates the URL and resolves its host; the HTTP client also resolves and validates at dial time and dials only the validated public IPs, preventing DNS rebinding. Redirect targets are re-validated on every hop (max 5). `localhost`, private networks, link-local/cloud metadata, CGNAT, multicast, special-use and documentation ranges are blocked; links with credentials are rejected; environment HTTP proxies are disabled. Tests can enable private targets in code only — there is no environment flag to disable this protection.
- **No application authentication.** Pulse is single-operator and has no login, as specified. Do not expose the API or dashboard directly to the public internet without putting an authenticating proxy/VPN in front of it. In the AWS architecture the ALB is public for demonstration; restrict `app_allowed_cidr` or add HTTPS + authentication (for example ALB + OIDC/Cognito) before real use.
- **Private operations surfaces.** Jenkins has no inbound rules and is reached through SSM port forwarding; its IMDS requires IMDSv2. Prometheus and Grafana bind to `127.0.0.1` in Compose; Grafana disables anonymous access and sign-up and uses `.env` credentials. In AWS, `/metrics` is denied at the ALB unless the source CIDR is explicitly allowlisted; Prometheus/Grafana are not deployed publicly.
- **Least-privilege IAM.** ECS execution role: ECR pull for the Pulse repository + CloudWatch Logs writes for its log group. ECS task role: no AWS API permissions. Jenkins role: SSM core + ECR push to the Pulse repository + ECS register/update/describe + `iam:PassRole` only for the two ECS task roles, conditioned on `ecs-tasks.amazonaws.com`. No long-lived AWS keys in Jenkins or the repository.
- **Secrets.** No credentials are hardcoded. The Grafana default in Compose is for local development only; override `GRAFANA_ADMIN_PASSWORD` in `.env`. Terraform takes credentials from the standard AWS provider chain (environment, shared config/SSO, or instance role) and never stores them.
- **Transport.** Local and ALB listeners are HTTP for a self-contained demo. For production, add an ACM certificate and an HTTPS listener (redirect 80 → 443), and enable HSTS. EFS is encrypted at rest and in transit (TLS); ECR uses AES-256; EBS root volume on Jenkins is encrypted; S3 state bucket example enables encryption.
- **HTTP headers and inputs.** Dashboard responses include CSP (`default-src 'self'`, fonts allowlisted to Google Fonts), `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY` and `Referrer-Policy: no-referrer`. Request bodies are limited to 64 KiB and unknown JSON fields are rejected. SQL uses bound parameters; frontend renders API data with `textContent`, never as HTML.
- **Container.** Runs as non-root UID/GID 10001; runtime image contains only the binary, CA certificates and curl for the health check.
- **Check targets.** Monitoring sends real GET requests to the URLs you configure. Respect target terms and rate limits; check intervals below 5 seconds are rejected.

## AWS cost considerations

Prices vary by region and change over time; treat this as an order-of-magnitude estimate for a single environment left running 24/7 in `us-east-1`, not a quote:

| Resource | Cost driver | Rough monthly order |
| --- | --- | --- |
| NAT Gateway | 1 gateway + data processing | ~$33 + data |
| Application Load Balancer | hourly + LCU | ~$18–25 |
| EC2 Jenkins | `t3.medium` on-demand + 30 GB gp3 | ~$30–35 |
| ECS Fargate | 0.25 vCPU / 0.5 GB, 1 task | ~$9–12 |
| ECR / EFS / CloudWatch Logs / Alarms / SNS | small storage and requests | a few dollars |
| **Total** | | **roughly $90–110/month** if left running |

Ways to keep the bill down: use `t3.small`/`t3.micro` only if your Jenkins builds fit (CGO + Docker builds are memory-hungry), shorten `log_retention_days`, leave `alarm_email` empty if you do not need email, and run `terraform destroy` when you are done. This configuration deliberately uses a **single NAT Gateway** instead of one per AZ to reduce cost; that is a single point of failure for private egress. It creates no Kubernetes, RDS, ALB second listener or Managed Grafana/Prometheus resources.

## Infrastructure destruction and cleanup

```bash
# AWS — destroys VPC, ALB, NAT Gateway + EIP, ECS, ECR (including images), EFS (including SQLite data), CloudWatch log group, EC2 Jenkins and IAM roles
cd terraform
terraform destroy
```

- `terraform destroy` deletes the EFS file system, so the AWS SQLite database is permanently lost; take a backup first if you need it.
- ECR has `force_delete = true`, so image cleanup does not block destroy.
- If you configured an S3 backend, the state bucket and lock table are not managed by this configuration and are intentionally left in place; delete them separately if no longer needed.
- Check the AWS console for any resources in a failed state (for example a NAT Gateway EIP) if the destroy is interrupted.

```bash
# Local Docker Compose — stop containers and delete named data volumes
docker compose down -v

# Local binary
rm -rf data/
```

## Assumptions and limitations

- Single operator, no authentication, no billing/multi-user features, no microservices and no Kubernetes — by design for a compact portfolio project.
- SQLite + EFS is a single-task design; horizontal scaling requires a client/server database.
- Jenkins is private and reached via SSM, so Jenkins itself is not exposed as a public URL; GitHub webhooks for automatic builds need a reachable endpoint (not included) — trigger builds manually or via polling.
- AWS resources are defined and validated as Terraform, but deployment requires your own AWS credentials and authorization; this repository never applies or deploys automatically.
- Demo endpoints depend on `httpbin.org` availability; rate limits or outages are real check results, not UI errors.

## Possible next steps

- Authenticating proxy or OIDC in front of the dashboard, and HTTPS on the ALB.
- Swap SQLite for PostgreSQL to allow multiple ECS tasks and zero-downtime rolling deployments.
- Publish the Grafana dashboard as a shareable JSON model or add alert rules in Grafana.
- Optional notification channels on state changes (email/Slack/webhook).

## Credits

Frontend direction and craft follow the `frontend-design` skill; its unslop audit references adapt work by Damir Sokolovsky (CC BY 4.0). See [`DIRECTION.md`](DIRECTION.md) for the locked brief.
