# Operations, security and cleanup guide

This is the day-2 guide: how to check Pulse's health, read logs, run common tasks, back up data, understand the security model and cost, clean everything up, and troubleshoot failures across every layer.

> Pulse is a learning/portfolio project. It has **no user authentication**. Keep it local or behind an authenticating proxy; see [Security model](#security-model).

## At a glance

| Task | Jump to |
| --- | --- |
| Health checks and status commands | [Health and status checks](#health-and-status-checks) |
| Logs and debugging | [Logs](#logs) |
| Restart, deploy, reset, update | [Common operational tasks](#common-operational-tasks) |
| Back up or restore SQLite | [Backups and data lifecycle](#backups-and-data-lifecycle) |
| Security model and exposed surfaces | [Security model](#security-model) |
| Cost drivers | [Cost considerations](#cost-considerations) |
| Destroy local and AWS resources | [Cleanup checklist](#cleanup-checklist) |
| Something is broken | [Troubleshooting matrix](#troubleshooting-matrix) |

---

## Health and status checks

### Local Go binary

```bash
curl -s http://localhost:8080/healthz
curl -s http://localhost:8080/api/stats
curl -s http://localhost:8080/metrics | grep -E '^pulse_(monitor_up|monitors_total|uptime_check_failures_total)'
```

- `/healthz` returns `200 {"status":"ok","version":"dev","time":"..."}` when SQLite answers, or `503 {"status":"degraded"}` when the DB ping fails.
- `/api/stats` gives counts, overall uptime, average latency and last check time.
- The logs are JSON lines on stdout. Startup logs include `storage ready`, `monitoring engine started`, `http server listening`.

### Docker Compose

```bash
docker compose ps                         # service status + health
docker compose logs --tail=50 pulse
curl -s http://localhost:8080/healthz
curl -s http://localhost:9090/-/healthy
curl -s http://localhost:9090/-/ready
curl -s -u admin:<GRAFANA_ADMIN_PASSWORD> http://localhost:3000/api/health
```

Expected: `pulse`, `prometheus`, and `grafana` are `Up ... (healthy)`. Grafana's first start can take up to ~2 minutes (start period 120 s, retries 8).

### AWS deployment

```bash
cd terraform
APP_URL=$(terraform output -raw app_url)

curl -s "$APP_URL/healthz"
curl -s -o /dev/null -w '/metrics -> HTTP %{http_code}\n' "$APP_URL/metrics"   # 403 expected from the public internet

aws ecs describe-services --region us-east-1 --cluster pulse-dev --services pulse-dev \
  --query 'services[0].{status:status,running:runningCount,desired:desiredCount,pending:pendingCount,taskDefinition:taskDefinition,rollout:deployments[0].rolloutState,events:events[0:3].message}' \
  --output json

aws elbv2 describe-target-health --region us-east-1 \
  --target-group-arn "$(aws elbv2 describe-target-groups --region us-east-1 --names pulse-dev-tg --query 'TargetGroups[0].TargetGroupArn' --output text)" \
  --query 'TargetHealthDescriptions[].TargetHealth.{state:State,reason:Reason}' --output table

aws cloudwatch describe-alarms --region us-east-1 --alarm-name-prefix pulse-dev- \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue}' --output table
```

Expected: `/healthz` returns the Git SHA from the last Jenkins deploy as `version`; `/metrics` returns 403; ECS is `ACTIVE` with `runningCount == desiredCount == 1`; ALB targets are `healthy`; alarms are `OK` (or `INSUFFICIENT_DATA` briefly after creation).

> `/metrics` returning 403 is **correct** for a normal client. Only sources in `prometheus_allowed_cidr` are forwarded through the ALB. To verify the app's own metrics behind the block, run `curl` against the task from inside the VPC (or temporarily scrape from an allowlisted host), or rely on the local Compose stack.

---

## Logs

Pulse logs structured JSON via `log/slog`. Common fields: `time`, `level`, `msg`; HTTP request logs add `method`, `path`, `status`, `duration_ms`, `request_id`; errors include `error`.

Only API mutations (POST/PUT/DELETE/PATCH) and error responses (4xx/5xx), plus failing health checks, are logged — successful GETs, static files, health probes, and Prometheus scrapes are skipped to avoid noise. API metrics still count every instrumented request.

| Where | Command / location |
| --- | --- |
| Native binary | Logs appear in the terminal running `go run` / `./bin/pulse` |
| Compose, Pulse | `docker compose logs -f pulse` |
| Compose, Prometheus | `docker compose logs -f prometheus` |
| Compose, Grafana | `docker compose logs -f grafana` |
| AWS, Pulse container | `aws logs tail /ecs/pulse-dev --follow --region us-east-1` (also in CloudWatch Logs console, log group `/ecs/pulse-dev`, stream prefix `pulse`) |
| AWS, ECS scheduling/health events | `aws ecs describe-services ... --query 'services[0].events[0:10]'` |
| AWS, Jenkins startup/user-data | SSM session → `sudo tail -n 200 /var/log/cloud-init-output.log` |
| AWS, Jenkins service | SSM session → `sudo journalctl -u jenkins -n 100 --no-pager` |

**CloudWatch scope:** only the Pulse container uses the `awslogs` driver. Jenkins logs stay on the EC2 instance (SSM access); CloudWatch alarms are metrics-based, not log-metric filters.

---

## Common operational tasks

| Task | Local | Docker Compose | AWS |
| --- | --- | --- | --- |
| Start | `make run` or `go run ./cmd/pulse` | `docker compose up -d --build` | Handled by ECS; first image via Jenkins pipeline |
| Stop gracefully | `Ctrl+C` (drains HTTP, checks, DB) | `docker compose stop pulse` | `aws ecs update-service ... --desired-count 0` then later `--desired-count 1` (remember to restore Terraform state) |
| Restart | stop + start | `docker compose restart pulse` | Force replacement: `aws ecs update-service --cluster pulse-dev --service pulse-dev --force-new-deployment` |
| Add/edit/delete endpoint | Dashboard or API | Same | Dashboard at `app_url` |
| Change check timeout or interval limits | Env vars before `go run` | Edit `docker-compose.yml` env values, then `docker compose up -d` | Edit env in `terraform/modules/ecs/main.tf`, `terraform apply`, then run Jenkins pipeline so the new task definition is deployed |
| Upgrade Pulse code | Rebuild/run | `docker compose up -d --build` | Commit + push, run Jenkins pipeline |
| Inspect DB | `sqlite3 data/pulse.db` (if installed) | `docker compose exec pulse ls -la /data` | EFS mounted at `/data` in the task; inspect via EFS/console tooling |
| Tail logs | terminal | `docker compose logs -f pulse` | `aws logs tail /ecs/pulse-dev --follow` |
| Reset data | stop, delete `data/` | `docker compose down -v` (deletes all volumes) | `terraform destroy` removes EFS; for app-only reset there is no reset button |

**About changing env vars in AWS:** Terraform's ECS module has `lifecycle { ignore_changes = [task_definition] }` because Jenkins owns task-definition revisions. If you change container env/CPU/memory in Terraform, `terraform apply` registers a new task-definition revision but the ECS service keeps using the last revision Jenkins registered. Run the Jenkins pipeline afterwards: it reads the latest task-definition family revision, swaps in the new image, registers a new revision and updates the service. Service-level changes (desired count, alarms, networking, ALB rules) apply directly through Terraform.

**Updating dashboard / strip window:** the 10-second polling interval, 30-second bucket width and 30-bucket count live at the top of `web/js/app.js` (`POLL_MS`, `BUCKET_MS`, `BUCKET_COUNT`). Rebuild the binary/image after changing them; increase `RecentChecksLimit` in storage only if you need more than 120 checks per monitor in `recent_checks`.

**Rolling back an AWS deployment:** see [Step 10 — Rollback and failure recovery](07-jenkins-cicd.md#step-10--rollback-and-failure-recovery).

---

## Backups and data lifecycle

### What data exists

- SQLite database file `pulse.db` (plus `pulse.db-wal` and `pulse.db-shm` while the process is running) contains monitors, all checks, and the demo-seed marker.
- Check history is **not pruned automatically**. Each monitor runs at its interval forever (a 15-second monitor writes ~5,760 rows/day). For a learning project this is fine; for long-running use, add a retention job or periodically reset the database.
- Grafana state (`grafana-data` volume) holds users/preferences; dashboards and data sources are provisioned from files and can always be recreated. Prometheus data is in `prometheus-data` and is disposable for local learning.

### Native binary backup

Stop Pulse first so WAL contents are consistent, then copy the database:

```bash
# stop Pulse (Ctrl+C), then:
cp data/pulse.db /path/to/backup/pulse-$(date +%Y%m%d).db
# remove stale sidecar files if you restore into a fresh directory
```

If `sqlite3` is installed, an online consistent backup while Pulse is running is also possible:

```bash
sqlite3 data/pulse.db ".backup 'pulse-backup.db'"
```

Restore: stop Pulse, replace `data/pulse.db` with the backup, delete any `pulse.db-wal` / `pulse.db-shm` files, start Pulse.

### Docker Compose backup and restore

Stop the app container for a consistent copy, then tar the named volume (Compose prefixes volumes with the project name; confirm the exact name with `docker volume ls | grep pulse`):

```bash
docker compose stop pulse
docker run --rm -v pulse_pulse-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/pulse-data-backup.tgz -C /data .
docker compose start pulse
```

Restore:

```bash
docker compose stop pulse
docker run --rm -v pulse_pulse-data:/data -v "$PWD":/backup alpine \
  sh -c 'rm -rf /data/* && tar xzf /backup/pulse-data-backup.tgz -C /data'
docker compose start pulse
```

### AWS EFS backup limitations

The SQLite database lives on the EFS file system created by Terraform (`efs_file_system_id` output). EFS survives task restarts and deployments, but **no AWS Backup plan or automatic snapshot is configured** in this project. `terraform destroy` permanently deletes the file system and database.

For real use, add an AWS Backup plan for EFS (or copy the database periodically to S3). Do not assume the demo EFS setup is a backup strategy.

### Resetting data

| Environment | Reset |
| --- | --- |
| Native | Stop Pulse, delete `data/` (or `make clean-data`), restart — demo endpoints are seeded again if `PULSE_SEED_DEMO=true` |
| Compose | `docker compose down -v` then `docker compose up -d --build` |
| AWS | Destroy and re-apply, or delete monitors in the dashboard (EFS database file persists otherwise) |

---

## Security model

### Exposed surfaces

| Surface | Local | AWS | Control / note |
| --- | --- | --- | --- |
| Pulse dashboard + API | `127.0.0.1:8080` in Compose; `:8080` when run natively | Public ALB HTTP :80 (or `app_allowed_cidr`) | **No authentication.** Restrict network access or add an authenticating proxy before sharing |
| `/metrics` | Same port as Pulse, loopback in Compose | Blocked at ALB with fixed 403; only `prometheus_allowed_cidr` (max 5 CIDRs) passes | Priority 10 allowlist rule, priority 20 deny rule |
| Prometheus | `127.0.0.1:${PROMETHEUS_PORT:-9090}` only | Not deployed by Terraform | No auth — never bind publicly |
| Grafana | `127.0.0.1:${GRAFANA_PORT:-3000}` only | Not deployed by Terraform | Login required; sign-up and anonymous access disabled; change default local password |
| Jenkins UI/SSH | n/a | Private subnet, security group has **no ingress rules**; reached with SSM Session Manager port forwarding | No SSH key pair, no public 8080/22; IMDSv2 required |
| SQLite | Local file / named volume | EFS in private subnets, mount targets accept NFS 2049 only from the ECS security group | Encrypted at rest; transit encryption enabled |
| ECR / CloudWatch | n/a | Private via IAM; ECR repo is immutable and scanned on push | Jenkins instance-profile permissions are scoped to this repo/service/roles |

### Application protections already implemented

- **SSRF-safe monitoring** — URL parsing restrictions, hostname blocklist, DNS/IP policy blocking loopback/private/link-local/metadata/CGNAT/reserved ranges, dial-time re-resolution with IP pinning, redirect revalidation, environment proxies disabled. See [Monitoring engine and SSRF](04-monitoring-and-ssrf.md#ssrf-protection-in-detail).
- **Input validation** — strict JSON (64 KiB limit, unknown fields rejected, one JSON object), name 1–80 characters, interval 5–86400 s (configurable), UUID path validation, `limit` 1–200.
- **Security headers** — CSP allowing only self + Google Fonts, `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`; API responses `Cache-Control: no-store`.
- **XSS-safe frontend** — DOM built with `createElement`/`textContent`; API data is never injected as HTML; CSP blocks inline scripts/styles.
- **SQL** — bound parameters everywhere; foreign keys on; delete cascades check history.
- **Containers** — non-root UID/GID 10001, minimal runtime (binary + CA certs + curl), healthcheck.
- **Secrets** — none in code or Jenkinsfile. AWS auth uses the Jenkins EC2 instance profile; Terraform uses your normal AWS provider credentials. `.env`, `terraform.tfvars`, `backend.tf`, and state files are git-ignored.

### What is deliberately missing (learning-project scope)

- **No login/authorization, no multi-user support, no rate limiting, no audit log.**
- **No HTTPS listener** on the ALB (HTTP :80 only). For real use: request an ACM certificate, add an HTTPS :443 listener, redirect HTTP → HTTPS, and consider HSTS.
- **No WAF, custom domain/Route53, private hosted zone, or ALB authentication.** The dashboard is open to anyone who can reach the ALB unless you narrow `app_allowed_cidr`.
- **No Prometheus/Grafana in AWS** — local Compose provides them; AWS exposes metrics only through the allowlist rule. Amazon Managed Service for Prometheus/Grafana would cost extra and is not provisioned.
- **Single-task SQLite on EFS.** `desired_count` is validated to 1 because two writers would corrupt the database. Expect brief downtime on each deploy.
- **No GitHub webhook** — Jenkins is private, so builds are started manually from the Jenkins UI.
- **No automated backups or check-history retention.**

### Recommendations before sharing a deployment

1. Restrict `app_allowed_cidr` to your IP/VPN, or put CloudFront/WAF or an OIDC proxy in front; add real authentication.
2. Add ACM + HTTPS and stop serving plain HTTP.
3. Change the local Grafana password in `.env`; never port-forward Grafana/Prometheus publicly without auth.
4. Keep AWS credentials out of the repository; use SSO/short-lived credentials; never commit `terraform.tfvars` or state.
5. Use a sandbox AWS account and set an AWS Budget alert before applying.
6. Pin dependency/tool versions deliberately when you upgrade.

---

## Cost considerations

The local project costs nothing. AWS resources are billed while they exist, even if nobody visits the dashboard. Rough order of magnitude for `us-east-1`, 24/7, single dev environment (verify current prices in the AWS Pricing Calculator — not a quote):

| Resource | Main cost driver | Rough monthly |
| --- | --- | --- |
| NAT Gateway | 1 gateway-hour charge + data processed | ~$33 + data |
| Application Load Balancer | hourly + LCU | ~$18–25 |
| EC2 Jenkins (`t3.medium`) | on-demand hours + 30 GB gp3 | ~$30–35 |
| ECS Fargate | 0.25 vCPU / 0.5 GiB, 1 task | ~$9–12 |
| EFS / ECR / CloudWatch Logs / Alarms / SNS | storage, requests, logs | a few dollars |
| **Total** | | **roughly $90–110/month** |

Cost-control tips:

- Run `terraform destroy` as soon as you finish experimenting; you can re-apply later.
- Keep a **single** NAT Gateway (already configured) — one per AZ would roughly double NAT cost.
- Use `log_retention_days = 7` or `3` in `terraform.tfvars` if you do not need 14 days of logs.
- Leave `alarm_email` empty if you do not need email; the alarms themselves are free-tier-cheap, SNS notifications are negligible.
- Avoid pushing images in a tight loop from Jenkins; each image adds ECR storage, though lifecycle rules clean untagged/old images.
- Delete the S3 state bucket and any DynamoDB lock table when you abandon a remote-state setup.
- Set an AWS Budget (e.g., $25 or $100) with email alerts before your first apply.

---

## Cleanup checklist

### Local

- [ ] Stop a native Pulse process with `Ctrl+C`.
- [ ] `docker compose down -v` from `pulse/` — removes Pulse, Prometheus, Grafana containers, network, and the `pulse-data`, `prometheus-data`, `grafana-data` volumes.
- [ ] Optional: `rm -rf data bin` and delete any `pulse-data-backup.tgz` you no longer need.
- [ ] Optional Docker cleanup: `docker image rm pulse:local` and prune dangling images if you want disk space back.
- [ ] Close any SSM port-forward terminal.

### AWS

- [ ] From `pulse/terraform`: `terraform destroy` and confirm. If you used a remote backend, run it with the same backend configuration and profile.
- [ ] Verify `terraform destroy` completed without errors. Read the output for leftovers.
- [ ] If destroy fails (common causes: ECS tasks still draining, ENIs still attached, S3/state lock, dependency ordering), wait a minute and run `terraform destroy` again. Avoid manually deleting resources Terraform still tracks unless you are prepared to reconcile state.
- [ ] In the AWS Console for your region, confirm there are no leftover: NAT Gateway, Elastic IP, Application Load Balancer, target group, EFS file system/mount targets, ECS cluster/service, ECR repository, CloudWatch log group `/ecs/pulse-dev`, alarms `pulse-dev-*`, EC2 instance `pulse-dev-jenkins`, IAM roles `pulse-dev-*`.
- [ ] Delete the S3 remote-state bucket and lock table (or DynamoDB table) separately if you created them — Terraform does not manage them.
- [ ] Delete any local `terraform.tfstate*`, `tfplan`, `taskdef.*.json`, or `.pulse-deploy.env` files if present; they are git-ignored but may contain account identifiers.
- [ ] Remove AWS CLI SSO sessions if desired (`aws sso logout`).

### Destroy order when you used remote state

1. `terraform destroy` (with the backend configured) removes the infrastructure but leaves the state bucket.
2. After confirming no state is needed, empty and delete the S3 bucket and lock table/DynamoDB table.

---

## Troubleshooting matrix

| Layer | Symptom | Likely cause | Fix |
| --- | --- | --- | --- |
| Local build | `CGO_ENABLED=0` / `gcc` / `sqlite3` compile errors | C compiler missing or CGO disabled | Set `CGO_ENABLED=1`, install GCC/MSYS2 MinGW, verify `gcc --version` → [Local development](01-local-development.md#troubleshooting) |
| Local build | `go: go.mod requires go >= 1.27.5` | Older Go toolchain | Install Go 1.27.5+ |
| Local run | `bind: address already in use` | Port 8080 taken | Set `PULSE_ADDR=:8081` (native) or `PULSE_PORT` in `.env` (Compose) |
| Local run | Dashboard empty after start | `PULSE_SEED_DEMO=false` or DB already seeded | Add an endpoint manually; delete `data/` to re-seed fresh |
| Dashboard | Demo 503 row is DOWN | Intentional demo failure | Expected; delete it if you only want green rows |
| Dashboard | Strip mostly grey | 15-minute window fills as checks run | Wait ~15 min (or reduce `BUCKET_COUNT`/`BUCKET_MS` in `web/js/app.js` for experiments) |
| API | `422 validation_error` on URL | SSRF policy blocked private/loopback/metadata/unresolvable host | Use a public URL; inspect `error.fields.url` → [Monitoring and SSRF](04-monitoring-and-ssrf.md) |
| API | `415 unsupported_media_type` | Missing `Content-Type: application/json` | Add the header to `curl`/client |
| API | `400 invalid_json` unknown field | Typo or extra field | Send only `name`, `url`, `interval_seconds` |
| Compose | `Cannot connect to the Docker daemon` | Docker Desktop/Engine not running | Start Docker Desktop / `sudo systemctl start docker` |
| Compose | Port 3000/8080/9090 already allocated | Another local service uses the port | Set `GRAFANA_PORT` / `PULSE_PORT` / `PROMETHEUS_PORT` in `.env`, re-run `docker compose up -d` |
| Compose | Grafana `health: starting` for a minute or two | First-run migrations | Wait up to ~2 minutes; check `docker compose logs grafana` |
| Compose | Grafana login rejects `.env` password | `grafana-data` volume was initialized with a previous password | Use old password, change in UI, or `docker compose down` then remove the `grafana-data` volume and start again |
| Compose | Prometheus target `pulse` down | Pulse not healthy yet or crashed | `docker compose ps`, `docker compose logs pulse`, open `http://localhost:8080/metrics` |
| Compose | `exec format error` on ARM Mac | Dockerfile builds `GOARCH=amd64` | Run with `DOCKER_DEFAULT_PLATFORM=linux/amd64` (emulation) or rebuild with `GOARCH=arm64` |
| Grafana | Panels empty | No scrapes yet / wrong time range | Wait 15–30 s, refresh, set time range to last 15 min / 1 h; check Prometheus target |
| Terraform | `terraform` requires ≥ 1.9 | Old Terraform | Install Terraform 1.10+ |
| Terraform | `No valid credential sources found` | AWS auth not configured in this shell | `aws sso login --profile ...`, `export AWS_PROFILE=...`; verify `aws sts get-caller-identity` |
| Terraform apply | Takes long / ECS service tasks failing | ECR repo empty (first apply) | Expected — push an image via Jenkins or bootstrap `latest`; see [AWS guide](06-aws-terraform.md) |
| Terraform | `desired_count must be 1` | Set `desired_count` > 1 | Keep it at 1 (single-writer SQLite on EFS) |
| Terraform | `InvalidParameterValue` EFS task definition | `efs_volume_configuration` misconfigured | Use the repo's module (authorization_config.access_point_id + transit_encryption ENABLED); re-run validate |
| AWS runtime | ECS tasks stop: `CannotPullContainerError` / image not found | Pipeline has not pushed the image yet, or wrong tag | Run the Jenkins pipeline; confirm image SHA tag in ECR |
| AWS runtime | ALB returns 503 | No healthy targets yet; task failing `/healthz`; wrong container port | Check ECS service events, task stopped reason, CloudWatch logs `/ecs/pulse-dev`, ALB target health |
| AWS runtime | Task can't reach ECR/CloudWatch/monitored URLs | NAT Gateway/private route table missing or broken | Verify private route table `0.0.0.0/0` → NAT Gateway and NAT is in a public subnet with EIP |
| AWS runtime | Public `/metrics` returns 200 | `prometheus_allowed_cidr` includes `0.0.0.0/0` or ALB rules changed | Set allowlist to a specific `/32` or `[]`; keep priority 20 deny rule |
| AWS runtime | SQLite resets after deploy | Task not mounting EFS (env changed?) | Verify access point mount at `/data`, UID 10001, task def volume; check EFS mount target/SG 2049 |
| Jenkins | SSM port-forward fails | Session Manager plugin missing; instance still booting; SSM role missing | Install plugin; wait for EC2 status checks/SSM online; verify instance profile; check `cloud-init-output.log` |
| Jenkins | Initial password command returns empty | SSM command still running or user data not finished | Wait a few seconds, query `get-command-invocation` again; check cloud-init |
| Jenkins | `go: command not found` or CGO test fails | User data still installing Go/gcc, or Jenkins PATH override not loaded | Wait for cloud-init to finish; SSM shell: `go version`, `gcc --version`; `sudo systemctl restart jenkins` |
| Jenkins | Trivy scan cannot download DB | No outbound internet via NAT | Check NAT/routes; verify Docker Hub reachable from instance |
| Jenkins | ECR push `tag already exists` | Re-running the same commit after an earlier push | Commit a fix so a new SHA is built, or manually point ECS at the already-pushed image revision |
| Jenkins | `wait services-stable` times out | Task fails to start / health check / insufficient memory | Describe ECS service events and CloudWatch logs; check task stopped reason (image, EFS, IAM, DB path) |
| Jenkins | AccessDenied during deploy | Parameter mismatch (cluster/service/family) or IAM policy missing | Use Terraform output values as parameters; confirm Jenkins instance profile is attached |
| Jenkins | `APP_URL` health check fails | ALB not reachable from Jenkins (for example `app_allowed_cidr` excludes the NAT Gateway's public IP), or the service is not actually healthy | Test `$APP_URL/healthz` from your machine; confirm `app_allowed_cidr` allows the NAT egress IP (default `0.0.0.0/0` does); leave `APP_URL` empty to skip just this optional check |
| Cleanup | `terraform destroy` fails on ENIs/SG | ECS tasks or ALB still releasing resources | Wait 1–2 minutes and retry; check state/console for leftovers |
| Cleanup | AWS bill continues | S3 state bucket, EIP, or NAT leftover, or another region | Check Billing/Cost Explorer; verify you ran destroy in the right profile/region; delete leftover state bucket |

More focused troubleshooting lives in each guide:

- [Local development troubleshooting](01-local-development.md#troubleshooting)
- [Docker Compose troubleshooting](02-docker-compose.md#troubleshooting)
- [Prometheus/Grafana troubleshooting](05-prometheus-grafana.md#8-troubleshooting)
- [AWS deployments troubleshooting](06-aws-terraform.md#troubleshooting)
- [Jenkins troubleshooting](07-jenkins-cicd.md#troubleshooting)

---

## Learning exercises (optional)

Useful next steps if you want to extend the project after the walkthrough:

1. **Change the timeline** — edit `BUCKET_MS` / `BUCKET_COUNT` in `web/js/app.js` and observe how the API's 120-check `recent_checks` window limits how far back a fast monitor can fill the strip.
2. **Add check-history retention** — a periodic cleanup in the engine deleting checks older than N days; think about indexes and WAL growth.
3. **Add a second metric label safely** — e.g., check result duration by scheme (`http`/`https`), keeping cardinality bounded.
4. **Add authentication** — a simple session or basic-auth middleware, or put an OIDC proxy in front; then look at the CSP and CORS implications.
5. **HTTPS on the ALB** — ACM certificate + HTTPS :443 listener + HTTP → HTTPS redirect; update `app_url` output and Jenkins `APP_URL` usage.
6. **Replace SQLite with PostgreSQL** — enables multiple ECS tasks and zero-downtime rolling deployments; update Terraform `desired_count` validation and remove EFS.
7. **Add an AWS Backup plan for EFS** and test restoring the database.
8. **Add GitHub webhook triggering** — Jenkins is private; expose a secured webhook path or use a self-hosted runner/poller.

---

## Related guides

- [Documentation index](README.md)
- [Complete walkthrough](00-complete-walkthrough.md)
- [AWS Terraform deployment](06-aws-terraform.md)
- [Jenkins CI/CD](07-jenkins-cicd.md)
- [Root README](../README.md)
