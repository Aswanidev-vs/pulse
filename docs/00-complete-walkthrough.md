# Complete walkthrough — do everything, in order

This is the single linear guide for building, running, observing, deploying, and cleaning up Pulse from zero. Follow the steps in order. Every step ends with a **checkpoint** so you know it worked before continuing.

You can stop after Part A (local) if you do not have AWS credentials — the complete application and local observability stack work without AWS. Parts C and D create real, billable AWS resources; see [What it costs](06-aws-terraform.md#what-it-costs) before applying.

> **AWS CLI coverage:** every AWS-related step in Parts C, D and E shows the actual AWS CLI commands, with expected results. The same commands are collected in execution order in the [AWS CLI runbook](#aws-cli-runbook--every-command-in-order) at the end of this file.

```text
Part A  Local Go app            ~10 min   no AWS
Part B  Docker Compose stack    ~15 min   no AWS
Part C  AWS with Terraform      ~20 min   AWS account, billable
Part D  Jenkins pipeline deploy ~25 min   AWS account, billable
Part E  Verify + clean up       ~10 min   AWS account, billable
```

---

## 0. Install the tools

| Tool | Version / notes | Needed for |
| --- | --- | --- |
| Go | **1.27.5+** | Part A, running Go tests on your machine |
| C compiler + CGO | GCC (Linux/MSYS2 MinGW on Windows, Xcode CLT on macOS), `CGO_ENABLED=1` | Part A, SQLite via `mattn/go-sqlite3` |
| Git + Bash | Git for Windows includes Git Bash; macOS/Linux built in | All parts |
| Docker Engine / Docker Desktop | Compose v2 (`docker compose version`) | Part B and later |
| Terraform | **1.10+ recommended** (minimum 1.9; S3 native lockfile needs 1.10+) | Part C |
| AWS CLI v2 | `aws --version` | Part C–E |
| Session Manager plugin | `session-manager-plugin --version`; needed for `aws ssm start-session` | Part D |
| `jq` | optional locally; the Jenkins host installs it. Needed if you replay the pipeline commands or delete a versioned S3 bucket yourself | Reading JSON / [Phase 5](#phase-5--what-the-jenkins-pipeline-runs-aws-cli-equivalents) / state cleanup |
| `bun` | optional, only if you want to run small JS helpers | Optional |

Windows quick CGO check:

```bash
gcc --version
go env CC CGO_ENABLED
```

If GCC is missing, install MSYS2 MinGW-w64 and add `C:\msys64\mingw64\bin` (or `ucrt64\bin`) to `PATH`. Full details: [Local development](01-local-development.md#install-go-and-a-c-compiler).

---

# Part A — Run Pulse locally

## A1. Start the Go server

From the project root (`pulse/`):

```bash
export CGO_ENABLED=1
export PULSE_SEED_DEMO=true
go run ./cmd/pulse
```

PowerShell:

```powershell
$env:CGO_ENABLED = "1"
$env:PULSE_SEED_DEMO = "true"
go run ./cmd/pulse
```

On first start Pulse:

1. Creates `./data/pulse.db` and applies the embedded SQLite migrations.
2. Seeds three real httpbin.org demo endpoints (only once per database).
3. Starts the cron engine and immediately checks every endpoint once.
4. Listens on `:8080` and prints JSON logs.

**Checkpoint A1** — in a second terminal:

```bash
curl -s http://localhost:8080/healthz
curl -s http://localhost:8080/api/stats
```

You should see `"status":"ok"` and a stats object with `total_monitors: 3`. Open <http://localhost:8080>. Within a few seconds the rows change from `PENDING` to `UP`/`DOWN`.

## A2. Tour the dashboard

1. **Readout band** — Monitors, Operational, Failed, Overall uptime (all-time successful checks ÷ all checks).
2. **Rhythm strips** — each endpoint is 30 half-minute beats on one shared 15-minute ruler. The `503` demo endpoint is intentionally DOWN (red hatched missed beats); the `200` and `delay/1` endpoints are UP (jade beats). Empty grey cells mean no check has landed in that 30-second bucket yet; wait ~15 minutes and all 30 buckets fill.
3. **Filters and search** — `All / Up / Down` and the search box filter rows client-side. DOWN rows always sort first.
4. **Inspector** — click a strip row. The right-hand rail shows its URL, status, uptime, interval, last code/latency, and the latest 20 checks. Use **Edit endpoint** and **Delete** there.
5. **Add endpoint** — try adding `https://example.com/` with a 15-second interval; it becomes `PENDING` and then `UP` shortly after. Try `http://127.0.0.1/` to see the SSRF validation error inline.
6. The page polls every 10 seconds and updates the readout timestamp.

**Checkpoint A2** — adding a valid public endpoint succeeds, adding a loopback/private URL fails with a validation message, and the dashboard updates without a manual reload.

## A3. Run the tests and stop

In another terminal:

```bash
CGO_ENABLED=1 go test -count=1 ./...
CGO_ENABLED=1 go vet ./...
gofmt -l cmd internal web/embed.go
```

All packages should pass; `gofmt -l` should print nothing.

Stop the server with `Ctrl+C` in its terminal. Pulse drains HTTP requests, stops the cron scheduler, waits for in-flight checks, then closes SQLite. Your monitors and history are saved in `data/pulse.db`.

- More local details: [Local development](01-local-development.md)
- How checks and SSRF work: [Monitoring engine and SSRF](04-monitoring-and-ssrf.md)
- Every API endpoint: [API reference](03-api-reference.md)

---

# Part B — Run Pulse + Prometheus + Grafana with Docker

## B1. Configure environment

```bash
cp .env.example .env
```

Edit `.env` and change `GRAFANA_ADMIN_PASSWORD` from the local default. If local port 8080, 9090, or 3000 is already in use, change `PULSE_PORT`, `PROMETHEUS_PORT`, or `GRAFANA_PORT`. (Port 3000 was occupied on the machine where this project was verified, so the examples there used `GRAFANA_PORT=13001`.)

## B2. Build and start

```bash
docker compose up -d --build
docker compose ps
```

Pulse and Prometheus become healthy within seconds. Grafana can take up to ~2 minutes on first start while it runs database migrations; its healthcheck has a 120-second start period. Wait until all three show `Up ... (healthy)`.

Open:

| Service | URL | Credentials |
| --- | --- | --- |
| Pulse dashboard | <http://localhost:8080> | none |
| Prometheus | <http://localhost:9090> | none (bound to `127.0.0.1`) |
| Grafana | <http://localhost:3000> | `GRAFANA_ADMIN_USER` / `GRAFANA_ADMIN_PASSWORD` from `.env` |

**Checkpoint B2**

```bash
curl -s http://localhost:8080/healthz
curl -s http://localhost:9090/api/v1/targets | grep -o '"health":"[^"]*"' | head -n 1
```

The Pulse health response is `"ok"` and the first target health should print `"health":"up"` (Prometheus has a single scrape target here). In Grafana, open the **Pulse** folder (or the default home dashboard) and select **Pulse / HTTP uptime and API** — 12 panels should render data within a minute or two.

> Tip: the rhythm strip needs checks spread across the 15-minute window to look full. Give the demo endpoints a few minutes (ideally ~15) of runtime before taking a portfolio screenshot.

## B3. Verify SQLite persistence

1. Add a monitor in the dashboard, for example `Persistence check` → `https://example.com/` → `30` seconds.
2. Wait for at least one check, then run:

```bash
docker compose restart pulse
```

3. Reload the dashboard — the monitor and its check history are still present. The data lives in the `pulse-data` named volume mounted at `/data`.

**Checkpoint B3** — the new monitor survives the restart.

## B4. Explore the API and observability

```bash
# List monitors and stats
curl -s http://localhost:8080/api/monitors
curl -s http://localhost:8080/api/stats

# Raw Pulse metrics
curl -s http://localhost:8080/metrics | grep '^pulse_'

# Example PromQL query through the Prometheus API
curl -sG --data-urlencode 'query=100 * pulse_monitor_up / clamp_min(pulse_monitors_total, 1)' \
  http://localhost:9090/api/v1/query
```

Read [API reference](03-api-reference.md), [Monitoring engine and SSRF](04-monitoring-and-ssrf.md) and [Prometheus and Grafana](05-prometheus-grafana.md) while the stack is running.

You can leave the local stack running in the background while you read, or stop it with `docker compose down` (keeps data) / `docker compose down -v` (deletes volumes). For the AWS part, keeping it stopped avoids unnecessary load on your machine.

**Checkpoint B** — local stack healthy, Prometheus target UP, Grafana dashboard visible, SQLite data persists.

---

# Part C — Provision AWS with Terraform

> **Cost warning:** this creates real AWS resources. The rough order of magnitude is **$90–110/month** if left running 24/7 in `us-east-1` (single NAT Gateway, ALB, `t3.medium` EC2, one small Fargate task, EFS/ECR/CloudWatch). Prices vary. Destroy everything at the end (Part E). See [What it costs](06-aws-terraform.md#what-it-costs).

> **Want Terraform to run in Docker instead of installing the Terraform CLI?** The repository includes a Docker runner (Terraform 1.10.5 + AWS CLI v2 + jq) — see [Terraform in Docker](09-terraform-in-docker.md). In short, from the project root:
>
> ```bash
> ./terraform/tf-docker.sh aws sso login --profile pulse --use-device-code --no-browser   # or reuse your host ~/.aws profile
> ./terraform/tf-docker.sh init
> ./terraform/tf-docker.sh plan -out=tfplan
> ./terraform/tf-docker.sh apply tfplan
> ./terraform/tf-docker.sh output -raw app_url       # instead of `terraform -chdir=terraform output ...`
> ./terraform/tf-docker.sh destroy
> ```
>
> The wrapper mounts `terraform/` as `/workspace` (so no `-chdir=terraform`) and `~/.aws` as `/root/.aws`; PowerShell users run `.\terraform\tf-docker.ps1 …`. Everything else in Parts C–E stays the same. The remaining commands in this walkthrough use the Terraform CLI on your host; substitute the wrapper if you prefer Docker.

## C1. Configure the AWS CLI and credentials (never hardcode them)

Use an AWS sandbox/learning account with permission to create VPC, IAM, EC2, ECR, ECS, EFS, ELBv2, CloudWatch Logs, SNS, and Logs resources. Run from the project root:

```bash
# Check the CLI is installed (v2 is required for `aws logs tail` and the SSM flows below)
aws --version

# Option A: AWS IAM Identity Center (SSO) — recommended
aws configure sso --profile pulse
aws sso login --profile pulse

# Option B: you already have a named profile / environment credentials — skip the two commands above
# and set AWS_PROFILE to that profile name.

export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export NAME=pulse-dev                 # "<project_name>-<environment>" from terraform.tfvars

export ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
export CALLER_ARN="$(aws sts get-caller-identity --query Arn --output text)"
echo "Account: $ACCOUNT_ID"
echo "Caller:  $CALLER_ARN"

aws configure list --profile pulse



or


Step-by-step setup (no SSO)
Create an Access Key in AWS Console

In the top-right corner of your AWS Console, click on your account name (Aswanidevvs) → Security credentials.

Scroll down to Access keys and click Create access key.

Choose Command Line Interface (CLI), check the confirmation box, and click Next → Create access key.

Copy both the Access key ID and Secret access key (you can only view the secret key once).

Verification: Both keys are visible on screen or downloaded as a .csv file.

Configure the pulse profile in your terminal
Run this single command instead of the two SSO commands:

Bash
aws configure --profile pulse
When prompted, paste your details:

AWS Access Key ID: (paste your key)

AWS Secret Access Key: (paste your secret)

Default region name: us-east-1 (or ap-south-1 if your resources are in Mumbai)

Default output format: json

Verification: The command finishes without errors and returns you to your prompt.

Run the rest of your script (skipping Option A)
Now run the export and verification lines directly:

Bash
export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export NAME=pulse-dev

export ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
export CALLER_ARN="$(aws sts get-caller-identity --query Arn --output text)"
echo "Account: $ACCOUNT_ID"
echo "Caller:  $CALLER_ARN"

```

`cd terraform` later and `terraform.tfvars` must use the same region (`aws_region = "us-east-1"`). Terraform reads this same profile/region chain; no keys go into files.

> **New terminal?** Export `AWS_PROFILE`, `AWS_REGION` and `NAME` again. SSO sessions expire — re-run `aws sso login --profile pulse` when commands return credential errors.

## C2. Optional: create S3 remote state with the AWS CLI

Skip this section for a first learning run — local state works and is git-ignored. To use S3, run this from the project root **before** `terraform init`:

```bash
export TF_STATE_BUCKET="pulse-terraform-state-${ACCOUNT_ID}"   # must be globally unique; change if taken
export TF_LOCK_TABLE="pulse-terraform-locks"                   # only needed on Terraform 1.9.x

# 1. Create the bucket (LocationConstraint is required outside us-east-1)
if [ "$AWS_REGION" = "us-east-1" ]; then
  aws s3api create-bucket --bucket "$TF_STATE_BUCKET" --region "$AWS_REGION"
else
  aws s3api create-bucket --bucket "$TF_STATE_BUCKET" --region "$AWS_REGION" \
    --create-bucket-configuration LocationConstraint="$AWS_REGION"
fi

# 2. Versioning, default encryption and block all public access
aws s3api put-bucket-versioning --bucket "$TF_STATE_BUCKET" \
  --versioning-configuration Status=Enabled
aws s3api put-bucket-encryption --bucket "$TF_STATE_BUCKET" \
  --server-side-encryption-configuration '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
aws s3api put-public-access-block --bucket "$TF_STATE_BUCKET" \
  --public-access-block-configuration '{"BlockPublicAcls":true,"IgnorePublicAcls":true,"BlockPublicPolicy":true,"RestrictPublicBuckets":true}'
aws s3api get-bucket-versioning --bucket "$TF_STATE_BUCKET" --query 'Status' --output text   # Enabled

# 3. Terraform 1.9.x only: DynamoDB lock table (Terraform >= 1.10 uses S3 native lockfiles)
aws dynamodb create-table --table-name "$TF_LOCK_TABLE" \
  --attribute-definitions AttributeName=LockID,AttributeType=S \
  --key-schema AttributeName=LockID,KeyType=HASH \
  --billing-mode PAY_PER_REQUEST --region "$AWS_REGION"
aws dynamodb describe-table --table-name "$TF_LOCK_TABLE" --region "$AWS_REGION" \
  --query 'Table.TableStatus' --output text   # ACTIVE

# 4. Create the backend file and fill in bucket / key / region / lock settings
cp terraform/backend.tf.example terraform/backend.tf
```

Edit `terraform/backend.tf`:

```hcl
terraform {
  backend "s3" {
    bucket       = "pulse-terraform-state-<your-account-id>"
    key          = "pulse/dev/terraform.tfstate"
    region       = "us-east-1"
    encrypt      = true
    use_lockfile = true                 # Terraform >= 1.10
    # dynamodb_table = "pulse-terraform-locks"   # Terraform 1.9.x only (remove use_lockfile)
  }
}
```

`terraform init` in C4 picks up the backend. For details and migrating existing local state later (`terraform init -migrate-state`), see [Step 13 — Optional: S3 remote state](06-aws-terraform.md#step-13--optional-s3-remote-state).

## C3. Configure Terraform variables

```bash
cd terraform
cp terraform.tfvars.example terraform.tfvars
```

Open `terraform.tfvars` and review:

- `aws_region` — must match `AWS_REGION` from C1.
- `app_allowed_cidr` — defaults to `["0.0.0.0/0"]` (public demo). For a tighter setup use your public IP, e.g. `["203.0.113.10/32"]`. If you restrict it to your IP, remember Jenkins' `APP_URL` health check comes from the NAT Gateway's public IP (see C5) — either allow that IP too or leave `APP_URL` empty.
- `prometheus_allowed_cidr` — leave `[]` so `/metrics` is blocked at the ALB from the public internet.
- `alarm_email` — optional; set your email to receive CloudWatch alarm notifications (confirm the SNS subscription email).
- `desired_count` — keep `1`; it is validated to 1 because SQLite on EFS is single-writer.
- `image_tag` — `latest` is the bootstrap placeholder. Jenkins will deploy immutable Git SHA tags.

## C4. Validate, plan, apply

Still inside `terraform/`:

```bash
terraform init
terraform fmt -check -recursive
terraform validate
terraform plan -out=tfplan
terraform apply tfplan
```

or 

Step 3: Run Terraform commands

These commands mount your current project folder inside Docker.

1. Initialize

docker run --rm -v "${PWD}:/workspace" -w /workspace --entrypoint terraform pulse-terraform:1.10.5 init

2. Check formatting

docker run --rm -v "${PWD}:/workspace" -w /workspace --entrypoint terraform pulse-terraform:1.10.5 fmt -check -recursive

3. Validate

docker run --rm -v "${PWD}:/workspace" -w /workspace --entrypoint terraform pulse-terraform:1.10.5 validate

4. Generate plan

docker run --rm -v "${PWD}:/workspace" -w /workspace --entrypoint terraform pulse-terraform:1.10.5 plan -out=tfplan

5. Apply plan

docker run --rm -v "${PWD}:/workspace" -w /workspace --entrypoint terraform pulse-terraform:1.10.5 apply tfplan



> If you ever enabled a remote backend after using local state, run `terraform init -migrate-state` once instead of plain `terraform init` to copy the local state to S3.

The apply typically takes 10–15 minutes (NAT Gateway, ALB, EFS mount targets, EC2 Jenkins user data). When it finishes, `terraform output` prints all values. The most useful ones are also exported as shell variables in C5.

> **Expected at this point:** the ECS service exists with `desiredCount = 1`, but the ECR repository is empty, so ECS tasks cannot start yet. That is normal — Part D's first Jenkins pipeline run (or the optional direct bootstrap in C6) pushes the first image and updates the service. The ALB may return 503 until then.

## C5. Confirm what Terraform created with the AWS CLI

Return to the project root and load helper variables. **Paste this helper block into every new terminal you open for Parts D and E** (outputs like `APP_URL` and `INSTANCE_ID` are needed in almost every command):

```bash
cd ..    # back to the project root

export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export NAME=pulse-dev   # "<project_name>-<environment>" from terraform.tfvars
export APP_URL="$(terraform -chdir=terraform output -raw app_url)"
export ALB_DNS="$(terraform -chdir=terraform output -raw alb_dns_name)"
export INSTANCE_ID="$(terraform -chdir=terraform output -raw jenkins_instance_id)"
export EFS_ID="$(terraform -chdir=terraform output -raw efs_file_system_id)"
export ECR_REPOSITORY="$(terraform -chdir=terraform output -raw ecr_repository_name)"
export ECR_REPO_URL="$(terraform -chdir=terraform output -raw ecr_repository_url)"
export ECS_CLUSTER="$(terraform -chdir=terraform output -raw ecs_cluster_name)"
export ECS_SERVICE="$(terraform -chdir=terraform output -raw ecs_service_name)"
export TASK_FAMILY="$(terraform -chdir=terraform output -raw task_definition_family)"
export CONTAINER_NAME="$(terraform -chdir=terraform output -raw container_name)"
export ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"

echo "App: $APP_URL | Jenkins: $INSTANCE_ID | ECR: $ECR_REPO_URL | ECS: $ECS_CLUSTER/$ECS_SERVICE"
```

Now confirm the infrastructure with AWS CLI:

```bash
# ECR repository: immutable tags + scan on push
aws ecr describe-repositories --repository-names "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'repositories[0].{uri:repositoryUri,immutable:imageTagMutability,scanOnPush:imageScanningConfiguration.scanOnPush}' --output table

# ECS cluster (runningTasks is 0 until the first image exists)
aws ecs describe-clusters --clusters "$ECS_CLUSTER" --region "$AWS_REGION" \
  --query 'clusters[0].{name:clusterName,status:status,activeServices:activeServicesCount,runningTasks:runningTasksCount,pendingTasks:pendingTasksCount}' --output table

# ECS service (first apply: running 0, rollout reason mentions the missing image — expected)
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,rollout:deployments[0].rolloutState,reason:deployments[0].rolloutStateReason}' --output json

# Application Load Balancer and target group
aws elbv2 describe-load-balancers --names "${NAME}-alb" --region "$AWS_REGION" \
  --query 'LoadBalancers[0].{dns:DNSName,scheme:Scheme,state:State.Code}' --output table
aws elbv2 describe-target-groups --names "${NAME}-tg" --region "$AWS_REGION" \
  --query 'TargetGroups[0].{arn:TargetGroupArn,targetType:TargetType,path:HealthCheckPath}' --output table

# EFS file system that will hold SQLite once a task runs
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState,encrypted:Encrypted,throughput:ThroughputMode}' --output table

# CloudWatch log group and alarms
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].{name:logGroupName,retentionDays:retentionInDays}' --output table
aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue,metric:MetricName}' --output table

# Jenkins EC2 instance and its SSM registration (ping becomes Online a few minutes after apply)
aws ec2 describe-instances --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-jenkins" "Name=instance-state-name,Values=pending,running" \
  --query 'Reservations[].Instances[].{id:InstanceId,state:State.Name,type:InstanceType,privateIp:PrivateIpAddress}' --output table
aws ssm describe-instance-information --region "$AWS_REGION" \
  --filters "Key=InstanceIds,Values=${INSTANCE_ID}" \
  --query 'InstanceInformationList[0].{id:InstanceId,ping:PingStatus,platform:PlatformName,agent:AgentVersion}' --output table

# IAM roles created for ECS and Jenkins
aws iam get-role --role-name "${NAME}-ecs-execution" --query 'Role.Arn' --output text
aws iam get-role --role-name "${NAME}-ecs-task" --query 'Role.Arn' --output text
aws iam get-instance-profile --instance-profile-name "${NAME}-jenkins" --query 'InstanceProfile.Roles[0].RoleName' --output text

# NAT Gateway and its Elastic IP (the public egress IP of private-subnet tasks/Jenkins)
aws ec2 describe-nat-gateways --region "$AWS_REGION" \
  --filter "Name=tag:Name,Values=${NAME}-nat" "Name=state,Values=available,pending" \
  --query 'NatGateways[].{id:NatGatewayId,state:State,publicIp:NatGatewayAddresses[0].PublicIp}' --output table
aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[].{publicIp:PublicIp,allocationId:AllocationId,associationId:AssociationId}' --output table
```

**Checkpoint C** — `terraform apply` completed, the helper variables are populated, ECR repository `pulse-dev` exists, cluster/service `pulse-dev` exist (running 0 is expected), ALB and EFS exist, CloudWatch log group/alarms exist, and the Jenkins EC2 instance exists. Do not open port 8080 on Jenkins; use SSM in Part D.

- Full AWS guide with architecture, variables, bootstrap options, metrics privacy, S3 backend, verification, destroy and troubleshooting: [AWS Terraform deployment](06-aws-terraform.md)

## C6. Optional: push a bootstrap image directly with the AWS CLI (skip if Jenkins will build first)

If you do not want to wait for Jenkins to produce the first image, push a one-time `latest` image now. The ECR repository is `IMMUTABLE`, so this **first** push of `latest` succeeds; do not push `latest` a second time. The Jenkins pipeline only pushes commit-SHA tags. Run from the project root with the C5 variables loaded:

```bash
ECR_REGISTRY="${ECR_REPO_URL%%/*}"

# Build (Docker, not AWS CLI) for the Fargate runtime architecture, then authenticate and push
aws ecr get-login-password --region "$AWS_REGION" | docker login --username AWS --password-stdin "$ECR_REGISTRY"
docker build --platform linux/amd64 --build-arg VERSION=bootstrap -t "$ECR_REPO_URL:latest" .
docker push "$ECR_REPO_URL:latest"

# Confirm the image exists in ECR
aws ecr describe-images --repository-name "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'reverse(sort_by(imageDetails,&imagePushedAt))[:5].{tags:imageTags,digest:imageDigest,sizeBytes:imageSizeInBytes,pushedAt:imagePushedAt}' --output table

# Force ECS to try the new image, wait, then confirm convergence and health
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --force-new-deployment --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,rollout:deployments[0].rolloutState}' --output table
curl -s "$APP_URL/healthz"      # version should be "bootstrap"
```

If you use this option, you can still run the Jenkins pipeline in Part D — its first run will deploy a commit-SHA image on top. If you skip C6, the first Jenkins run handles the first image.

---

# Part D — Set up Jenkins and deploy

## D1. Open Jenkins through SSM port forwarding

Wait a few minutes after `terraform apply` for EC2 user data to install Docker, Go 1.27.5, Java 21, Jenkins, AWS CLI v2 and jq. Check instance/SSM status with AWS CLI (paste the C5 helper block in this terminal first if it is new):

```bash
# EC2 status checks should be ok; the instance is in a private subnet with no public IP
aws ec2 describe-instance-status --instance-ids "$INSTANCE_ID" --include-all-instances --region "$AWS_REGION" \
  --query 'InstanceStatuses[0].{state:InstanceState.Name,system:SystemStatus.Status,instance:InstanceStatus.Status}' --output table

# Repeat until ping is Online (cloud-init can take 3–6 minutes on first boot)
aws ssm describe-instance-information --region "$AWS_REGION" \
  --filters "Key=InstanceIds,Values=${INSTANCE_ID}" \
  --query 'InstanceInformationList[0].{id:InstanceId,ping:PingStatus,platform:PlatformName,agent:AgentVersion}' --output table
```

In a **dedicated terminal**, open the SSM port-forward session (keep the C5 variables loaded in that terminal — at minimum `AWS_PROFILE`, `AWS_REGION`, `INSTANCE_ID`):

```bash
aws ssm start-session --target "$INSTANCE_ID" \
  --document-name AWS-StartPortForwardingSession \
  --parameters '{"portNumber":["8080"],"localPortNumber":["8080"]}' \
  --region "$AWS_REGION"
```

The same command is printed by `terraform -chdir=terraform output -raw jenkins_port_forward_command`. If local port 8080 is busy, change `"localPortNumber"` to another free port (for example `"18080"`) and browse that port. Keep this terminal open and browse to <http://127.0.0.1:8080>.

**Checkpoint D1** — `aws ssm describe-instance-information` reports `Online`, the port-forward session starts without error, and the Jenkins setup wizard or sign-in page loads through `127.0.0.1:8080`.

## D2. Unlock Jenkins and finish setup

Get the initial admin password without SSH. In a second terminal (from the project root, C5 variables loaded):

```bash
# Ask SSM to read the password file on the instance; capture the command ID
CMD_ID="$(aws ssm send-command --region "$AWS_REGION" --instance-ids "$INSTANCE_ID" \
  --document-name AWS-RunShellScript \
  --parameters 'commands=["cat /var/lib/jenkins/secrets/initialAdminPassword"]' \
  --query 'Command.CommandId' --output text)"
echo "SSM command: $CMD_ID"

# Wait for it to finish, then print the standard output (the password)
aws ssm wait command-executed --region "$AWS_REGION" --command-id "$CMD_ID" --instance-id "$INSTANCE_ID"
aws ssm get-command-invocation --region "$AWS_REGION" --command-id "$CMD_ID" --instance-id "$INSTANCE_ID" \
  --query 'StandardOutputContent' --output text
```

If the output is empty or `wait` timed out (cloud-init still installing), check the command status and query again:

```bash
aws ssm get-command-invocation --region "$AWS_REGION" --command-id "$CMD_ID" --instance-id "$INSTANCE_ID" \
  --query 'Status' --output text
# once Status is Success, read StandardOutputContent as above
```

Interactive fallback (also useful for host checks). Start a shell over SSM, then run the commands inside that session:

```bash
aws ssm start-session --target "$INSTANCE_ID" --region "$AWS_REGION"
# inside the instance session:
sudo cat /var/lib/jenkins/secrets/initialAdminPassword
```

Optional build-host sanity check via SSM (expects Go 1.27.5, gcc, Docker, Java 21, Jenkins, AWS CLI v2, jq):

```bash
CHECK_ID="$(aws ssm send-command --region "$AWS_REGION" --instance-ids "$INSTANCE_ID" \
  --document-name AWS-RunShellScript \
  --parameters 'commands=["go version","gcc --version | head -n 1","docker --version","java -version 2>&1 | head -n 1","jenkins --version || true","aws --version","jq --version"]' \
  --query 'Command.CommandId' --output text)"
aws ssm wait command-executed --region "$AWS_REGION" --command-id "$CHECK_ID" --instance-id "$INSTANCE_ID"
aws ssm get-command-invocation --region "$AWS_REGION" --command-id "$CHECK_ID" --instance-id "$INSTANCE_ID" \
  --query 'StandardOutputContent' --output text
```

If tools are missing, cloud-init has not finished yet — wait a minute and rerun the check.

In the Jenkins wizard at <http://127.0.0.1:8080>: install the suggested plugins, create an admin user, and finish. (The exact wizard screens depend on your Jenkins version.)

**Checkpoint D2** — you are signed in to Jenkins as an administrator.

## D3. Create the pipeline job

Put this project in a Git repository Jenkins can reach (a public GitHub repository is simplest; for a private repo, add Git credentials in Jenkins).

Read the values to paste into the Jenkins parameters (from the project root, C5 variables already loaded):

```bash
terraform -chdir=terraform output -raw ecr_repository_name     # ECR_REPOSITORY
terraform -chdir=terraform output -raw ecs_cluster_name        # ECS_CLUSTER
terraform -chdir=terraform output -raw ecs_service_name        # ECS_SERVICE
terraform -chdir=terraform output -raw task_definition_family  # TASK_DEFINITION_FAMILY
terraform -chdir=terraform output -raw container_name          # CONTAINER_NAME (pulse)
terraform -chdir=terraform output -raw app_url                 # APP_URL
```

Then in Jenkins:

1. **New Item** → name `pulse` → **Pipeline** → OK.
2. Under **Pipeline**: Definition = **Pipeline script from SCM**; SCM = **Git**; Repository URL = your repo URL; Branch = your main branch; Script Path = `Jenkinsfile`.
3. Leave build triggers manual for now (Jenkins is private, so GitHub webhooks cannot reach it).
4. Save. The first run may show only **Build Now**; declarative parameters appear after Jenkins reads the `Jenkinsfile` once.

Parameters and their defaults:

| Parameter | Default | Set it to |
| --- | --- | --- |
| `AWS_REGION` | `us-east-1` | your `aws_region` (`$AWS_REGION`) |
| `ECR_REPOSITORY` | `pulse-dev` | `terraform -chdir=terraform output -raw ecr_repository_name` |
| `ECS_CLUSTER` | `pulse-dev` | `terraform -chdir=terraform output -raw ecs_cluster_name` |
| `ECS_SERVICE` | `pulse-dev` | `terraform -chdir=terraform output -raw ecs_service_name` |
| `TASK_DEFINITION_FAMILY` | `pulse-dev` | `terraform -chdir=terraform output -raw task_definition_family` |
| `CONTAINER_NAME` | `pulse` | keep `pulse` (`terraform -chdir=terraform output -raw container_name`) |
| `APP_URL` | empty | paste `terraform -chdir=terraform output -raw app_url` to enable the end-to-end `/healthz` check |

The defaults match the default Terraform names (`project_name = "pulse"`, `environment = "dev"`).

## D4. Run the pipeline

Click **Build Now** for the first run (defaults are fine; `APP_URL` can stay empty on the very first run). After parameters appear, open **Build with Parameters**, set `APP_URL` to your `app_url`, and click **Build**. Watch the stage view:

1. Checkout
2. Format check
3. Go tests
4. Static analysis
5. Build image
6. Vulnerability scan (Trivy)
7. Push to ECR
8. Register task definition
9. Deploy to ECS + verify

The first run takes longest (Trivy database download, Go modules cache, Docker layers). The ECS deployment step waits up to 15 minutes for the service to stabilize. Because the single SQLite task is replaced using 0% minimum healthy / 100% maximum, expect a short downtime while the old task stops and the new task becomes healthy.

The pipeline performs its AWS work with the same CLI calls shown in the [AWS CLI runbook — Phase 5](#phase-5--what-the-jenkins-pipeline-runs-aws-cli-equivalents): `aws sts get-caller-identity`, `aws ecr describe-repositories`, `aws ecr get-login-password`, `aws ecs describe-task-definition`, `aws ecs register-task-definition`, `aws ecs update-service`, `aws ecs wait services-stable`, `aws ecs describe-services`. No Jenkins AWS credentials are needed — the EC2 instance profile supplies them.

**Checkpoint D4** — the build finishes green. In the console output you should see the newly registered task definition ARN, `ECS reports the service is stable`, `Deployment verified: <ARN> is running`, and the `/healthz` JSON containing `"status":"ok"` and `"version":"<your 40-char Git SHA>"`.

If the build fails, use the stage console output and the troubleshooting table in [Jenkins CI/CD](07-jenkins-cicd.md#troubleshooting) — the most common first-run causes are ECS tasks not starting (check ECS service events and `/ecs/pulse-dev` logs with the commands in E1), Trivy needing internet through NAT, or a parameter mismatch.

- Detailed Jenkins guide: [Jenkins CI/CD](07-jenkins-cicd.md)

---

# Part E — Verify the deployment and clean up

## E1. Verify the AWS deployment

Run this from the project root (`cd ..` first if your shell is still inside `terraform/`) with the C5 helper variables loaded:

```bash
# Non-AWS smoke checks
curl -s "$APP_URL/healthz"                                                # 200, version = deployed Git SHA
curl -s -o /dev/null -w 'dashboard HTTP %{http_code}\n' "$APP_URL/"       # 200
curl -s -o /dev/null -w '/metrics HTTP %{http_code}\n' "$APP_URL/metrics" # 403 for normal clients
```

Now verify the AWS resources with the AWS CLI:

```bash
# ECS service: ACTIVE, running 1/1, one COMPLETED deployment pointing at the new task definition
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,taskDefinition:taskDefinition,deploymentCount:length(deployments),rollout:deployments[0].rolloutState,rolloutReason:deployments[0].rolloutStateReason}' \
  --output json

# The running task's container health and image digest
TASK_ARN="$(aws ecs list-tasks --cluster "$ECS_CLUSTER" --service-name "$ECS_SERVICE" --desired-status RUNNING --region "$AWS_REGION" --query 'taskArns[0]' --output text)"
echo "Running task: $TASK_ARN"
aws ecs describe-tasks --cluster "$ECS_CLUSTER" --tasks "$TASK_ARN" --region "$AWS_REGION" \
  --query 'tasks[0].{lastStatus:lastStatus,desiredStatus:desiredStatus,availabilityZone:availabilityZone,health:healthStatus,containers:containers[].{name:name,lastStatus:lastStatus,health:healthStatus,image:image,imageDigest:imageDigest}}' \
  --output json

# Task definition in use: family, revision, image and mounted volume
aws ecs describe-task-definition --task-definition "$TASK_FAMILY" --region "$AWS_REGION" \
  --query 'taskDefinition.{family:family,revision:revision,image:containerDefinitions[0].image,volumes:volumes[].name}' --output json

# ALB target health
TG_ARN="$(aws elbv2 describe-target-groups --names "${NAME}-tg" --region "$AWS_REGION" --query 'TargetGroups[0].TargetGroupArn' --output text)"
aws elbv2 describe-target-health --target-group-arn "$TG_ARN" --region "$AWS_REGION" \
  --query 'TargetHealthDescriptions[].TargetHealth.{state:State,reason:Reason}' --output table

# ECR images (newest first; pipeline pushes only SHA tags)
aws ecr describe-images --repository-name "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'reverse(sort_by(imageDetails,&imagePushedAt))[:10].{tags:imageTags,digest:imageDigest,sizeBytes:imageSizeInBytes,pushedAt:imagePushedAt}' --output table

# CloudWatch log group, streams, and recent application logs
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].{name:logGroupName,retentionDays:retentionInDays}' --output table
aws logs describe-log-streams --log-group-name "/ecs/${NAME}" --order-by LastEventTime --descending --max-items 5 --region "$AWS_REGION" \
  --query 'logStreams[].{stream:logStreamName,lastEvent:lastEventTimestamp}' --output table
aws logs tail "/ecs/${NAME}" --since 15m --region "$AWS_REGION"

# CloudWatch alarms
aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue,metric:MetricName}' --output table

# EFS file system (persistent SQLite at /data/pulse.db)
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState,encrypted:Encrypted,throughput:ThroughputMode}' --output table
```

Open `$APP_URL` in a browser, add a monitor, and confirm checks run. AWS starts with **no demo endpoints** (`PULSE_SEED_DEMO=false`), so the dashboard is empty until you add your own public URL.

**Checkpoint E1**

- `/healthz` returns `status: ok` with the Git SHA version.
- The dashboard is reachable.
- `/metrics` returns 403 from your machine (public access blocked).
- ECS reports `runningCount == desiredCount == 1`, one deployment, and `rolloutState: COMPLETED`.
- The running task lists container health `HEALTHY`, and the target group target is `healthy`.
- CloudWatch shows recent JSON logs and the three alarms are `OK` (or `INSUFFICIENT_DATA` briefly).
- EFS is `available` and encrypted.

**Optional EFS persistence check:** add a monitor in the AWS dashboard, then force a new deployment and verify:

```bash
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --force-new-deployment --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{desired:desiredCount,running:runningCount,rollout:deployments[0].rolloutState,taskDefinition:taskDefinition}' --output json
curl -s "$APP_URL/healthz"
```

Reload the dashboard — the monitor and its checks persisted on EFS across the task replacement.

**Optional private Prometheus:** Terraform blocks `/metrics` from the public internet by default. To allow your Prometheus host, set `prometheus_allowed_cidr = ["<prometheus-egress-ip>/32"]` in `terraform.tfvars` (max 5 CIDRs) and run `terraform -chdir=terraform apply`. Find the egress IP with AWS CLI or a public-IP service:

```bash
# If Prometheus runs inside this VPC, the ALB sees the NAT Gateway's public IP:
aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[0].{publicIp:PublicIp,allocationId:AllocationId}' --output table
# If Prometheus runs from your own machine/office, get that network's egress IP instead:
curl -s https://checkip.amazonaws.com
```

After applying the allowlist, confirm the scrape succeeds from the allowlisted host and still returns 403 elsewhere:

```bash
curl -s "$APP_URL/metrics" | head -n 10
```

Then point a **private** Prometheus job at `http://<alb_dns_name>/metrics` as described in [Step 12 — Optional: scrape `/metrics` with a private Prometheus](06-aws-terraform.md#step-12--optional-scrape-metrics-with-a-private-prometheus). Terraform does not deploy Prometheus or Grafana in AWS; keep them private.

## E2. Clean up everything

Stop and delete the local stack and its data volumes (run from the project root):

```bash
docker compose down -v
```

Optional: scale the ECS service to zero before destroying so the single task drains first (this also makes `terraform destroy` faster):

```bash
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --desired-count 0 --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"
```

Destroy the AWS resources:

```bash
cd terraform
terraform destroy
```

Type `yes` when prompted. This removes the VPC, NAT Gateway, ALB, ECS service/task definition/cluster, ECR repository (including images), EFS file system (including the SQLite database), CloudWatch log group and alarms, Jenkins EC2 instance and IAM roles.

Verify from the project root with the AWS CLI that nothing is left behind. These queries should return empty output (use `export AWS_PROFILE`, `AWS_REGION`, `NAME`, `ECR_REPOSITORY` again if this is a new terminal; `EFS_ID` is only needed for the optional EFS check if it is still exported from C5):

```bash
cd ..

# Each command below should print nothing / None / an empty table
aws ecr describe-repositories --region "$AWS_REGION" \
  --query "repositories[?repositoryName=='${ECR_REPOSITORY}'].repositoryName" --output text
aws ecs list-clusters --region "$AWS_REGION" \
  --query "clusterArns[?contains(@, '/${NAME}')]" --output text
aws ec2 describe-instances --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-jenkins" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text
aws elbv2 describe-load-balancers --region "$AWS_REGION" \
  --query "LoadBalancers[?LoadBalancerName=='${NAME}-alb'].LoadBalancerName" --output text
aws elbv2 describe-target-groups --region "$AWS_REGION" \
  --query "TargetGroups[?TargetGroupName=='${NAME}-tg'].TargetGroupName" --output text
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].logGroupName' --output text
aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].AlarmName' --output text
aws ec2 describe-nat-gateways --region "$AWS_REGION" \
  --filter "Name=tag:Name,Values=${NAME}-nat" "Name=state,Values=available,pending" \
  --query 'NatGateways[].NatGatewayId' --output text
aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[].AllocationId' --output text
aws iam list-roles --query "Roles[?starts_with(RoleName, '${NAME}')].RoleName" --output table
aws iam list-instance-profiles --query "InstanceProfiles[?starts_with(InstanceProfileName, '${NAME}')].InstanceProfileName" --output table
aws sns list-topics --region "$AWS_REGION" \
  --query "Topics[?contains(TopicArn, ':${NAME}-alarms')].TopicArn" --output text

# Optional EFS check (only if EFS_ID is still set in this shell): expect FileSystemNotFound
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState}' --output table
```

If `terraform destroy` reported an error, wait a minute and run it again; dependency cleanup (task ENIs, load balancer, mount targets) can lag.

### If you created the optional S3 remote state in C2

The state bucket and lock table are **not** managed by Terraform and are left behind by `terraform destroy`. Remove them only when you no longer need the state (run from the project root; `jq` is required for the loops):

```bash
# Re-export these if you are in a new terminal
export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export TF_STATE_BUCKET="pulse-terraform-state-<your-account-id>"
export TF_LOCK_TABLE="pulse-terraform-locks"

# Current objects first (on a versioned bucket this adds delete markers)
aws s3 rm "s3://${TF_STATE_BUCKET}" --recursive

# Delete every object version, then every delete marker, page by page
while :; do
  PAYLOAD="$(aws s3api list-object-versions --bucket "$TF_STATE_BUCKET" \
    --query '{Objects: (Versions || `[]`)[].{Key:Key,VersionId:VersionId}}' --output json)"
  [ "$(printf '%s' "$PAYLOAD" | jq '.Objects | length')" -eq 0 ] && break
  aws s3api delete-objects --bucket "$TF_STATE_BUCKET" --delete "$PAYLOAD" >/dev/null
done
while :; do
  PAYLOAD="$(aws s3api list-object-versions --bucket "$TF_STATE_BUCKET" \
    --query '{Objects: (DeleteMarkers || `[]`)[].{Key:Key,VersionId:VersionId}}' --output json)"
  [ "$(printf '%s' "$PAYLOAD" | jq '.Objects | length')" -eq 0 ] && break
  aws s3api delete-objects --bucket "$TF_STATE_BUCKET" --delete "$PAYLOAD" >/dev/null
done

# Delete the now-empty bucket and confirm it is gone (expect 404 / Not Found)
aws s3api delete-bucket --bucket "$TF_STATE_BUCKET" --region "$AWS_REGION"
aws s3api head-bucket --bucket "$TF_STATE_BUCKET" 2>&1 | head -n 1 || true

# Only if you created the DynamoDB lock table for Terraform 1.9.x:
aws dynamodb delete-table --table-name "$TF_LOCK_TABLE" --region "$AWS_REGION" \
  --query 'TableDescription.TableStatus' --output text
aws dynamodb describe-table --table-name "$TF_LOCK_TABLE" --region "$AWS_REGION" 2>&1 | head -n 1 || true
```

Never point the cleanup block at the wrong bucket — it permanently deletes every version in `TF_STATE_BUCKET`.

**Checkpoint E2** — `docker ps` shows no Pulse containers, `terraform destroy` completes, all post-destroy AWS CLI queries return empty, and the S3 state bucket/lock table are deleted if you created them. Check the AWS console for an un-released Elastic IP or NAT Gateway if anything failed partway.

Full cleanup checklist and security/cost discussion: [Operations, security and cleanup](08-operations-security-cleanup.md).

---

## AWS CLI runbook — every command in order

This is the copy-paste master sequence of **every AWS CLI command in this walkthrough**, in execution order. Terraform, Docker, browser, and Jenkins UI steps between phases are shown as comments. Run blocks from the project root (`pulse/`) unless a block says otherwise; the helper variables are exported as you go. Commands containing `$INSTANCE_ID`, `$APP_URL`, etc. require the Phase 2 exports in the same terminal.

### Phase 0 — Credentials and environment

```bash
aws --version
aws configure sso --profile pulse      # skip if you already have a profile
aws sso login --profile pulse          # skip if you already have valid credentials

export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export NAME=pulse-dev                  # "<project_name>-<environment>" from terraform.tfvars
export ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"
export CALLER_ARN="$(aws sts get-caller-identity --query Arn --output text)"
aws sts get-caller-identity
aws configure list --profile pulse
```

### Phase 1 — Optional S3 remote state (before `terraform init`)

```bash
export TF_STATE_BUCKET="pulse-terraform-state-${ACCOUNT_ID}"   # globally unique; change if taken
export TF_LOCK_TABLE="pulse-terraform-locks"                   # Terraform 1.9.x only

if [ "$AWS_REGION" = "us-east-1" ]; then
  aws s3api create-bucket --bucket "$TF_STATE_BUCKET" --region "$AWS_REGION"
else
  aws s3api create-bucket --bucket "$TF_STATE_BUCKET" --region "$AWS_REGION" \
    --create-bucket-configuration LocationConstraint="$AWS_REGION"
fi
aws s3api put-bucket-versioning --bucket "$TF_STATE_BUCKET" --versioning-configuration Status=Enabled
aws s3api put-bucket-encryption --bucket "$TF_STATE_BUCKET" \
  --server-side-encryption-configuration '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}'
aws s3api put-public-access-block --bucket "$TF_STATE_BUCKET" \
  --public-access-block-configuration '{"BlockPublicAcls":true,"IgnorePublicAcls":true,"BlockPublicPolicy":true,"RestrictPublicBuckets":true}'
aws s3api get-bucket-versioning --bucket "$TF_STATE_BUCKET" --query 'Status' --output text

# Terraform 1.9.x lock table only:
aws dynamodb create-table --table-name "$TF_LOCK_TABLE" \
  --attribute-definitions AttributeName=LockID,AttributeType=S \
  --key-schema AttributeName=LockID,KeyType=HASH \
  --billing-mode PAY_PER_REQUEST --region "$AWS_REGION"
aws dynamodb describe-table --table-name "$TF_LOCK_TABLE" --region "$AWS_REGION" \
  --query 'Table.TableStatus' --output text
```

```text
# Non-AWS steps between Phase 1 and Phase 2:
#   cp terraform/backend.tf.example terraform/backend.tf   (fill in bucket/key/region/lock settings)
#   cd terraform
#   cp terraform.tfvars.example terraform.tfvars           (edit region, CIDRs, alarm_email, ...)
#   terraform init                                         (use -migrate-state if migrating existing local state)
#   terraform fmt -check -recursive && terraform validate
#   terraform plan -out=tfplan && terraform apply tfplan
#   cd ..
```

### Phase 2 — Load helper variables and confirm Terraform resources

```bash
export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export NAME=pulse-dev
export APP_URL="$(terraform -chdir=terraform output -raw app_url)"
export ALB_DNS="$(terraform -chdir=terraform output -raw alb_dns_name)"
export INSTANCE_ID="$(terraform -chdir=terraform output -raw jenkins_instance_id)"
export EFS_ID="$(terraform -chdir=terraform output -raw efs_file_system_id)"
export ECR_REPOSITORY="$(terraform -chdir=terraform output -raw ecr_repository_name)"
export ECR_REPO_URL="$(terraform -chdir=terraform output -raw ecr_repository_url)"
export ECS_CLUSTER="$(terraform -chdir=terraform output -raw ecs_cluster_name)"
export ECS_SERVICE="$(terraform -chdir=terraform output -raw ecs_service_name)"
export TASK_FAMILY="$(terraform -chdir=terraform output -raw task_definition_family)"
export CONTAINER_NAME="$(terraform -chdir=terraform output -raw container_name)"
export ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text)"

# Resource checks
aws ecr describe-repositories --repository-names "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'repositories[0].{uri:repositoryUri,immutable:imageTagMutability,scanOnPush:imageScanningConfiguration.scanOnPush}' --output table
aws ecs describe-clusters --clusters "$ECS_CLUSTER" --region "$AWS_REGION" \
  --query 'clusters[0].{name:clusterName,status:status,activeServices:activeServicesCount,runningTasks:runningTasksCount,pendingTasks:pendingTasksCount}' --output table
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,rollout:deployments[0].rolloutState,reason:deployments[0].rolloutStateReason}' --output json
aws elbv2 describe-load-balancers --names "${NAME}-alb" --region "$AWS_REGION" \
  --query 'LoadBalancers[0].{dns:DNSName,scheme:Scheme,state:State.Code}' --output table
aws elbv2 describe-target-groups --names "${NAME}-tg" --region "$AWS_REGION" \
  --query 'TargetGroups[0].{arn:TargetGroupArn,targetType:TargetType,path:HealthCheckPath}' --output table
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState,encrypted:Encrypted,throughput:ThroughputMode}' --output table
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].{name:logGroupName,retentionDays:retentionInDays}' --output table
aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue,metric:MetricName}' --output table
aws ec2 describe-instances --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-jenkins" "Name=instance-state-name,Values=pending,running" \
  --query 'Reservations[].Instances[].{id:InstanceId,state:State.Name,type:InstanceType,privateIp:PrivateIpAddress}' --output table
aws ssm describe-instance-information --region "$AWS_REGION" \
  --filters "Key=InstanceIds,Values=${INSTANCE_ID}" \
  --query 'InstanceInformationList[0].{id:InstanceId,ping:PingStatus,platform:PlatformName,agent:AgentVersion}' --output table
aws iam get-role --role-name "${NAME}-ecs-execution" --query 'Role.Arn' --output text
aws iam get-role --role-name "${NAME}-ecs-task" --query 'Role.Arn' --output text
aws iam get-instance-profile --instance-profile-name "${NAME}-jenkins" --query 'InstanceProfile.Roles[0].RoleName' --output text
aws ec2 describe-nat-gateways --region "$AWS_REGION" \
  --filter "Name=tag:Name,Values=${NAME}-nat" "Name=state,Values=available,pending" \
  --query 'NatGateways[].{id:NatGatewayId,state:State,publicIp:NatGatewayAddresses[0].PublicIp}' --output table
aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[].{publicIp:PublicIp,allocationId:AllocationId,associationId:AssociationId}' --output table
```

### Phase 3 — Optional direct bootstrap image (skip if Jenkins builds the first image)

```bash
ECR_REGISTRY="${ECR_REPO_URL%%/*}"
aws ecr get-login-password --region "$AWS_REGION" | docker login --username AWS --password-stdin "$ECR_REGISTRY"

# Docker build/push (not AWS CLI, included because ECS needs an image)
docker build --platform linux/amd64 --build-arg VERSION=bootstrap -t "$ECR_REPO_URL:latest" .
docker push "$ECR_REPO_URL:latest"

aws ecr describe-images --repository-name "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'reverse(sort_by(imageDetails,&imagePushedAt))[:5].{tags:imageTags,digest:imageDigest,sizeBytes:imageSizeInBytes,pushedAt:imagePushedAt}' --output table
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --force-new-deployment --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,rollout:deployments[0].rolloutState}' --output table
aws logs tail "/ecs/${NAME}" --since 5m --region "$AWS_REGION"
```

### Phase 4 — Jenkins access over SSM

```bash
# Wait until SSM reports Online (repeat until it does)
aws ec2 describe-instance-status --instance-ids "$INSTANCE_ID" --include-all-instances --region "$AWS_REGION" \
  --query 'InstanceStatuses[0].{state:InstanceState.Name,system:SystemStatus.Status,instance:InstanceStatus.Status}' --output table
aws ssm describe-instance-information --region "$AWS_REGION" \
  --filters "Key=InstanceIds,Values=${INSTANCE_ID}" \
  --query 'InstanceInformationList[0].{id:InstanceId,ping:PingStatus,platform:PlatformName,agent:AgentVersion}' --output table

# Terminal 1 — keep this port-forward session open, then browse http://127.0.0.1:8080
aws ssm start-session --target "$INSTANCE_ID" \
  --document-name AWS-StartPortForwardingSession \
  --parameters '{"portNumber":["8080"],"localPortNumber":["8080"]}' \
  --region "$AWS_REGION"

# Terminal 2 — read the initial Jenkins admin password via SSM
CMD_ID="$(aws ssm send-command --region "$AWS_REGION" --instance-ids "$INSTANCE_ID" \
  --document-name AWS-RunShellScript \
  --parameters 'commands=["cat /var/lib/jenkins/secrets/initialAdminPassword"]' \
  --query 'Command.CommandId' --output text)"
aws ssm wait command-executed --region "$AWS_REGION" --command-id "$CMD_ID" --instance-id "$INSTANCE_ID"
aws ssm get-command-invocation --region "$AWS_REGION" --command-id "$CMD_ID" --instance-id "$INSTANCE_ID" \
  --query 'StandardOutputContent' --output text

# Optional — sanity-check the Jenkins build host via SSM
CHECK_ID="$(aws ssm send-command --region "$AWS_REGION" --instance-ids "$INSTANCE_ID" \
  --document-name AWS-RunShellScript \
  --parameters 'commands=["go version","gcc --version | head -n 1","docker --version","java -version 2>&1 | head -n 1","jenkins --version || true","aws --version","jq --version"]' \
  --query 'Command.CommandId' --output text)"
aws ssm wait command-executed --region "$AWS_REGION" --command-id "$CHECK_ID" --instance-id "$INSTANCE_ID"
aws ssm get-command-invocation --region "$AWS_REGION" --command-id "$CHECK_ID" --instance-id "$INSTANCE_ID" \
  --query 'StandardOutputContent' --output text

# Optional — interactive SSM shell (inside it: sudo cat /var/lib/jenkins/secrets/initialAdminPassword)
aws ssm start-session --target "$INSTANCE_ID" --region "$AWS_REGION"
```

```text
# Non-AWS steps between Phase 4 and Phase 5:
#   Jenkins UI: unlock wizard -> install suggested plugins -> create admin user
#   Jenkins UI: New Item -> Pipeline "pulse" -> Pipeline script from SCM -> repo URL + branch + Jenkinsfile
#   Jenkins UI: Build Now (first run), then Build with Parameters with APP_URL=$APP_URL
#   (The pipeline runs these same AWS CLI calls via the EC2 instance profile.)
```

### Phase 5 — What the Jenkins pipeline runs (AWS CLI equivalents)

These mirror stages 7–9 of `Jenkinsfile` for a commit already checked out. They are a reference/manual fallback — normally you just click **Build** in Jenkins. `PULSE_LOCAL_IMAGE` must exist locally (built by stage 5 of the pipeline). On Windows Git Bash, prefix the `docker run -v /var/run/docker.sock...` line with `MSYS_NO_PATHCONV=1` if replaying the scan locally.

```bash
export TASK_DEFINITION_FAMILY="$TASK_FAMILY"
export GIT_SHA="$(git rev-parse HEAD)"
export PULSE_LOCAL_IMAGE="pulse-ci:${GIT_SHA}"
export ACCOUNT_ID="$(aws sts get-caller-identity --query Account --output text --region "$AWS_REGION")"
export ECR_REGISTRY="${ACCOUNT_ID}.dkr.ecr.${AWS_REGION}.amazonaws.com"

# Stages 5–6 mirror (Docker + Trivy, not AWS CLI)
docker build --build-arg VERSION="$GIT_SHA" -t "$PULSE_LOCAL_IMAGE" .
docker run --rm -v /var/run/docker.sock:/var/run/docker.sock:ro -v pulse-trivy-cache:/root/.cache/trivy \
  aquasec/trivy:0.77.0 image --exit-code 1 --ignore-unfixed --no-progress --scanners vuln \
  --severity HIGH,CRITICAL "$PULSE_LOCAL_IMAGE"

# Stage 7 — Push to ECR (immutable commit-SHA tag only; never `latest`)
aws sts get-caller-identity --query Account --output text --region "$AWS_REGION"
aws ecr describe-repositories --repository-names "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'repositories[0].repositoryUri' --output text
aws ecr get-login-password --region "$AWS_REGION" | docker login --username AWS --password-stdin "$ECR_REGISTRY"
export IMAGE_URI="${ECR_REGISTRY}/${ECR_REPOSITORY}:${GIT_SHA}"
docker tag "$PULSE_LOCAL_IMAGE" "$IMAGE_URI"
docker push "$IMAGE_URI"

# Stage 8 — Register a new task-definition revision that preserves EFS/env/logs/health check
aws ecs describe-task-definition --task-definition "$TASK_DEFINITION_FAMILY" --region "$AWS_REGION" \
  --query taskDefinition > taskdef.current.json
jq --arg IMAGE "$IMAGE_URI" --arg CONTAINER "$CONTAINER_NAME" \
  '.containerDefinitions = (.containerDefinitions | map(if .name == $CONTAINER then .image = $IMAGE else . end)) | del(.taskDefinitionArn, .revision, .status, .requiresAttributes, .compatibilities, .registeredAt, .registeredBy, .deregisteredAt)' \
  taskdef.current.json > taskdef.next.json
jq -e --arg IMAGE "$IMAGE_URI" --arg CONTAINER "$CONTAINER_NAME" \
  'any(.containerDefinitions[]; .name == $CONTAINER and .image == $IMAGE)' taskdef.next.json > /dev/null
export TASK_DEF_ARN="$(aws ecs register-task-definition --cli-input-json file://taskdef.next.json \
  --region "$AWS_REGION" --query 'taskDefinition.taskDefinitionArn' --output text)"
echo "Registered: $TASK_DEF_ARN"

# Stage 9 — Deploy the service, wait for stability, verify convergence and end-to-end health
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" \
  --task-definition "$TASK_DEF_ARN" --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,taskDefinition:taskDefinition,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,taskDefinition:taskDefinition,deploymentCount:length(deployments),rolloutState:deployments[0].rolloutState,rolloutStateReason:deployments[0].rolloutStateReason}' \
  --output json
curl -fsS --retry 10 --retry-delay 6 --retry-all-errors --max-time 5 "${APP_URL%/}/healthz"
```

Confirm the assertions from the Jenkinsfile with `jq` on the `describe-services` JSON: `status == "ACTIVE"`, `desired == running > 0`, `deploymentCount == 1`, `taskDefinition == $TASK_DEF_ARN`, `rolloutState == "COMPLETED"`.

### Phase 6 — Verify the deployment

```bash
# Service and running task
aws ecs describe-services --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION" \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,taskDefinition:taskDefinition,deploymentCount:length(deployments),rollout:deployments[0].rolloutState,rolloutReason:deployments[0].rolloutStateReason}' \
  --output json
TASK_ARN="$(aws ecs list-tasks --cluster "$ECS_CLUSTER" --service-name "$ECS_SERVICE" --desired-status RUNNING --region "$AWS_REGION" --query 'taskArns[0]' --output text)"
aws ecs list-tasks --cluster "$ECS_CLUSTER" --service-name "$ECS_SERVICE" --desired-status RUNNING --region "$AWS_REGION" --query 'taskArns' --output table
aws ecs describe-tasks --cluster "$ECS_CLUSTER" --tasks "$TASK_ARN" --region "$AWS_REGION" \
  --query 'tasks[0].{lastStatus:lastStatus,desiredStatus:desiredStatus,availabilityZone:availabilityZone,health:healthStatus,containers:containers[].{name:name,lastStatus:lastStatus,health:healthStatus,image:image,imageDigest:imageDigest}}' \
  --output json
aws ecs describe-task-definition --task-definition "$TASK_FAMILY" --region "$AWS_REGION" \
  --query 'taskDefinition.{family:family,revision:revision,image:containerDefinitions[0].image,volumes:volumes[].name}' --output json

# ALB target health and listener
TG_ARN="$(aws elbv2 describe-target-groups --names "${NAME}-tg" --region "$AWS_REGION" --query 'TargetGroups[0].TargetGroupArn' --output text)"
aws elbv2 describe-target-health --target-group-arn "$TG_ARN" --region "$AWS_REGION" \
  --query 'TargetHealthDescriptions[].TargetHealth.{state:State,reason:Reason}' --output table
LB_ARN="$(aws elbv2 describe-load-balancers --names "${NAME}-alb" --region "$AWS_REGION" --query 'LoadBalancers[0].LoadBalancerArn' --output text)"
aws elbv2 describe-listeners --load-balancer-arn "$LB_ARN" --region "$AWS_REGION" \
  --query 'Listeners[].{port:Port,protocol:Protocol,action:DefaultActions[0].Type}' --output table

# Images, logs, alarms, EFS
aws ecr describe-images --repository-name "$ECR_REPOSITORY" --region "$AWS_REGION" \
  --query 'reverse(sort_by(imageDetails,&imagePushedAt))[:10].{tags:imageTags,digest:imageDigest,sizeBytes:imageSizeInBytes,pushedAt:imagePushedAt}' --output table
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].{name:logGroupName,retentionDays:retentionInDays}' --output table
aws logs describe-log-streams --log-group-name "/ecs/${NAME}" --order-by LastEventTime --descending --max-items 5 --region "$AWS_REGION" \
  --query 'logStreams[].{stream:logStreamName,lastEvent:lastEventTimestamp}' --output table
aws logs tail "/ecs/${NAME}" --since 15m --region "$AWS_REGION"
aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].{name:AlarmName,state:StateValue,metric:MetricName}' --output table
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState,encrypted:Encrypted,throughput:ThroughputMode}' --output table

# Optional EFS persistence test: force a fresh task, wait, then reload the dashboard
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --force-new-deployment --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"

# Optional private Prometheus egress-IP lookup
aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[0].{publicIp:PublicIp,allocationId:AllocationId}' --output table
```

### Phase 7 — Cleanup and post-destroy verification

```bash
# Optional: drain the ECS service before terraform destroy
aws ecs update-service --cluster "$ECS_CLUSTER" --service "$ECS_SERVICE" --desired-count 0 --region "$AWS_REGION" \
  --query 'service.{serviceName:serviceName,desiredCount:desiredCount}' --output json
aws ecs wait services-stable --cluster "$ECS_CLUSTER" --services "$ECS_SERVICE" --region "$AWS_REGION"

# Non-AWS step: from pulse/terraform run `terraform destroy` and confirm with `yes`; then return to project root
```

```bash
# Post-destroy verification (new terminal safe: only AWS_PROFILE/AWS_REGION/NAME/ECR_REPOSITORY are needed)
export AWS_PROFILE=pulse
export AWS_REGION=us-east-1
export NAME=pulse-dev
export ECR_REPOSITORY=pulse-dev

aws ecr describe-repositories --region "$AWS_REGION" \
  --query "repositories[?repositoryName=='${ECR_REPOSITORY}'].repositoryName" --output text
aws ecs list-clusters --region "$AWS_REGION" \
  --query "clusterArns[?contains(@, '/${NAME}')]" --output text
aws ec2 describe-instances --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-jenkins" "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text
aws elbv2 describe-load-balancers --region "$AWS_REGION" \
  --query "LoadBalancers[?LoadBalancerName=='${NAME}-alb'].LoadBalancerName" --output text
aws elbv2 describe-target-groups --region "$AWS_REGION" \
  --query "TargetGroups[?TargetGroupName=='${NAME}-tg'].TargetGroupName" --output text
aws logs describe-log-groups --log-group-name-prefix "/ecs/${NAME}" --region "$AWS_REGION" \
  --query 'logGroups[].logGroupName' --output text
aws cloudwatch describe-alarms --alarm-name-prefix "$NAME" --region "$AWS_REGION" \
  --query 'MetricAlarms[].AlarmName' --output text
aws ec2 describe-nat-gateways --region "$AWS_REGION" \
  --filter "Name=tag:Name,Values=${NAME}-nat" "Name=state,Values=available,pending" \
  --query 'NatGateways[].NatGatewayId' --output text
aws ec2 describe-addresses --region "$AWS_REGION" \
  --filters "Name=tag:Name,Values=${NAME}-nat-eip" \
  --query 'Addresses[].AllocationId' --output text
aws iam list-roles --query "Roles[?starts_with(RoleName, '${NAME}')].RoleName" --output table
aws iam list-instance-profiles --query "InstanceProfiles[?starts_with(InstanceProfileName, '${NAME}')].InstanceProfileName" --output table
aws sns list-topics --region "$AWS_REGION" \
  --query "Topics[?contains(TopicArn, ':${NAME}-alarms')].TopicArn" --output text

# Optional EFS check while EFS_ID is still exported from Phase 2 (expected: FileSystemNotFound)
aws efs describe-file-systems --file-system-id "$EFS_ID" --region "$AWS_REGION" \
  --query 'FileSystems[0].{id:FileSystemId,state:LifeCycleState}' --output table
```

```bash
# Optional S3 state bucket cleanup — only if you created it in Phase 1
export TF_STATE_BUCKET="pulse-terraform-state-<your-account-id>"
export TF_LOCK_TABLE="pulse-terraform-locks"

aws s3 rm "s3://${TF_STATE_BUCKET}" --recursive
while :; do
  PAYLOAD="$(aws s3api list-object-versions --bucket "$TF_STATE_BUCKET" \
    --query '{Objects: (Versions || `[]`)[].{Key:Key,VersionId:VersionId}}' --output json)"
  [ "$(printf '%s' "$PAYLOAD" | jq '.Objects | length')" -eq 0 ] && break
  aws s3api delete-objects --bucket "$TF_STATE_BUCKET" --delete "$PAYLOAD" >/dev/null
done
while :; do
  PAYLOAD="$(aws s3api list-object-versions --bucket "$TF_STATE_BUCKET" \
    --query '{Objects: (DeleteMarkers || `[]`)[].{Key:Key,VersionId:VersionId}}' --output json)"
  [ "$(printf '%s' "$PAYLOAD" | jq '.Objects | length')" -eq 0 ] && break
  aws s3api delete-objects --bucket "$TF_STATE_BUCKET" --delete "$PAYLOAD" >/dev/null
done
aws s3api delete-bucket --bucket "$TF_STATE_BUCKET" --region "$AWS_REGION"
aws s3api head-bucket --bucket "$TF_STATE_BUCKET" 2>&1 | head -n 1 || true

# Terraform 1.9.x lock table only
aws dynamodb delete-table --table-name "$TF_LOCK_TABLE" --region "$AWS_REGION" \
  --query 'TableDescription.TableStatus' --output text
aws dynamodb describe-table --table-name "$TF_LOCK_TABLE" --region "$AWS_REGION" 2>&1 | head -n 1 || true
```

---

## One-page command summary

```bash
# Local Go
export CGO_ENABLED=1 PULSE_SEED_DEMO=true
go run ./cmd/pulse
CGO_ENABLED=1 go test -count=1 ./...

# Local stack
cp .env.example .env                    # change GRAFANA_ADMIN_PASSWORD / ports if needed
docker compose up -d --build
docker compose ps
docker compose down -v

# Terraform
cd terraform
cp terraform.tfvars.example terraform.tfvars
terraform init && terraform validate && terraform plan -out=tfplan && terraform apply tfplan
terraform output
terraform output -raw jenkins_port_forward_command
terraform destroy

# Verify AWS after the first Jenkins build
curl -s "$(terraform output -raw app_url)/healthz"
```

Every AWS CLI command, in execution order: [AWS CLI runbook](#aws-cli-runbook--every-command-in-order).

## Where to go next

- Deep dives by topic: [Documentation index](README.md)
- Troubleshooting across all layers: [Operations, security and cleanup — troubleshooting matrix](08-operations-security-cleanup.md#troubleshooting-matrix)
- Project overview: [README](../README.md)
