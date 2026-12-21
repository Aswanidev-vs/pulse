# 06 — AWS Terraform deployment

This guide provisions Pulse on AWS with Terraform: a two-AZ VPC, an internet-facing Application Load Balancer, an ECS Fargate service with SQLite on EFS, an immutable ECR repository, CloudWatch logs and alarms, and a private Jenkins build host reachable only through SSM. By the end you have a working ALB URL and a Jenkins host ready for the pipeline in [Jenkins CI/CD](07-jenkins-cicd.md).

> **Cost warning — read first.** This stack creates real, billable AWS resources: **roughly $90–110 per month** if left running 24/7 in `us-east-1` (see [What it costs](#what-it-costs)). Use a sandbox AWS account and run `terraform destroy` when finished (Step 14).

**Conventions.** Commands run from the **project root** (`pulse/`) unless a block says it runs from `pulse/terraform/`. Shell blocks are Git Bash / bash style; PowerShell users only change `export` and quoting. Replace `<placeholders>` with values from earlier commands.

## Verification status (read before you start)

| What | Status in this repository |
| --- | --- |
| Terraform configuration | **Validated offline** with Terraform 1.10.5: `terraform fmt -recursive -check` clean, `terraform init -backend=false`, `terraform validate` passed. AWS provider **5.100.0** is pinned in `terraform/.terraform.lock.hcl`. `.terraform/` was removed after validation. |
| Live AWS apply | **Not applied.** No AWS credentials were used during development, so the steps below were not executed against a live account. Commands are written from the actual configuration; timings and console wording are expectations, not recorded transcripts. |
| Application image | Built and tested locally; Trivy scan of the final image reported **0 HIGH/CRITICAL** (Go 1.27.5 stdlib, Debian 12.15 runtime). |
| Jenkinsfile | Parsed and shell-checked offline with mocked `aws`/`jq`; **not run on a live Jenkins** — see [Jenkins CI/CD](07-jenkins-cicd.md). |

## What Terraform builds

```text
Internet ──HTTP :80──▶ ALB (2 public subnets) ──▶ ECS Fargate task (2 private subnets) ──▶ EFS /data/pulse.db
                          │                              │
                          └── /metrics: 403 Forbidden ◀──┘  (forwarded only for prometheus_allowed_cidr)
Private subnets ──▶ single NAT Gateway ──▶ ECR, CloudWatch Logs, SSM, monitored URLs, package downloads
Jenkins EC2 (private subnet, no inbound) ◀── SSM port forwarding ── your browser at http://127.0.0.1:8080
```

| Module | What it creates |
| --- | --- |
| `modules/network` | VPC (`vpc_cidr`, default `10.0.0.0/16`; `/16`–`/20` allowed) with DNS support/hostnames, 2 AZs, 2 public subnets (`cidrsubnet(..., 8, 1/2)` → `10.0.1.0/24`, `10.0.2.0/24`), 2 private subnets (`cidrsubnet(..., 8, 11/12)` → `10.0.11.0/24`, `10.0.12.0/24`), Internet Gateway + public route table, **one** NAT Gateway + EIP in the first public subnet, and one private route table (`0.0.0.0/0` → NAT) shared by both private subnets. No subnet auto-assigns public IPs. |
| `modules/ecr` | Repository `pulse-dev`: `IMMUTABLE` tags, `scan_on_push = true`, AES256 encryption, `force_delete = true`, lifecycle rules (expire untagged images after 14 days; keep at most 30 images overall). |
| `modules/ecs` | Security groups for ALB, ECS and EFS; encrypted EFS file system (elastic throughput, mount targets in both private subnets, access point `/pulse`, POSIX UID/GID 10001); CloudWatch log group; ECS execution + task roles; ALB, target group, HTTP :80 listener and `/metrics` rules; ECS cluster, Fargate task definition and service; three CloudWatch alarms; optional SNS email topic. |
| `modules/jenkins` | Private-subnet Amazon Linux 2023 EC2 (AMI from public SSM parameter `/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64`), no inbound security group rules, IMDSv2 required, encrypted gp3 root volume, instance profile (role trusted by `ec2.amazonaws.com`, SSM core + scoped deploy policy) and user data installing Docker, Go 1.27.5, gcc, Java 21, AWS CLI v2, jq and Jenkins. |

### Naming contract

Defaults: `project_name = "pulse"`, `environment = "dev"` → local name `pulse-dev`. The Jenkinsfile defaults match; if you rename project/environment, update the pipeline parameters too.

| Resource | Name |
| --- | --- |
| Local prefix (`${project_name}-${environment}`) | `pulse-dev` |
| ECS cluster, ECS service, task definition family, ECR repository | `pulse-dev` |
| Task definition container / volume | `pulse` / `pulse-data` |
| CloudWatch log group (stream prefix `pulse`) | `/ecs/pulse-dev` |
| ALB / target group / listener tag | `pulse-dev-alb` / `pulse-dev-tg` / `pulse-dev-http` |
| Security groups | `pulse-dev-alb`, `pulse-dev-ecs`, `pulse-dev-efs`, `pulse-dev-jenkins` |
| ECS roles | `pulse-dev-ecs-execution` (inline policy same name), `pulse-dev-ecs-task` (no policies) |
| Jenkins role / instance profile / inline policy | `pulse-dev-jenkins` / `pulse-dev-jenkins` / `pulse-dev-jenkins-deploy` |
| CloudWatch alarms | `pulse-dev-alb-unhealthy-hosts`, `pulse-dev-alb-target-5xx`, `pulse-dev-alb-no-healthy-hosts` |
| SNS topic (only when `alarm_email` is set) | `pulse-dev-alarms` |
| Other tagged resources | VPC `pulse-dev-vpc`, IGW `pulse-dev-igw`, NAT `pulse-dev-nat`, EIP `pulse-dev-nat-eip`, route tables `pulse-dev-public-rt` / `pulse-dev-private-rt`, EFS `pulse-dev-pulse-data`, access point `pulse-dev-pulse-ap`, Jenkins EC2 `pulse-dev-jenkins` |

## What it costs

Rough order of magnitude for one environment running 24/7 in `us-east-1`; prices change, exclude data transfer, and are not a quote — confirm with the AWS Pricing Calculator.

| Resource | Cost driver | Rough monthly |
| --- | --- | --- |
| NAT Gateway | 1 gateway hourly + data processing | ~$33+ plus data |
| Application Load Balancer | hourly + LCU | ~$18–25 |
| EC2 Jenkins host | `t3.medium` on-demand + 30 GB gp3 | ~$30–35 |
| ECS Fargate | 0.25 vCPU / 0.5 GB, one task, 24/7 | ~$9–12 |
| ECR, EFS, CloudWatch Logs/Alarms, SNS, EIP | small storage and requests | a few dollars |
| **Total** | | **roughly $90–110/month** |

Ways to pay less: the configuration already uses a **single NAT Gateway** instead of one per AZ; shorten `log_retention_days`; leave `alarm_email` empty (alarms are still created, just without email actions); destroy when done. `t3.medium` is the default Jenkins size because CGO compilation, Docker builds and Trivy scans are memory-hungry — `t3.small` may work but is not guaranteed. Data transfer (NAT processing, ALB LCU, S3 state, outbound checks) is extra.

## Prerequisites

- An AWS account — a **sandbox account** is strongly recommended, because the first apply needs broad permissions: VPC/EC2 (VPC, subnets, NAT, EIP, security groups, EC2 instance), IAM (roles, inline policies, instance profile, policy attachment), ECR, ECS, EFS, ELBv2, CloudWatch (alarms, logs), SNS and SSM. Do not use the root user.
- **Terraform ≥ 1.9** (`versions.tf` requires `>= 1.9.0`; cross-variable validation needs 1.9). **Terraform ≥ 1.10 is recommended** — the S3 backend example uses the native lockfile `use_lockfile = true`, and 1.10.5 is what validated this repository.
- **AWS CLI v2** and the **Session Manager plugin** for `aws ssm start-session` (needed for Jenkins). `aws logs tail` also needs CLI v2.
- **Docker** only if you choose the manual bootstrap image (Step 7, Option B).
- Credentials come from the standard AWS provider chain (SSO, shared profile or environment variables). **Never put access keys in `.tfvars`, `.tf` files or the repository.**

## Step 1 — Configure AWS credentials and check who you are

```bash
aws --version                         # aws-cli/2.x ...
aws configure sso                     # or: aws configure --profile pulse-admin
export AWS_PROFILE=pulse-admin        # PowerShell: $env:AWS_PROFILE = "pulse-admin"
aws sts get-caller-identity
```

`aws sts get-caller-identity` must print an `Account`, `UserId` and an `Arn` for your IAM user/role (not `:root`). Environment-variable credentials work too (session only). Terraform uses the same chain; `aws_region` (default `us-east-1`) selects the region.

## Step 2 — Create your variables file

Run from `pulse/terraform/`:

```bash
cd terraform
cp terraform.tfvars.example terraform.tfvars
```

Edit `terraform.tfvars`. The defaults are safe sandbox starting points; the values most worth setting explicitly are `alarm_email` and (for anything shared) `app_allowed_cidr`. `terraform.tfvars`, `backend.tf`, `.terraform/`, `*.tfstate*` and `*.tfplan` are gitignored.

| Variable | Default | Notes |
| --- | --- | --- |
| `aws_region` | `us-east-1` | Region code matching `xx-name-N`. |
| `project_name` | `pulse` | 2–16 lowercase letters/digits/hyphens; part of every name. |
| `environment` | `dev` | 2–8 lowercase chars; suffix of every name. |
| `vpc_cidr` | `10.0.0.0/16` | Must be `/16`–`/20` (subnets use `cidrsubnet(..., 8, ...)`). |
| `instance_type` / `jenkins_volume_size` | `t3.medium` / `30` | Jenkins EC2 instance type / encrypted gp3 root volume in GiB (20–500). |
| `ecs_cpu` / `ecs_memory` | `256` / `512` | Must be a valid Fargate pair (256 with 512/1024/2048; 512 with 1024–4096; 1024 with 2048–8192; …). Validated. |
| `desired_count` | `1` | Validated to **exactly 1**: SQLite on EFS is single-writer. |
| `container_port` | `8080` | Keep `8080`. The task definition passes `PULSE_ADDR=:<port>`, but the image, its Docker `HEALTHCHECK` and the variable description all assume 8080; changing it is untested. |
| `image_tag` | `latest` | Bootstrap tag only. ECR is immutable; the Jenkins pipeline pushes commit-SHA tags and never `latest`. |
| `app_allowed_cidr` | `["0.0.0.0/0"]` | Who may reach the ALB on HTTP :80. Pulse has **no login**; narrow this (current IP: `curl -s https://checkip.amazonaws.com`) for anything shared. If narrowed, Jenkins' end-to-end `APP_URL` check exits via the NAT EIP (tag `pulse-dev-nat-eip` in the EC2 console) — allow that IP too or leave `APP_URL` empty. |
| `prometheus_allowed_cidr` | `[]` | Up to 5 IPv4 CIDRs allowed to scrape `/metrics` through the ALB. Empty = nobody (all `/metrics` requests get 403). |
| `alarm_email` | `""` | If set: SNS topic `pulse-dev-alarms`, an email subscription (confirm it!) and alarm actions. Empty = alarms only, no notifications. |
| `log_retention_days` | `14` | Must be a CloudWatch Logs retention value (1, 3, 5, 7, 14, 30, 60, 90, …). |

ECR lifecycle settings (`untagged_image_expiry_days = 14`, `max_image_count = 30`) live in `modules/ecr/variables.tf` and are not root variables.

## Step 3 — Initialize, format-check and validate

Still in `pulse/terraform/`:

```bash
terraform init
terraform fmt -check -recursive
terraform validate
```

Expected: `terraform init` downloads `hashicorp/aws` v5.100.0 (pinned by `.terraform.lock.hcl`) into `.terraform/` and ends with **"Terraform has been successfully initialized!"** (`terraform init -backend=false` is the validation-only variant). `terraform fmt -check -recursive` prints **nothing** and exits 0 — if it lists files, run `terraform fmt -recursive`. `terraform validate` prints **"Success! The configuration is valid."**

## Step 4 — Plan and review

```bash
terraform plan -out=tfplan
```

With the default `terraform.tfvars` the plan should report **`Plan: 51 to add, 0 to change, 0 to destroy.`** (counted from the configuration: 16 network + 2 ECR + 26 ECS + 7 Jenkins resources; each extra `app_allowed_cidr` entry adds 1, `alarm_email` adds 2, a non-empty `prometheus_allowed_cidr` adds 1 — derived offline, not from a live plan).

Review before applying: region, project, environment and CIDRs; `app_allowed_cidr` / `prometheus_allowed_cidr` exposure; `desired_count = 1`, `container_port = 8080`, `image_tag = "latest"`; and that nothing is destroyed or replaced. The saved plan guarantees `apply` runs exactly what you reviewed.

## Step 5 — Apply

```bash
terraform apply tfplan
```

Expected: **"Apply complete!"** plus the outputs (with the default variables the configuration has 51 resources, so you should see 51 added). This typically takes **about 10–15 minutes** (NAT Gateway, ALB, EFS mount targets and EC2 are slowest). Let it finish and keep the machine awake; if interrupted, fix the cause and re-run `terraform apply` (state is saved as resources are created, so it resumes).

Terraform **does not wait for the ECS service to become healthy** (`wait_for_steady_state` is not enabled). Right after apply, the service exists with `desired_count = 1`, but its tasks cannot start yet — see Step 6.

## Step 6 — Read the outputs and confirm the expected "empty registry" state

From `pulse/terraform/`, run `terraform output` (and `terraform output -raw <name>` for a single value). From the project root, prefix each command with `terraform -chdir=terraform`. Root outputs:

| Output | Meaning / consumer |
| --- | --- |
| `app_url` / `alb_dns_name` / `metrics_endpoint_note` | `http://<alb_dns_name>` public URL / ALB DNS name / reminder of the `/metrics` 403-allowlist behaviour. |
| `ecr_repository_url`, `ecr_repository_name`, `ecs_cluster_name`, `ecs_service_name`, `task_definition_family`, `container_name` | `<account>.dkr.ecr.<region>.amazonaws.com/pulse-dev`, `pulse-dev`, `pulse-dev`, `pulse-dev`, `pulse-dev`, `pulse` — use as Jenkins parameters. |
| `cloudwatch_log_group` / `efs_file_system_id` / `alarm_topic_arn` | `/ecs/pulse-dev` / EFS file system holding `pulse.db` / SNS topic ARN, or `null` when `alarm_email` is empty. |
| `jenkins_instance_id`, `jenkins_ssm_session_command`, `jenkins_port_forward_command` | Instance ID; interactive `aws ssm start-session --target i-… --region <region>` shell; ready-to-run `aws ssm start-session --target i-… --document-name AWS-StartPortForwardingSession …` port-forward command. |
| `jenkins_initial_password_command` / `jenkins_notes` | `aws ssm send-command … commands=["cat /var/lib/jenkins/secrets/initialAdminPassword"] …` (prints a command ID) / how Jenkins is accessed and what it can do. |

Check the ECS service from the **project root**:

```bash
aws ecs describe-services --cluster pulse-dev --services pulse-dev --region us-east-1 \
  --query 'services[0].{desired:desiredCount,running:runningCount,pending:pendingCount,rolloutState:deployments[0].rolloutState,reason:deployments[0].rolloutStateReason}' --output json
```

**Expected now:** `desired: 1`, `running: 0`, and a rollout reason about failing to pull `pulse-dev:latest` (the ECR repository is empty on first apply). **This is expected, not a bug.** If you set `alarm_email`: confirm the SNS subscription email, and expect `pulse-dev-alb-no-healthy-hosts` to be in ALARM until the first healthy task exists (it treats missing data as breaching).

## Step 7 — Bootstrap the first image

Terraform created the service, but the registry is empty. Pick **one** option:

**Option A — Run the first Jenkins pipeline build (recommended).** Wait a few minutes for the Jenkins host's cloud-init to finish, then follow [Jenkins CI/CD](07-jenkins-cicd.md): connect over SSM, unlock Jenkins, create the pipeline job and run it. The first successful run builds the image, pushes the immutable commit-SHA tag, registers a new task-definition revision and updates the ECS service. `image_tag = "latest"` was only the placeholder in the bootstrap revision.

**Option B — Push a one-time `latest` bootstrap image.** Run from the **project root** with Docker installed:

```bash
export AWS_REGION=us-east-1
export ECR_REPO_URL="$(terraform -chdir=terraform output -raw ecr_repository_url)"
export ECR_REGISTRY="${ECR_REPO_URL%%/*}"
aws ecr get-login-password --region "$AWS_REGION" | docker login --username AWS --password-stdin "$ECR_REGISTRY"
docker build --platform linux/amd64 --build-arg VERSION=bootstrap -t "$ECR_REPO_URL:latest" .
docker push "$ECR_REPO_URL:latest"
aws ecs update-service --cluster pulse-dev --service pulse-dev --force-new-deployment --region "$AWS_REGION"
aws ecs wait services-stable --cluster pulse-dev --services pulse-dev --region us-east-1
```

- `--platform linux/amd64` matters on Apple Silicon/ARM; the Fargate runtime is `X86_64`. `--build-arg VERSION=bootstrap` makes `/healthz` report `"version":"bootstrap"` until the pipeline deploys a SHA build.
- Because the repository is **IMMUTABLE**, the **first** push of `:latest` succeeds; a second push of `:latest` is rejected (`TagAlreadyExistsException`). The pipeline never pushes `latest` — only `:<git-sha>` tags.

## Step 8 — Verify the deployment

Run from the project root:

```bash
export APP_URL="$(terraform -chdir=terraform output -raw app_url)"
curl -s "$APP_URL/healthz"                                   # 1. liveness + version SHA
curl -i -s "$APP_URL/metrics" | head -n 5                    # 2. must be 403 Forbidden by default
aws ecs describe-services --cluster pulse-dev --services pulse-dev --region us-east-1 \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,deploymentCount:length(deployments),rolloutState:deployments[0].rolloutState,taskDefinition:taskDefinition}' --output json
TG_ARN="$(aws elbv2 describe-target-groups --names pulse-dev-tg --region us-east-1 --query 'TargetGroups[0].TargetGroupArn' --output text)"
aws elbv2 describe-target-health --target-group-arn "$TG_ARN" --region us-east-1 \
  --query 'TargetHealthDescriptions[].TargetHealth.{State:State,Reason:Reason}' --output table
aws logs tail /ecs/pulse-dev --follow --region us-east-1     # Ctrl+C to stop
aws cloudwatch describe-alarms --alarm-name-prefix pulse-dev --region us-east-1 \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue}' --output table
```

| Check | Expected result |
| --- | --- |
| `GET /healthz` | `200` with `{"status":"ok","version":"<sha>","time":"…"}`. After a pipeline run, `version` equals the deployed Git commit SHA. |
| `GET /metrics` | `HTTP/1.1 403 Forbidden`, body `Forbidden`, unless your client IP is in `prometheus_allowed_cidr`. This is the ALB rule, not a Pulse error. |
| Dashboard & logs | Open `$APP_URL`: the dashboard loads empty — demo endpoints are **not** seeded in AWS (`PULSE_SEED_DEMO=false`). Logs are structured JSON lines in `/ecs/pulse-dev`, stream prefix `pulse`. |
| ECS service & targets | `status: ACTIVE`, `desired: 1`, `running: 1`, `pending: 0`, one deployment, `rolloutState: COMPLETED`; ALB target health `healthy`. |

If `/healthz` fails or the task is not running, jump to [Troubleshooting](#troubleshooting).

## Step 9 — Persistence test on EFS

Fargate task storage is ephemeral; SQLite lives at `/data/pulse.db` on EFS (access point `/pulse`, POSIX UID/GID 10001).

1. Open `$APP_URL`, add an endpoint (for example `https://example.com/`, interval 30s) and wait for a couple of checks.
2. Force a fresh task — run the Jenkins pipeline again, or from the project root run `aws ecs update-service --cluster pulse-dev --service pulse-dev --force-new-deployment --region us-east-1` followed by `aws ecs wait services-stable --cluster pulse-dev --services pulse-dev --region us-east-1`.
3. Reload `$APP_URL`: the endpoint **and its earlier check history** are still there — read from EFS by the new task, not from the old container's disk.

`terraform destroy` later deletes the EFS file system and the database with it (see [Operations, security and cleanup](08-operations-security-cleanup.md)).

## Step 10 — Reference: what the runtime is configured to do

| Area | Configuration |
| --- | --- |
| Task definition & rollout | Family `pulse-dev`, container `pulse`, image `<ecr_repository_url>:<image_tag>` (bootstrap `latest`), Fargate platform version `1.4.0` / `awsvpc`, `LINUX` / `X86_64`, port mapping `8080/tcp`. CPU `256`, memory `512` (validated pair); `desired_count = 1`; min healthy `0%`, max `100%` → old task stops before the new one starts (single writer; brief downtime per deploy); circuit breaker enabled **with rollback**; health-check grace period 30s; `stopTimeout = 30`. |
| Placement & security groups | Service in both private subnets, `assign_public_ip = false`. ECS SG ingress: container port from the ALB SG only; egress all (ECR, logs, EFS, outbound checks). ALB SG: ingress :80 from each `app_allowed_cidr`; egress only to the ECS SG on the container port. EFS SG: NFS 2049 from the ECS SG only. |
| EFS volume | Volume `pulse-data` mounted at `/data`; `transit_encryption = ENABLED`; access point `/pulse` (mode `0755`, UID/GID 10001); `iam = DISABLED`; file system encrypted at rest, throughput mode `elastic`, mount targets in both private subnets. |
| Container environment | `PULSE_ADDR=:<container_port>` (default `:8080`), `PULSE_DB_PATH=/data/pulse.db`, `PULSE_SEED_DEMO=false`, `PULSE_LOG_LEVEL=info`, `PULSE_CHECK_TIMEOUT=5s`, `PULSE_DEFAULT_INTERVAL=30s`, `PULSE_MIN_INTERVAL=5s`, `PULSE_MAX_INTERVAL=24h`, `PULSE_SHUTDOWN_TIMEOUT=15s`. |
| Health checks | Container: `curl -fsS http://127.0.0.1:<port>/healthz`, every 15s, timeout 5s, 3 retries, start period 10s. Target group `pulse-dev-tg` (target type `ip`, deregistration delay 15s): HTTP `/healthz` expecting `200`, every 15s, timeout 5s, healthy 2 / unhealthy 3. |
| Logs & IAM | `awslogs` driver (region `aws_region`) → `/ecs/pulse-dev` (retention `log_retention_days`), stream prefix `pulse`. Execution role `pulse-dev-ecs-execution`: `ecr:GetAuthorizationToken`, `ecr:BatchCheckLayerAvailability` + `BatchGetImage` + `GetDownloadUrlForLayer` on the repo ARN, `logs:CreateLogStream` + `logs:PutLogEvents` on the log group. Task role `pulse-dev-ecs-task`: **no AWS permissions**. |

**ALB listener rules (why `/metrics` is private):**

| Priority | Condition | Action |
| --- | --- | --- |
| 10 (exists only when `prometheus_allowed_cidr` is non-empty) | Path `/metrics` **and** source IP in `prometheus_allowed_cidr` | Forward to `pulse-dev-tg`. |
| 20 (always) | Path `/metrics` | Fixed response `403`, `text/plain`, body `Forbidden`. |
| Default | Everything else | Forward to `pulse-dev-tg` (dashboard, API, `/healthz`). |

**CloudWatch alarms** (namespace `AWS/ApplicationELB`, dimensions `LoadBalancer` + `TargetGroup`, 60s periods; `alarm_actions` and `ok_actions` are the SNS topic only when `alarm_email` is set):

| Alarm | Metric | Statistic | Evaluation | Fires when | Missing data |
| --- | --- | --- | --- | --- | --- |
| `pulse-dev-alb-unhealthy-hosts` | `UnHealthyHostCount` | Maximum | 2 × 60s | ≥ 1 | not breaching |
| `pulse-dev-alb-target-5xx` | `HTTPCode_Target_5XX_Count` | Sum | 2 × 60s | ≥ 5 | not breaching |
| `pulse-dev-alb-no-healthy-hosts` | `HealthyHostCount` | Minimum | 2 × 60s | < 1 | breaching |

## Step 11 — Changing the stack later (Terraform vs Jenkins ownership)

Terraform owns the infrastructure and the **bootstrap** task definition; Jenkins owns the deployed image and service rollouts.

- **Applied directly by `terraform apply`:** `app_allowed_cidr` (ALB ingress rules), `prometheus_allowed_cidr` (adds/removes the priority 10 rule), `alarm_email` (SNS topic, subscription, alarm actions — re-confirm the email if it changes), `log_retention_days`, and Jenkins instance settings.
- **Registers a new task definition revision but does NOT roll it out:** `ecs_cpu`, `ecs_memory`, `image_tag`, `container_port`, or edits to environment/health-check/EFS settings in `modules/ecs/main.tf`. The service has `lifecycle { ignore_changes = [task_definition] }` so Terraform never fights Jenkins: after `terraform apply`, the latest revision has the new settings but the running service keeps the old revision. **Roll it out by running the Jenkins pipeline** (it reads the latest revision, swaps in the new image SHA, registers the next revision and updates the service), or manually:

  ```bash
  NEW_ARN="$(aws ecs describe-task-definition --task-definition pulse-dev --region us-east-1 --query 'taskDefinition.taskDefinitionArn' --output text)"
  aws ecs update-service --cluster pulse-dev --service pulse-dev --task-definition "$NEW_ARN" --region us-east-1
  aws ecs wait services-stable --cluster pulse-dev --services pulse-dev --region us-east-1
  ```

  Inspect the latest revision with `aws ecs describe-task-definition --task-definition pulse-dev --region us-east-1 --query 'taskDefinition.{revision:revision,cpu:cpu,memory:memory,image:containerDefinitions[0].image,env:containerDefinitions[0].environment}' --output json`.

- **Rebuild rather than tweak:** changing `project_name`, `environment`, `aws_region` or `vpc_cidr` changes names or replaces core networking (new VPC, ALB, ECR repository, Jenkins host). In a sandbox, `terraform destroy` then re-apply with new values, and update the Jenkins parameters. Changing the user data template replaces the Jenkins instance (`user_data_replace_on_change = true`), so Jenkins configuration starts fresh.

## Step 12 — Optional: scrape `/metrics` with a private Prometheus

1. Allowlist the **public egress IP** of the Prometheus host (a scraper in a private subnet appears to the ALB as the NAT Gateway's Elastic IP): set `prometheus_allowed_cidr = ["203.0.113.10/32"]` in `terraform.tfvars` (up to 5 IPv4 CIDRs) and run `terraform apply` from `pulse/terraform/`.
2. From the allowlisted host, verify the scrape works while everyone else still gets 403 (`<alb_dns_name>` from `terraform output -raw alb_dns_name`):

   ```bash
   curl -s "http://<alb_dns_name>/metrics" | head -n 20   # 200 + "# HELP pulse_…" lines; other clients: 403
   ```

3. Add a job to your **private** Prometheus (not created by Terraform):

   ```yaml
   scrape_configs:
     - job_name: pulse-aws
       scheme: http
       metrics_path: /metrics
       scrape_interval: 15s
       static_configs:
         - targets: ['<alb_dns_name>:80']
   ```

4. In your private Grafana, import `deploy/grafana/dashboards/pulse.json` (Dashboards → New → Import → Upload JSON) and remap the `pulse-prometheus` data source UID to your Prometheus. Metrics and PromQL examples: [Prometheus and Grafana](05-prometheus-grafana.md).

**Not provisioned on purpose:** no Prometheus or Grafana runs in AWS, no public ports 3000/9090, no ALB authentication. Amazon Managed Service for Prometheus / Amazon Managed Grafana are paid alternatives and are not part of this configuration. Keep Prometheus and Grafana private.

## Step 13 — Optional: S3 remote state

Local state (`terraform/terraform.tfstate`) works out of the box and is gitignored. For durable or shared state, from `pulse/terraform/`:

1. Create a versioned, encrypted, private S3 bucket (for example `aws s3api create-bucket --bucket <globally-unique-name> --region us-east-1`, then enable versioning and default encryption). **Only on Terraform 1.9.x**, also create a DynamoDB table with a string partition key `LockID` — on 1.10+ the S3-native lockfile replaces it.
2. `cp backend.tf.example backend.tf`, uncomment the `terraform { backend "s3" { … } }` block and fill in `bucket`, `key` (example `pulse/terraform.tfstate`), `region`, `encrypt = true`. Keep `use_lockfile = true` on Terraform ≥ 1.10; on 1.9.x remove `use_lockfile` and uncomment `dynamodb_table = "<table-name>"`.
3. Run `terraform init -migrate-state` and confirm copying the local state to S3.
4. Commit `backend.tf.example`, never `backend.tf`, `terraform.tfvars` or `*.tfstate*`. The bucket and lock table are not managed here and are **left behind** by `terraform destroy`.

## Security notes and limitations

- **HTTP only, no authentication.** Pulse has no login; the ALB serves plain HTTP on :80 and `app_allowed_cidr` defaults to `0.0.0.0/0`. For real use add an ACM certificate + HTTPS listener and authentication (Cognito/OIDC or an authenticating proxy), or restrict `app_allowed_cidr` to a VPN/office range. There is no Route 53, ACM, custom domain or WAF configuration.
- **Single NAT Gateway** in the first public subnet shared by both private subnets: a NAT/AZ failure interrupts private egress (ECR pulls, SSM, package downloads). That is the deliberate cost trade-off.
- **Single task by design.** SQLite on EFS allows one writer; `desired_count` is validated to 1, so deploys have a short gap and there is no auto-scaling. Multi-task needs a client-server database first.
- **Least privilege.** Task role has no policies; execution role is scoped to the Pulse repository and log group; Jenkins role is scoped to the Pulse repo, service and two task roles. EFS is encrypted at rest and in transit and accepts NFS only from the ECS security group (no IAM auth). ECR is AES256-encrypted and immutable. Jenkins has no inbound rules, requires IMDSv2 and has an encrypted gp3 root volume.
- **No GitHub webhook target**, no Jenkins AWS credentials, no Prometheus/Grafana in AWS — see [Jenkins CI/CD](07-jenkins-cicd.md).

## Step 14 — Destroy everything

From `pulse/terraform/`, run `terraform destroy`, review the list and confirm (usually several minutes). It deletes the VPC, subnets, IGW, NAT Gateway + EIP, ALB, target group, security groups, ECS cluster/service/task definitions, **ECR repository including all images** (`force_delete = true`), **EFS file system including the SQLite database** (unrecoverable), CloudWatch log group and alarms, SNS topic and subscription, the Jenkins EC2 instance, and the IAM roles/policies/instance profile. With an S3 backend, the state bucket and lock table remain. If destroy is interrupted, re-run it and check the console for leftovers (NAT Gateway/EIP, load balancer, EFS). Backup and full cleanup guidance: [Operations, security and cleanup](08-operations-security-cleanup.md).

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `No valid credential sources found` / `ExpiredToken` | No profile, SSO session expired | Re-run `aws configure sso` / `aws sso login --profile <name>`, set `AWS_PROFILE`, retry. |
| `terraform init` fails on provider checksums/platform | Lockfile lacks your OS/arch entry, or tampered download | Use the committed `.terraform.lock.hcl`; if your platform is missing, run `terraform providers lock -platform=<os>_<arch>` and retry. |
| Validation error on `desired_count`, `ecs_memory`, `prometheus_allowed_cidr`, `vpc_cidr`, `log_retention_days` | Value outside the allowed set | Read the error — each validation states the allowed values (Step 2 table). |
| `terraform fmt -check -recursive` lists files | Formatting drift | `terraform fmt -recursive` and commit. |
| Plan wants to replace everything after changing `project_name` / `environment` | Those values are part of every resource name | Expected. Destroy and re-apply in a sandbox; update Jenkins parameters to match. |
| ECS tasks keep stopping right after first apply | ECR is empty; `pulse-dev:latest` cannot be pulled | Expected — do Step 7 (Jenkins pipeline or manual bootstrap). |
| Task starts then stops; targets unhealthy; `/healthz` fails | Failing container health check or EFS mount/permission error | `aws logs tail /ecs/pulse-dev --follow --region us-east-1`; `aws ecs describe-services --cluster pulse-dev --services pulse-dev --region us-east-1 --query 'services[0].events[:10]'`; check execution role and EFS SG. The circuit breaker rolls failed deployments back. |
| `curl $APP_URL/healthz` times out or returns nothing | Task not healthy yet, or ALB SG blocks your IP after narrowing `app_allowed_cidr` | Confirm `running: 1` and target health `healthy`; add your current public IP to `app_allowed_cidr` and apply. |
| `/metrics` returns 403 | Default: nobody is allowlisted — or, after allowlisting, the ALB sees a different source IP (NAT EIP, corporate proxy, CGNAT) | Expected by default. Add the scraper's **actual egress IP** (`curl -s https://checkip.amazonaws.com` on the scraper host) to `prometheus_allowed_cidr`, apply, and confirm the priority 10 rule exists on the listener. |
| Jenkins SSM port-forward fails or hangs | Session Manager plugin missing, cloud-init still running, or instance not registered with SSM | Install the plugin; wait a few minutes; check the instance is `Online` in Systems Manager; see [Jenkins CI/CD](07-jenkins-cicd.md). |
| Alarm email never arrives | SNS subscription not confirmed, or `alarm_email` empty | Click the confirmation link; verify `terraform output alarm_topic_arn` is not null. |
| `terraform destroy` fails or leaves resources | Dependency still deleting, or resources changed outside Terraform | Re-run `terraform destroy`; check the console for NAT Gateway/EIP, ALB, EFS mount targets. |

## Checkpoint

- [ ] `terraform validate` passes; the plan shows the expected resources.
- [ ] `terraform apply tfplan` completed; `terraform output` shows `app_url` and the Jenkins outputs.
- [ ] A first image is deployed (Option A pipeline or Option B bootstrap), `curl -s "$APP_URL/healthz"` returns `{"status":"ok","version":"…"}`, and `curl -i "$APP_URL/metrics"` returns `403 Forbidden`.
- [ ] `aws ecs describe-services` shows `running: 1`, one deployment, `rolloutState: COMPLETED`, and the ALB target is `healthy`.
- [ ] Adding an endpoint in the dashboard survives a forced redeployment (EFS persistence); you know `cd terraform && terraform destroy` removes everything, including the database.

## Next steps

- [Jenkins CI/CD](07-jenkins-cicd.md) — reach Jenkins through SSM, run the pipeline, deploy SHA-tagged images.
- [Prometheus and Grafana](05-prometheus-grafana.md) — metrics and dashboards to pair with an allowlisted private Prometheus.
- [Operations, security and cleanup](08-operations-security-cleanup.md) — day-2 operations, security review and full cleanup.
- [Documentation index](README.md) · [Complete walkthrough](00-complete-walkthrough.md) · [README](../README.md)
