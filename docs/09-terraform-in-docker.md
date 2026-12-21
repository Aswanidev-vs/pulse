# Terraform in Docker guide

Run the entire **Terraform side** of Pulse inside Docker — no local Terraform installation required. This guide uses the `terraform/` folder as the workspace and keeps your AWS profile, SSO session, state and plans on your machine through mounts.

> **What runs where:** Terraform, the AWS CLI and `jq` run inside the `pulse-terraform:1.10.5` container. Your HCL, `terraform.tfvars`, `backend.tf`, state, saved plans and provider cache live in `pulse/terraform/` on the host. Your AWS config/SSO token cache lives in `~/.aws` on the host.

## Files added for this

| File | Purpose |
| --- | --- |
| `terraform/Dockerfile` | Builds the runner image: Debian bookworm-slim + **Terraform 1.10.5** (SHA-256 pinned, amd64/arm64) + **AWS CLI v2** + `jq` |
| `terraform/.dockerignore` | Ignores the whole build context except `Dockerfile`, so state, plans, tfvars and backend files are never sent to the Docker daemon during a build |
| `terraform/tf-docker.sh` | Bash / Git Bash / macOS / Linux wrapper: auto-builds the image, mounts the folders, runs `terraform …` or `aws …` / `sh` |
| `terraform/tf-docker.ps1` | PowerShell wrapper with the same behavior |
| `Makefile` targets | `terraform-build`, `terraform-check`, `terraform-init`, `terraform-plan`, `terraform-apply`, `terraform-destroy` |

The container entrypoint is `terraform`. The wrapper starts it automatically on first use and mounts:

```text
host: pulse/terraform/   →  container: /workspace   (read-write)
host: ~/.aws/            →  container: /root/.aws   (read-write, for AWS config + SSO cache)
```

## Prerequisites

- Docker Desktop (Windows/macOS) or Docker Engine + Compose (Linux) with the daemon running.
- Network access on first run: the image downloads Terraform 1.10.5, AWS CLI v2 and `jq`; `terraform init` downloads the AWS provider into `terraform/.terraform/`.
- An AWS account/profile for `plan`/`apply`/`destroy`. `version`, `fmt`, `validate` and `init -backend=false` work without AWS credentials.

## Quick start (Git Bash / macOS / Linux)

From the project root (`pulse/`):

```bash
# Make the wrapper executable (only needed once on Unix-like systems)
chmod +x terraform/tf-docker.sh

# Build the image now (optional — the wrapper auto-builds on first use)
make terraform-build
# or: docker build -t pulse-terraform:1.10.5 terraform

# Verify the tools inside the container
./terraform/tf-docker.sh version
./terraform/tf-docker.sh aws --version
```

Expected: `Terraform v1.10.5` and `aws-cli/2.x`. Terraform may print a notice that a newer Terraform exists; this project is validated with 1.10.5 and the provider lock file.

## Step 1 — Log in to AWS from inside the container

The wrapper sets `AWS_PROFILE=pulse` and `AWS_REGION=us-east-1` by default (override them in your shell if needed). `~/.aws` is mounted read-write, so configuration and SSO tokens persist on your host and are shared with the host AWS CLI.

### Option A — AWS IAM Identity Center (SSO), interactive setup

Run this in a **real terminal** (Git Bash, PowerShell, macOS Terminal). The wrapper allocates a TTY automatically when available.

```bash
# First time only: configure the profile (prompts for SSO start URL, region, account, role)
./terraform/tf-docker.sh aws configure sso --profile pulse

# Log in. Use the device-code flow with no browser — inside a container the browser callback
# to localhost cannot reach your host browser, so device code is the reliable option.
./terraform/tf-docker.sh aws sso login --profile pulse --use-device-code --no-browser

# Confirm who you are
./terraform/tf-docker.sh aws sts get-caller-identity
```

The device-code login prints a URL and a code; open the URL in your normal browser and enter the code. The token is cached in `~/.aws/sso/cache` on your host. When the session expires (usually hours later), rerun the `aws sso login` line — no need to reconfigure.

### Option B — Host already has a working AWS profile

If `aws sts get-caller-identity` already works on your host with a profile (SSO, `credential_process`, or keys in `~/.aws/credentials`), the wrapper mounts that same `~/.aws`. Point it at your profile and region:

```bash
AWS_PROFILE=my-profile AWS_REGION=us-east-1 ./terraform/tf-docker.sh aws sts get-caller-identity
AWS_PROFILE=my-profile AWS_REGION=us-east-1 ./terraform/tf-docker.sh plan -out=tfplan
```

### Option C — Environment-variable credentials

The wrapper forwards `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `AWS_SECURITY_TOKEN` and `TF_LOG` when set, plus every `TF_VAR_*` variable:

```bash
export AWS_ACCESS_KEY_ID=...
export AWS_SECRET_ACCESS_KEY=...
export AWS_SESSION_TOKEN=...          # if temporary credentials
./terraform/tf-docker.sh aws sts get-caller-identity
```

- **Custom AWS folder:** `AWS_CONFIG_DIR=/path/to/.aws ./terraform/tf-docker.sh init` (default is `~/.aws`).
- **Custom images/flags:** `TF_DOCKER_IMAGE=pulse-terraform:dev`, `DOCKER=/path/to/docker`.
- **Browser/SSO tips:** if your organization requires the authorization-code flow instead of device code, run `aws sso login` on the host AWS CLI and then run Terraform in Docker — the wrapper reuses the mounted token cache.

## Step 2 — Configure and run Terraform in Docker

The workspace inside the container is `terraform/` on your host, so paths in Terraform arguments are relative to `pulse/terraform/` — **do not pass `-chdir=terraform` inside the wrapper**.

From `pulse/`:

```bash
# 1. Variables (already present in this repo; create from the example if missing)
cp -n terraform/terraform.tfvars.example terraform/terraform.tfvars
#    edit terraform/terraform.tfvars as described in 06-aws-terraform.md

# 2. Initialise: downloads the AWS provider into terraform/.terraform and configures backend.tf
./terraform/tf-docker.sh init

# 3. Format check and validation (no AWS credentials needed)
./terraform/tf-docker.sh fmt -check -recursive
./terraform/tf-docker.sh validate

# 4. Plan and review
./terraform/tf-docker.sh plan -out=tfplan

# 5. Apply the saved plan (saved as terraform/tfplan on your host)
./terraform/tf-docker.sh apply tfplan

# 6. Read outputs
./terraform/tf-docker.sh output
./terraform/tf-docker.sh output -raw app_url
./terraform/tf-docker.sh output -raw jenkins_instance_id
```

`init` works even without credentials when you only want to check configuration: `./terraform/tf-docker.sh init -backend=false && ./terraform/tf-docker.sh validate`.

### Using Docker-mode outputs with the rest of the walkthrough

In [the complete walkthrough](00-complete-walkthrough.md), host Terraform commands read outputs with `terraform -chdir=terraform output -raw <name>`. In Docker mode, use the wrapper instead:

```bash
export APP_URL="$(./terraform/tf-docker.sh output -raw app_url)"
export INSTANCE_ID="$(./terraform/tf-docker.sh output -raw jenkins_instance_id)"
export EFS_ID="$(./terraform/tf-docker.sh output -raw efs_file_system_id)"
export ECR_REPOSITORY="$(./terraform/tf-docker.sh output -raw ecr_repository_name)"
export ECR_REPO_URL="$(./terraform/tf-docker.sh output -raw ecr_repository_url)"
export ECS_CLUSTER="$(./terraform/tf-docker.sh output -raw ecs_cluster_name)"
export ECS_SERVICE="$(./terraform/tf-docker.sh output -raw ecs_service_name)"
export TASK_FAMILY="$(./terraform/tf-docker.sh output -raw task_definition_family)"
export CONTAINER_NAME="$(./terraform/tf-docker.sh output -raw container_name)"
```

Everything else in the walkthrough (AWS CLI checks, Jenkins over SSM, ECR/ECS/CloudWatch verification, cleanup) stays the same. The runner's AWS CLI can also run those commands inside Docker:

```bash
./terraform/tf-docker.sh aws sts get-caller-identity
./terraform/tf-docker.sh aws ecr describe-repositories --repository-names pulse-dev --region us-east-1
./terraform/tf-docker.sh aws ecs describe-services --cluster pulse-dev --services pulse-dev --region us-east-1
./terraform/tf-docker.sh aws logs tail /ecs/pulse-dev --since 15m --region us-east-1
```

> **Port forwarding exception:** `aws ssm start-session --document-name AWS-StartPortForwardingSession` needs published ports/TTY handling on your host. Run the Jenkins port-forward command from [Part D of the walkthrough](00-complete-walkthrough.md#d1-open-jenkins-through-ssm-port-forwarding) with the host AWS CLI, not through the Terraform wrapper.

### Destroy with Docker

```bash
./terraform/tf-docker.sh destroy
# type yes when prompted
```

## PowerShell (Windows)

Run from the project root in PowerShell:

```powershell
# Verify
.\terraform\tf-docker.ps1 version

# Configure / login (interactive terminal; device code + no browser for container SSO)
.\terraform\tf-docker.ps1 aws configure sso --profile pulse
.\terraform\tf-docker.ps1 aws sso login --profile pulse --use-device-code --no-browser
.\terraform\tf-docker.ps1 aws sts get-caller-identity

# Terraform
.\terraform\tf-docker.ps1 init
.\terraform\tf-docker.ps1 fmt -check -recursive
.\terraform\tf-docker.ps1 validate
.\terraform\tf-docker.ps1 plan -out=tfplan
.\terraform\tf-docker.ps1 apply tfplan
.\terraform\tf-docker.ps1 output -raw app_url
.\terraform\tf-docker.ps1 destroy
```

- Profile/region overrides: `$env:AWS_PROFILE = "my-profile"; $env:AWS_REGION = "us-east-1"` before running the wrapper.
- If PowerShell blocks local scripts: `powershell -ExecutionPolicy Bypass -File .\terraform\tf-docker.ps1 init` (or unblock the file in its properties).
- Calling `aws ...` or `sh` / `bash` as the first argument runs that binary inside the container, exactly like the bash wrapper.

## Make targets

| Command | What it runs in Docker |
| --- | --- |
| `make terraform-build` | Builds `pulse-terraform:1.10.5` from `terraform/Dockerfile` |
| `make terraform-check` | `init -backend=false`, `fmt -check -recursive`, `validate` — safe credential-free check |
| `make terraform-init` | `terraform init` (uses your `terraform/backend.tf` and variables) |
| `make terraform-plan` | `terraform plan -out=tfplan` |
| `make terraform-apply` | `terraform apply tfplan` |
| `make terraform-destroy` | `terraform destroy` |

Make runs the bash wrapper (`terraform/tf-docker.sh`), so use Git Bash/WSL on Windows; native PowerShell users should call `tf-docker.ps1` directly.

## Remote state (S3 backend)

`terraform/backend.tf` on the host is mounted into `/workspace`, so a backend configuration works exactly as it does with local Terraform:

1. Put the S3 backend block in `terraform/backend.tf` (see [`backend.tf.example`](../terraform/backend.tf.example) and [step 13 of the AWS guide](06-aws-terraform.md#step-13--optional-s3-remote-state)).
2. Log in with the AWS CLI inside the container (Step 1 above) so Terraform has credentials in `/root/.aws` or environment variables.
3. Run `./terraform/tf-docker.sh init`. If you already had local state and are migrating it to S3 for the first time, run `./terraform/tf-docker.sh init -migrate-state` instead.
4. The S3 bucket and DynamoDB lock table (Terraform 1.9.x) can be created and inspected with the container's AWS CLI, for example `./terraform/tf-docker.sh aws s3api get-bucket-versioning --bucket <bucket>`.

Terraform writes its provider cache and state into the mounted `terraform/` directory, so it persists between container runs. Nothing in `/workspace` is baked into the image.

## How it works

1. **Image build** (`terraform/Dockerfile`): Debian slim + AWS CLI v2 installer + Terraform 1.10.5 zip (checksum verified) + `jq`. `TARGETARCH` selects the amd64 or arm64 binaries. The image is tagged `pulse-terraform:1.10.5`; the wrapper builds it automatically if missing.
2. **Run** (`tf-docker.sh` / `tf-docker.ps1`): computes the host paths, mounts `terraform/` at `/workspace` and `~/.aws` at `/root/.aws`, forwards AWS/Terraform env vars, and starts the container with the Terraform entrypoint (`terraform`) or overrides it for `aws` / `sh`.
3. **Git Bash path handling**: the bash wrapper converts mount sources to Windows paths (`E:/...`) with `cygpath` on MSYS/Git Bash and disables MSYS argument rewriting for container paths like `/workspace`, so it works from Git Bash on Windows as well as Linux/macOS.
4. **Safety**: `.dockerignore` excludes everything except the Dockerfile. Your `terraform.tfvars`, `backend.tf`, state and plan files are mounted at runtime only and never copied into an image layer.

## Updating or rebuilding the runner

```bash
# Rebuild after editing terraform/Dockerfile
make terraform-build
# or
docker build -t pulse-terraform:1.10.5 terraform

# Force a fully fresh build
docker build --no-cache -t pulse-terraform:1.10.5 terraform
```

The pinned Terraform version is `1.10.5` (matches the project's validated config and docs). To bump it, edit `ARG TERRAFORM_VERSION` and both SHA-256 values in `terraform/Dockerfile`, rebuild, then regenerate/commit `terraform/.terraform.lock.hcl` by running `./terraform/tf-docker.sh init -upgrade`.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `tf-docker: the Docker daemon is not running` | Docker Desktop/Engine stopped | Start Docker Desktop (or `sudo systemctl start docker`) and rerun |
| `tf-docker: Docker CLI not found` | Docker not on `PATH` | Open a new terminal or set `DOCKER=/path/to/docker` |
| `permission denied: ./terraform/tf-docker.sh` | Executable bit lost (archive/copy) | Run `chmod +x terraform/tf-docker.sh` or invoke `bash terraform/tf-docker.sh …` |
| `docker: Error response from daemon: ... the working directory 'C:/Program Files/Git/workspace' is invalid` | Old copy of wrapper with MSYS path conversion | Use the current `tf-docker.sh` (converts paths with `cygpath` and sets `MSYS_NO_PATHCONV=1`); or run via PowerShell wrapper |
| SSO login hangs or browser never reaches localhost | Authorization-code callback runs inside the container | Use `./terraform/tf-docker.sh aws sso login --profile pulse --use-device-code --no-browser`, open the printed URL in your host browser |
| `The security token included in the request is invalid` / `Token is expired` | SSO session expired | Rerun `./terraform/tf-docker.sh aws sso login --profile pulse --use-device-code --no-browser` |
| `The config profile (pulse) could not be found` | SSO profile not configured in the mounted `~/.aws/config` | Run `./terraform/tf-docker.sh aws configure sso --profile pulse` (or set `AWS_PROFILE` to an existing profile) |
| `AccessDenied` reading S3 backend / DynamoDB lock | Credentials lack permissions or wrong profile/region | Verify with `./terraform/tf-docker.sh aws sts get-caller-identity`; set `AWS_PROFILE` / `AWS_REGION`; check bucket/key/region in `backend.tf` |
| `Error: No valid credential sources found` | No profile/token/credentials available inside container | Log in via Step 1; check `AWS_CONFIG_DIR`; confirm `~/.aws` was mounted writable |
| `input device is not a TTY` | Interactive command run from a non-interactive shell/CI | Run interactive flows (`aws configure sso`, `sso login`, `apply` approval prompt) in a real terminal, or add `-auto-approve` only when you know the plan |
| PowerShell blocks the script | Execution policy | `powershell -ExecutionPolicy Bypass -File .\terraform\tf-docker.ps1 init` |
| `init` changed `.terraform.lock.hcl` | First Linux-provider resolution added Linux hashes | Expected: keep the updated lock file committed for Docker/Linux users |
| Files under `terraform/.terraform` owned by `root` on Linux | Container runs as root | `sudo chown -R "$USER:$USER" terraform/.terraform terraform/terraform.tfstate* terraform/tfplan` (if any) |
| `Error acquiring the state lock` | A previous run is still active or crashed | Ensure no Terraform/container is running; if certain it is stale, remove `terraform/.terraform.tfstate.lock.info` |
| Provider download is slow / fails | Network/proxy blocking `registry.terraform.io` | Check Docker network/DNS and retry `./terraform/tf-docker.sh init` |
| Terraform warns a newer version exists | Image pins 1.10.5 while newer Terraform is available | Harmless; upgrade the image version + checksums deliberately if you want |

## Cleanup

```bash
# Destroy AWS resources first (if you applied them)
./terraform/tf-docker.sh destroy

# Optional local cleanup
docker image rm pulse-terraform:1.10.5
rm -rf terraform/.terraform terraform/tfplan
# keep terraform/.terraform.lock.hcl; never delete/commit terraform.tfstate* carelessly
```

`~/.aws` stays on your host (it is your AWS CLI configuration). If you created an S3 remote-state bucket, delete it separately after destroy as described in [Part E2 of the walkthrough](00-complete-walkthrough.md#e2-clean-up-everything).

## Related guides

- [Complete walkthrough](00-complete-walkthrough.md) — the full path from local to AWS, with every AWS CLI command
- [AWS Terraform deployment](06-aws-terraform.md) — what Terraform creates, variables, outputs, remote state, troubleshooting
- [Operations, security and cleanup](08-operations-security-cleanup.md) — cost, security and cleanup checklists
- [Documentation index](README.md)
