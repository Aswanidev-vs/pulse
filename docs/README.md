# Pulse documentation

This folder is the complete, step-by-step guide set for Pulse — a small HTTP uptime monitoring platform built with Go, SQLite (CGO), vanilla HTML/CSS/JavaScript, Docker Compose, Prometheus, Grafana, Terraform on AWS, and a Jenkins CI/CD pipeline.

The project is designed for learning and portfolio demonstration. Every guide explains **what to run, what should happen, and how to fix it when it does not**.

## Start here

| If you want to… | Read |
| --- | --- |
| Do the whole project from zero, in order | **[Complete walkthrough — do everything](00-complete-walkthrough.md)** |
| Run and develop the Go app on your machine | [Local development](01-local-development.md) |
| Run Pulse + Prometheus + Grafana with Docker | [Docker and Docker Compose](02-docker-compose.md) |
| Call every REST endpoint and understand the JSON | [API reference](03-api-reference.md) |
| Understand checks, intervals, UP/DOWN rules and SSRF protection | [Monitoring engine and SSRF](04-monitoring-and-ssrf.md) |
| Read metrics, write PromQL, use the Grafana dashboard | [Prometheus and Grafana](05-prometheus-grafana.md) |
| Deploy the AWS infrastructure with Terraform | [AWS Terraform deployment](06-aws-terraform.md) |
| Run Terraform inside Docker (no local Terraform install) | [Terraform in Docker](09-terraform-in-docker.md) |
| Set up Jenkins and run the CI/CD pipeline | [Jenkins CI/CD](07-jenkins-cicd.md) |
| Operate, secure, back up, troubleshoot and destroy everything | [Operations, security and cleanup](08-operations-security-cleanup.md) |

Each guide ends with links to the next logical guide, so you can read them in order (`00` → `08`) or jump straight to the task you need.

## Guides at a glance

| # | Guide | What it covers | Needs AWS? |
| --- | --- | --- | --- |
| 00 | [Complete walkthrough](00-complete-walkthrough.md) | One linear path: local Go run → Docker Compose → observability → API tour → Terraform AWS → Jenkins → verification → cleanup, with every AWS CLI command inline and collected in an ordered runbook | Only for the AWS half |
| 01 | [Local development](01-local-development.md) | Go 1.27.5 + CGO + GCC setup, running natively, env vars, SQLite, Make targets, tests, Windows notes | No |
| 02 | [Docker and Docker Compose](02-docker-compose.md) | Multi-stage CGO image, Compose services, ports, healthchecks, persistence test, resets, troubleshooting | No |
| 03 | [API reference](03-api-reference.md) | Every endpoint, request/response models, validation, error codes, curl walkthrough | No |
| 04 | [Monitoring engine and SSRF](04-monitoring-and-ssrf.md) | Scheduler, overlap guard, UP/DOWN rules, redirects, timeouts, SSRF layers, strip buckets, tests | No |
| 05 | [Prometheus and Grafana](05-prometheus-grafana.md) | Metrics reference, PromQL cookbook, provisioning, dashboard panels, private scraping, troubleshooting | No |
| 06 | [AWS Terraform deployment](06-aws-terraform.md) | VPC, NAT, ALB, ECR, ECS Fargate, EFS, CloudWatch, Jenkins EC2, outputs, bootstrap, remote state, destroy | **Yes** |
| 07 | [Jenkins CI/CD](07-jenkins-cicd.md) | SSM access, initial setup, pipeline job, parameters, nine stages, deploy verification, rollback, IAM | **Yes** |
| 08 | [Operations, security and cleanup](08-operations-security-cleanup.md) | Health checks, logs, backups, security model, cost, full cleanup checklist, troubleshooting matrix, exercises | Mostly AWS for destroy |
| 09 | [Terraform in Docker](09-terraform-in-docker.md) | Docker runner image with Terraform 1.10.5 + AWS CLI v2 + jq; bash/PowerShell wrappers, Make targets, SSO login in container, backend/S3, outputs, destroy | **For plan/apply** |

## Recommended learning path

1. **Run it natively** — [Local development](01-local-development.md). Watch the first checks arrive and use the dashboard.
2. **Read how checks work** — [Monitoring engine and SSRF](04-monitoring-and-ssrf.md). Try adding a blocked URL and see the error.
3. **Learn the API** — [API reference](03-api-reference.md). Create, update, list checks and delete a monitor with `curl`.
4. **Run the full local stack** — [Docker and Docker Compose](02-docker-compose.md). Verify SQLite survives a container restart.
5. **Explore observability** — [Prometheus and Grafana](05-prometheus-grafana.md). Run the PromQL queries and open the provisioned dashboard.
6. **Provision AWS** — [AWS Terraform deployment](06-aws-terraform.md). Apply the stack, collect the outputs, and connect to Jenkins over SSM. Prefer containers? Run every Terraform command with the Docker runner in [Terraform in Docker](09-terraform-in-docker.md) instead of installing Terraform locally.
7. **Deploy through CI/CD** — [Jenkins CI/CD](07-jenkins-cicd.md). Run the first pipeline build, watch the SHA-tagged image go from commit to ECS, and verify `/healthz`.
8. **Operate and clean up** — [Operations, security and cleanup](08-operations-security-cleanup.md). Check logs, alarms, cost and destroy the environment.

If you only have 30 minutes, do steps 1, 4 and 5 — the entire local application and observability stack works without any AWS account.

## What has been verified

| Area | Status |
| --- | --- |
| Go build, tests, vet, formatting | Verified — 58 tests pass on Go 1.27.5; `go vet` and `go test ./...` clean |
| Monitoring engine + SSRF unit tests | Verified — httptest-based tests for UP/DOWN, timeouts, redirects, overlap guard, blocked IPs/hosts, dial-time checks |
| REST API and dashboard | Verified locally — 40/40 API checks and 27/27 browser checks (add/edit/delete, SSRF error, filters, polling, responsive 375–1920 px) |
| Docker image | Verified — built with `golang:1.27.5-bookworm` + GCC/CGO, runs on `debian:bookworm-slim` as UID 10001 |
| `docker compose up --build` | Verified — Pulse, Prometheus and Grafana all become healthy; SQLite persists across `docker compose restart pulse` |
| Prometheus + Grafana provisioning | Verified — target `pulse` UP; Grafana requires login; datasource healthy; 12-panel dashboard loaded in folder **Pulse** |
| Container vulnerability scan | Verified with Trivy `aquasec/trivy:0.77.0` — 0 HIGH/CRITICAL findings on the final image |
| Terraform | Verified offline — `terraform fmt -check -recursive`, `terraform init -backend=false`, `terraform validate` pass (AWS provider 5.100.0) |
| Terraform in Docker | Verified — `pulse-terraform:1.10.5` image builds, wrappers run Terraform + AWS CLI + jq, and containerized `init -backend=false`, `fmt -check -recursive`, `validate` pass |
| Jenkinsfile | Verified offline — Groovy parse, shell syntax, and task-definition/deploy logic with mocked `aws` CLI; **not run on a live Jenkins** |
| Live AWS deployment | **Not applied** — no AWS credentials were used. Terraform is ready; follow guide 06 with your own account |

## Conventions used in these guides

- Commands run from the **project root** (`pulse/`) unless a step says otherwise. On Windows, Git Bash is assumed for `bash` blocks; `terraform`/AWS commands work the same in PowerShell once quotes are adjusted.
- Local URLs use `http://localhost:8080` (Pulse), `http://localhost:9090` (Prometheus) and `http://localhost:3000` (Grafana). If a port is taken, override it in `.env` — for example `GRAFANA_PORT=3001`. On the machine this project was tested on, port 3000 was busy, so tests used `GRAFANA_PORT=13001`.
- Placeholders look like `<monitor-id>`, `<region>`, `<instance-id>`, `<command-id>`, `<sha>`. Replace them with the value from your previous command or `terraform output`.
- The default AWS naming prefix is `pulse-dev` (`project_name = "pulse"`, `environment = "dev"`).
- **No authentication:** Pulse's dashboard and API have no login. Keep them local, or put an authenticated proxy in front before exposing them. The AWS ALB setup is intentionally a simple public HTTP demo; see guide 08 for the security discussion.
- **Costs:** Terraform creates real, billable AWS resources (NAT Gateway, ALB, EC2, Fargate, EFS, and more). Read the cost section in guide 06/08 and run `terraform destroy` when finished.

## The dashboard

| Desktop | Mobile |
| --- | --- |
| ![Pulse dashboard desktop](screenshots/dashboard-desktop.png) | ![Pulse dashboard mobile](screenshots/dashboard-mobile.png) |

The design direction is documented in [`../DIRECTION.md`](../DIRECTION.md): every endpoint is shown as a 30-beat rhythm strip on one shared 15-minute clock, with the selected endpoint's inspector beside it.

## Back to the root README

The concise project overview, feature list, architecture diagram, API summary and commands live in [`../README.md`](../README.md).
