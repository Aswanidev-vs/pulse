# 07 — Jenkins CI/CD pipeline

This guide takes you from an applied Terraform stack (guide 06) to a real deployment through Jenkins: reach the private Jenkins host through SSM port forwarding, unlock Jenkins, create the pipeline job, run the nine-stage `Jenkinsfile`, verify the SHA-tagged image on ECS behind the ALB, and roll back or recover when something fails. Jenkins has **no inbound ports** — there is no Jenkins URL, no SSH key and no public dashboard; everything goes through AWS Systems Manager.

**Conventions.** Commands run from the **project root** (`pulse/`) unless a block says otherwise. Shell blocks are Git Bash / bash style; PowerShell users change `export` and quoting. Replace `<placeholders>` (`<command-id>`, `<account>`, `<sha>`, …) with values from earlier commands. Default names (`pulse-dev`, `pulse`) assume `project_name = "pulse"`, `environment = "dev"`.

## Verification status (read before you start)

| What | Status in this repository |
| --- | --- |
| Jenkinsfile on a live Jenkins | **Not run on a live Jenkins.** No AWS account was used during development, so the Jenkins host from Terraform was never provisioned live. |
| Jenkinsfile offline verification | Groovy **4.0.33** parsed the pipeline cleanly; every `sh` block passed `bash -n`; the task-definition transformation and the deploy/verification logic were exercised with real **jq 1.7.1** and a **mocked `aws` CLI**. |
| Image build and scan | The Docker image was built and tested locally, and `aquasec/trivy:0.77.0` scanned the final image with **0 HIGH/CRITICAL** findings (Go 1.27.5 stdlib, Debian 12.15 runtime). The scan step has not been executed inside the Jenkins EC2 host. |
| Terraform (Jenkins host + IAM) | Validated offline with Terraform 1.10.5; **not applied** to AWS. See [AWS Terraform deployment](06-aws-terraform.md). |

The commands and expected outputs below are written from `Jenkinsfile`, `terraform/modules/jenkins/*` and `terraform/outputs.tf`. Treat console wording as expectations, not recorded transcripts.

## How the pipeline fits together

```text
Git commit ──(checkout scm)──▶ Jenkins on EC2 (private subnet, SSM port-forward only)
   │  gofmt → go test → go vet → docker build (VERSION=<sha>) → Trivy scan
   │  → docker push  <account>.dkr.ecr.<region>.amazonaws.com/pulse-dev:<40-char-sha>   (immutable)
   │  → describe latest task definition → jq swaps container image → register new revision
   └─▶ aws ecs update-service --task-definition <new ARN> → wait services-stable (≤ 15 min)
       → describe-services assertions → optional curl $APP_URL/healthz
```

| Design choice | Why it matters in practice |
| --- | --- |
| **No AWS credentials stored in Jenkins** | The `aws` CLI uses the EC2 instance profile (`pulse-dev-jenkins`, via IMDSv2). Nothing to rotate, nothing in Jenkins Credentials. |
| **Immutable SHA tags** | One ECR tag per commit (`:<40-char GIT_SHA>`). The pipeline **never pushes `latest`**; every deployed image is traceable to a commit. |
| **Task definition lives in AWS** | The pipeline reads the latest revision of family `pulse-dev`, replaces only the container image with `jq`, and registers the next revision. EFS mount, environment, logs, health check, CPU/memory and IAM roles carry over from the Terraform-managed definition. |
| **Single-task rollout** | `deployment_minimum_healthy_percent = 0`, `deployment_maximum_percent = 100`: the old task stops before the new one starts (SQLite single writer). Expect a short gap during every deploy. |
| **No overlapping builds** | `disableConcurrentBuilds()` prevents two deploys racing each other; the whole pipeline times out at 45 minutes and the wait step at 15 minutes. |
| **Manual builds only** | The host has no inbound rules, so GitHub webhooks cannot reach it. Builds are started in the Jenkins UI (polling can be added — see [Triggers and customization](#triggers-and-customization)). |

## Prerequisites

- [AWS Terraform deployment](06-aws-terraform.md) completed: `terraform apply` succeeded and the outputs (`jenkins_instance_id`, `ecr_repository_name`, `ecs_cluster_name`, `ecs_service_name`, `task_definition_family`, `container_name`, `app_url`) are available.
- **A few minutes after the apply** for EC2 cloud-init to finish installing Docker, Go 1.27.5, gcc, Java 21, AWS CLI v2, jq and Jenkins. Cloud-init takes a few minutes; the instance launches while the rest of the stack is still being created, so it is often ready once `terraform apply` returns.
- On your machine: **AWS CLI v2**, the **Session Manager plugin** (`session-manager-plugin` on `PATH`), and credentials allowed to call `ssm:StartSession`, `ssm:SendCommand` and `ssm:GetCommandInvocation` (for the optional password helper).
- The project pushed to a **Git repository Jenkins can clone** (for example a GitHub repository or fork, with `Jenkinsfile` at the repository root). A public repository needs no credentials and is reachable from the private Jenkins host through the NAT Gateway. A **private** repository needs a credential you add yourself in Jenkins (none is pre-provisioned) and the Git plugin.

## Step 1 — Open Jenkins through SSM port forwarding

From the project root, print and run the Terraform-generated helper command:

```bash
terraform -chdir=terraform output -raw jenkins_port_forward_command
# Example output (run it):
# aws ssm start-session --target i-0123456789abcdef0 --document-name AWS-StartPortForwardingSession \
#   --parameters '{"portNumber":["8080"],"localPortNumber":["8080"]}' --region us-east-1
```

Expected output in that terminal:

```text
Starting session with SessionId: pulse-admin-0123456789abcdef0
Port 8080 opened for sessionId pulse-admin-0123456789abcdef0.
```

Keep this terminal **open** while you use Jenkins, then browse to <http://127.0.0.1:8080>. Port 8080 exists only inside the private subnet; SSM tunnels your local port to it. If local port 8080 is already in use, change `"localPortNumber":["8080"]` to `"8081"` and open <http://127.0.0.1:8081> instead. If the command fails with a message about the Session Manager plugin, install it from the AWS Session Manager documentation and reopen the terminal. If the session starts but the browser never responds, cloud-init may still be installing Jenkins — see [Troubleshooting](#troubleshooting).

## Step 2 — Get the initial admin password

Jenkins generates a one-time password in `/var/lib/jenkins/secrets/initialAdminPassword`. Pick either method:

**Option 1 — SSM `send-command` (the helper output).** From the project root:

```bash
terraform -chdir=terraform output -raw jenkins_initial_password_command
# Run the printed command; it prints a command ID (for example 1a2b3c4d-5e6f-7890-abcd-ef1234567890)

export INSTANCE_ID="$(terraform -chdir=terraform output -raw jenkins_instance_id)"
aws ssm get-command-invocation --region us-east-1 --command-id <command-id> \
  --instance-id "$INSTANCE_ID" --query StandardOutputContent --output text
```

Wait a few seconds between sending and reading. If the read returns `InvocationDoesNotExist`, the agent has not picked up the command yet — wait and retry. Expected output: a 32-character hexadecimal string.

**Option 2 — interactive SSM session.**

```bash
terraform -chdir=terraform output -raw jenkins_ssm_session_command
# Run the printed command (aws ssm start-session --target i-... --region us-east-1), then inside the session:
sudo cat /var/lib/jenkins/secrets/initialAdminPassword
exit
```

Interactive SSM sessions run as `ssm-user`, hence `sudo`. `aws ssm send-command` runs as root, so its `cat` needs no `sudo`. On Windows Git Bash, if a path inside an SSM parameter gets rewritten (`MSYS_NO_PATHCONV=1` is the workaround), or run that one command in PowerShell/cmd instead.

## Step 3 — Complete the Jenkins setup wizard

In the browser at <http://127.0.0.1:8080>:

1. Paste the initial admin password and click **Unlock**.
2. Choose **Install suggested plugins** (this installs the Git plugin the pipeline job needs, plus the standard Pipeline plugins). Installation takes a few minutes through the NAT Gateway.
3. Create the first **admin user** (username and password of your choice). Nothing in AWS stores this account — remember it; it exists only in Jenkins' own files on the EC2 root volume.
4. **Instance Configuration**: accept the suggested Jenkins URL (`http://127.0.0.1:8080/` is fine; Jenkins is only used through port forwarding) and click **Save and Finish**.
5. Click **Start using Jenkins**.

If Jenkins restarts after plugin installation, the port-forward session stays up; reload the page after 30–60 seconds.

## Step 4 — Sanity-check the build host (optional, recommended)

In a second interactive SSM session (`terraform -chdir=terraform output -raw jenkins_ssm_session_command`):

```bash
tail -n 15 /var/log/cloud-init-output.log              # last smoke checks from user data
docker --version && go version && java -version && jq --version
gcc --version | head -n 1
aws --version && aws sts get-caller-identity --query Arn --output text
sudo -u jenkins docker info >/dev/null && echo "jenkins can use docker"
systemctl is-active docker jenkins amazon-ssm-agent
```

Expected: Docker installed; `go version go1.27.5 linux/amd64`; Corretto Java 21; jq; gcc; AWS CLI v2; identity `arn:aws:sts::<account>:assumed-role/pulse-dev-jenkins/i-…`; `jenkins can use docker`; and `active` three times. If a tool is missing, cloud-init is probably still running — re-check `cloud-init-output.log`.

**What the user data installs** (so you know what you are running): Amazon Linux 2023 from the public SSM parameter `/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64`; `docker git jq unzip tar gzip gcc make glibc-devel java-21-amazon-corretto-headless`; **AWS CLI v2** from `awscli.amazonaws.com`; **Go 1.27.5** from the official Go download host `https://dl.google.com/go/go1.27.5.linux-amd64.tar.gz` with its **SHA-256 verified** against a hash pinned in `terraform/modules/jenkins/main.tf`; **Jenkins** from the official stable RPM repository (`https://pkg.jenkins.io/rpm-stable/jenkins.repo`, signing key `https://pkg.jenkins.io/rpm-stable/jenkins.io-2026.key`); adds the `jenkins` user to the `docker` group; writes a systemd override setting `PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin` and `JAVA_HOME` (the Jenkinsfile also sets `PATH` explicitly); enables and restarts `docker`, `jenkins` and `amazon-ssm-agent`. The host has 30 GB encrypted gp3, IMDSv2 required, and no inbound security group rules.

## Step 5 — Create the Pipeline job

1. Jenkins dashboard → **New Item** → name it for example `pulse-deploy` → select **Pipeline** → **OK**.
2. **General**: add a short description if you like. Leave triggers disabled — webhooks cannot reach this host, and builds are started manually.
3. **Pipeline** section:
   - **Definition**: `Pipeline script from SCM`
   - **SCM**: `Git`
   - **Repository URL**: your repository's HTTPS URL, for example `https://github.com/<you>/pulse.git`
   - **Credentials**: leave empty for a public repository (for a private repository, add a credential under *Manage Jenkins → Credentials* first)
   - **Branches to build**: `*/main` (use whichever branch contains your `Jenkinsfile`)
   - **Script Path**: `Jenkinsfile`
   - Leave both `Lightweight checkout` and the default checkout behaviour as they are — the pipeline has `skipDefaultCheckout(true)` and runs an explicit `checkout scm` in its first stage.
4. Click **Save**.

## Step 6 — Run the first build and set the parameters

Declarative pipeline parameters appear only after Jenkins has read the `Jenkinsfile` once. So the very first run is **Build Now**, using the defaults (with an empty `APP_URL`, which skips the end-to-end curl).

1. In the job, click **Build Now** and open **Console Output** (#1) to follow the stages.
2. Let it finish. Expected on success: all nine stages green, the console ends with the post summary and `Finished: SUCCESS`.
3. After the first run, the job shows **Build with Parameters**. Set `APP_URL` to your ALB URL so later builds include the end-to-end health check, then click **Build**:

   ```bash
   terraform -chdir=terraform output -raw app_url   # http://pulse-dev-alb-<id>.<region>.elb.amazonaws.com
   ```

| Parameter | Default | What to pass |
| --- | --- | --- |
| `AWS_REGION` | `us-east-1` | Your `aws_region`. |
| `ECR_REPOSITORY` | `pulse-dev` | `terraform output ecr_repository_name`. |
| `ECS_CLUSTER` | `pulse-dev` | `terraform output ecs_cluster_name`. |
| `ECS_SERVICE` | `pulse-dev` | `terraform output ecs_service_name`. |
| `TASK_DEFINITION_FAMILY` | `pulse-dev` | `terraform output task_definition_family`. |
| `CONTAINER_NAME` | `pulse` | `terraform output container_name`. |
| `APP_URL` | *(empty)* | `terraform output app_url` — optional; enables the final `/healthz` check. |

The defaults match the default Terraform names; only change them if you renamed `project_name`/`environment` or use a different region. The first build is the slowest: it pulls `golang:1.27.5-bookworm`, `debian:bookworm-slim` and `aquasec/trivy:0.77.0`, downloads the Go module cache and the Trivy vulnerability database.

## Step 7 — Understand the nine stages

**Pipeline options and environment:** `agent any`; `timestamps()`, `disableConcurrentBuilds()`, `skipDefaultCheckout(true)`, `buildDiscarder(logRotator(numToKeepStr: '20'))`, `timeout(time: 45, unit: 'MINUTES')`; environment `PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin`, `CGO_ENABLED=1`, `TRIVY_IMAGE=aquasec/trivy:0.77.0`.

| # | Stage | What it runs | Expected console | Typical failure → fix |
| --- | --- | --- | --- | --- |
| 1 | **Checkout** | `checkout scm`; sets `GIT_SHA` (`git rev-parse HEAD`), `SHORT_SHA` (first 8 chars), `PULSE_LOCAL_IMAGE=pulse-ci:<GIT_SHA>`; resets `IMAGE_URI` and `TASK_DEF_ARN` to empty. | `Commit <40-char-sha> will be built as pulse-ci:<sha>` | Cannot clone repository → check URL, branch, repository visibility, or add a Git credential. |
| 2 | **Format check** | `gofmt -l cmd internal web/embed.go`; fails if the list is non-empty. | `gofmt: clean` | A Go file needs formatting → run `gofmt -w cmd internal web/embed.go` (or `make fmt`), commit, push. |
| 3 | **Go tests** | `CGO_ENABLED=1 go test -count=1 ./...` on the host (Go 1.27.5 + gcc from user data). | `ok pulse/internal/...` lines, then stage success | Failing test → reproduce locally with the same command. |
| 4 | **Static analysis** | `CGO_ENABLED=1 go vet ./...`. | No output = success | Vet finding → fix locally, run `make vet`. |
| 5 | **Build image** | `docker build --build-arg VERSION="$GIT_SHA" -t "$PULSE_LOCAL_IMAGE" .`, then `docker image inspect` to print the image ID and size. | `Image ID sha256:... size ... bytes` | Docker daemon or permission problem → see [Troubleshooting](#troubleshooting). |
| 6 | **Vulnerability scan** | `docker run --rm -v /var/run/docker.sock:/var/run/docker.sock:ro -v pulse-trivy-cache:/root/.cache/trivy aquasec/trivy:0.77.0 image --exit-code 1 --ignore-unfixed --no-progress --scanners vuln --severity HIGH,CRITICAL "$PULSE_LOCAL_IMAGE"` | Trivy table with 0 HIGH/CRITICAL findings | Fixable HIGH/CRITICAL finding → update base images/dependencies and commit again; download error → network/NAT. |
| 7 | **Push to ECR** | Reads account ID from `aws sts get-caller-identity`, derives `ECR_REGISTRY=<account>.dkr.ecr.<region>.amazonaws.com`, checks the repository with `describe-repositories`, logs Docker in with `aws ecr get-login-password`, tags and pushes **only** `$ECR_REGISTRY/$ECR_REPOSITORY:$GIT_SHA`, writes `ECR_REGISTRY` and `IMAGE_URI` to `.pulse-deploy.env`. | `Pushed immutable image <account>.dkr.ecr.<region>.amazonaws.com/pulse-dev:<sha>` | `AccessDenied` → parameter/repo mismatch; `tag ... already exists` → commit was already pushed (see Step 10C). |
| 8 | **Register task definition** | `aws ecs describe-task-definition --task-definition "$TASK_DEFINITION_FAMILY" --query taskDefinition > taskdef.current.json`; `jq` replaces the image on the container named `$CONTAINER_NAME` and deletes `taskDefinitionArn`, `revision`, `status`, `requiresAttributes`, `compatibilities`, `registeredAt`, `registeredBy`, `deregisteredAt`; asserts the new image is present and all read-only fields are gone; prints a family/containers/volumes summary; calls `aws ecs register-task-definition --cli-input-json file://taskdef.next.json`; checks the returned ARN starts with `arn:aws:ecs:`; appends `TASK_DEF_ARN` to `.pulse-deploy.env`. | JSON summary (`family`, `containers`, `volumes`) and `Registered arn:aws:ecs:<region>:<account>:task-definition/pulse-dev:<n>` | Wrong `TASK_DEFINITION_FAMILY`/`CONTAINER_NAME` → container image assertion fails; AccessDenied → role mismatch. |
| 9 | **Deploy to ECS** | `aws ecs update-service --task-definition "$TASK_DEF_ARN"` (prints a JSON summary); inside a 15-minute timeout `aws ecs wait services-stable`; then `aws ecs describe-services` and `jq` assertions: `status == ACTIVE`, `desired == running > 0`, `deploymentCount == 1`, `taskDefinition == <new ARN>`, `rolloutState == COMPLETED`; if `APP_URL` is non-empty, `curl -fsS --retry 10 --retry-delay 6 --retry-all-errors --max-time 5 "$BASE_URL/healthz"` (trailing slash trimmed). | `ECS reports the service is stable`, the service JSON, `Deployment verified: <ARN> is running`, and the `{"status":"ok","version":"<sha>",...}` JSON when `APP_URL` is set | Timeout, rollback, or failed assertion → check ECS events, stopped-task reason, CloudWatch logs and target health. |

**Post block (`always`).** Whatever happens, the pipeline prints the build summary from `.pulse-deploy.env` (if it exists), removes the local image `pulse-ci:<sha>` (`docker image rm`), logs Docker out of the ECR registry (`docker logout`), prints the commit and ends with `Pipeline finished with SUCCESS` (or `FAILURE`). The Trivy cache volume `pulse-trivy-cache` is kept between builds so the vulnerability database is not re-downloaded every time. Old ECR images are bounded by the repository lifecycle policy (at most 30 images, untagged images expire after 14 days).

**Why the deploy stage is stricter than `wait services-stable`.** When the ECS circuit breaker rolls a failed deployment back, the service can become *stable again on the previous revision* — `aws ecs wait services-stable` would return successfully. The explicit `jq` assertion that the service points at the **new** task definition ARN with a single `COMPLETED` deployment is what makes the build fail in that case.

## Step 8 — Verify the deployment end-to-end

After a successful build, from the project root:

```bash
export APP_URL="$(terraform -chdir=terraform output -raw app_url)"
export APP_VERSION="$(curl -s "$APP_URL/healthz")"; echo "$APP_VERSION"       # version == the commit SHA from stage 1
curl -i -s "$APP_URL/metrics" | head -n 1                                     # HTTP/1.1 403 Forbidden unless allowlisted
aws ecs describe-services --cluster pulse-dev --services pulse-dev --region us-east-1 \
  --query 'services[0].{status:status,desired:desiredCount,running:runningCount,pending:pendingCount,deploymentCount:length(deployments),rolloutState:deployments[0].rolloutState,taskDefinition:taskDefinition}' --output json
aws ecs describe-task-definition --task-definition pulse-dev --region us-east-1 \
  --query 'taskDefinition.{family:family,revision:revision,image:containerDefinitions[0].image,volumes:volumes[].name}' --output json
aws ecr describe-images --repository-name pulse-dev --region us-east-1 \
  --query 'reverse(sort_by(imageDetails,&imagePushedAt))[:5].{tags:imageTags,pushed:imagePushedAt}' --output table
aws logs tail /ecs/pulse-dev --since 10m --region us-east-1
```

| Check | Expected |
| --- | --- |
| `/healthz` `version` | Exactly the 40-character `git rev-parse HEAD` of the built commit (`pulse-ci:<sha>` → ECR `:<sha>` → `/healthz`). |
| ECR image | New tag `<40-char-sha>` in repository `pulse-dev`; **no** `latest` tag created by the pipeline. |
| Task definition | Family `pulse-dev`, revision higher than the Terraform bootstrap revision, image ending `:pulse-dev:<sha>`, volume `pulse-data` still present, `cpu 256` / `memory 512` and the same env/EFS/log setup. |
| ECS service | `status: ACTIVE`, `desired: 1`, `running: 1`, `pending: 0`, one deployment, `rolloutState: COMPLETED`, `taskDefinition` = the new ARN. |
| Dashboard | `$APP_URL` loads the Pulse dashboard; add an endpoint and watch checks arrive. |
| Logs | Structured JSON lines in `/ecs/pulse-dev`; the `starting pulse` line carries the same `"version":"<sha>"` on startup. |

## Step 9 — Ship a change through the pipeline

1. Make a small, visible change (for example text in `web/index.html`, or any Go change). If you touched Go files, run `gofmt -w cmd internal web/embed.go`; optionally run `CGO_ENABLED=1 go test -count=1 ./...` locally first.
2. Commit and push to the branch Jenkins builds (`git add -A && git commit -m "..." && git push`).
3. In Jenkins, open the job → **Build with Parameters** (keep `APP_URL` set) → **Build**.
4. Expected: a new `GIT_SHA`, a new ECR tag (the old one stays), a new task definition revision, a single-task rollout (old task stops, new task starts and passes health checks — a brief gap in availability is expected), and `/healthz` now reporting the new SHA. Run the Step 8 checks again.

**Rolling out Terraform task-definition changes.** If you changed `ecs_cpu`, `ecs_memory`, environment variables, `image_tag` or other task-definition inputs and ran `terraform apply` (see [AWS Terraform deployment](06-aws-terraform.md), Step 11), Terraform registered a new revision but the service ignored it. The next pipeline run picks it up automatically, because stage 8 reads the **latest** revision of the family and registers the next one from it with the new image.

## Step 10 — Rollback and failure recovery

**A. Roll the service back to a previous task definition revision.** Old revisions stay registered. From the project root:

```bash
aws ecs list-task-definitions --family-prefix pulse-dev --status ACTIVE --region us-east-1 --sort DESC
aws ecs describe-task-definition --task-definition pulse-dev:<previous-revision> --region us-east-1 \
  --query 'taskDefinition.{arn:taskDefinitionArn,image:containerDefinitions[0].image,revision:revision}' --output json
aws ecs update-service --cluster pulse-dev --service pulse-dev \
  --task-definition arn:aws:ecs:us-east-1:<account>:task-definition/pulse-dev:<previous-revision> --region us-east-1
aws ecs wait services-stable --cluster pulse-dev --services pulse-dev --region us-east-1
curl -s "$APP_URL/healthz"
```

Terraform will not undo this: the ECS service uses `lifecycle { ignore_changes = [task_definition] }`. ECR keeps at most 30 images, so roll back to a recent revision whose image has not expired. The next pipeline run starts from the latest registered revision and deploys the new commit's image.

**B. Revert in Git and let the pipeline deploy the fix.**

```bash
git revert <bad-sha>        # or make a new fix commit
git push
```

Then run **Build with Parameters** in Jenkins. The revert is a new commit with a new SHA, so it gets a new ECR tag and a new revision — the cleanest rollback path.

**C. The build pushed the image but failed before or during deploy.** Re-running the *identical commit* fails in **Push to ECR** with an immutable-tag error (`tag ... already exists`). Two options:

- **Push a new commit** (even an empty commit or a revert) and run the pipeline — recommended, keeps every step reproducible.
- **Deploy the revision the failed run already registered** manually, if stage 8 completed and only stage 9 failed:

```bash
aws ecs describe-task-definition --task-definition pulse-dev --region us-east-1 \
  --query 'taskDefinition.{arn:taskDefinitionArn,revision:revision,image:containerDefinitions[0].image}' --output json
aws ecs update-service --cluster pulse-dev --service pulse-dev --task-definition <task-definition-arn> --region us-east-1
aws ecs wait services-stable --cluster pulse-dev --services pulse-dev --region us-east-1
```

If the failure happened inside **Push to ECR** before anything was pushed, fix the cause and re-run the same commit — the tag does not exist yet.

## IAM and security model

Jenkins assumes the EC2 instance role `pulse-dev-jenkins` (instance profile `pulse-dev-jenkins`) through IMDSv2; the role has the managed policy `AmazonSSMManagedInstanceCore` plus one inline policy, `pulse-dev-jenkins-deploy`:

| Statement | Actions | Resource | Condition |
| --- | --- | --- | --- |
| `EcrLogin` | `ecr:GetAuthorizationToken` | `*` (not restrictable) | — |
| `EcrRepositoryPushPull` | `ecr:BatchCheckLayerAvailability`, `BatchGetImage`, `GetDownloadUrlForLayer`, `DescribeImages`, `DescribeRepositories`, `InitiateLayerUpload`, `UploadLayerPart`, `CompleteLayerUpload`, `PutImage` | ARN of repository `pulse-dev` only | — |
| `EcsTaskDefinition` | `ecs:DescribeTaskDefinition`, `ecs:RegisterTaskDefinition` | `*` (registering creates a new revision ARN each run) | — |
| `EcsServiceDeploy` | `ecs:DescribeServices`, `ecs:UpdateService` | ARN of service `pulse-dev/pulse-dev` only | — |
| `PassEcsTaskRoles` | `iam:PassRole` | `pulse-dev-ecs-execution` and `pulse-dev-ecs-task` role ARNs only | `StringEquals` `iam:PassedToService = ecs-tasks.amazonaws.com` |

- **No secrets in Jenkins or the Jenkinsfile.** No AWS keys exist on the host or in Jenkins Credentials; the AWS CLI authenticates with short-lived role credentials from IMDSv2. If you add a private Git credential, that is the only credential Jenkins stores.
- **No inbound network path.** The host lives in a private subnet (`associate_public_ip_address = false`), its security group has **no ingress rules**, and there is no SSH key pair. Outbound traffic through the single NAT Gateway reaches GitHub, Docker Hub (builder/runtime base images and `aquasec/trivy:0.77.0`), the Go module proxy, the Trivy vulnerability database, and AWS APIs (ECR, ECS, STS, Logs, SSM).
- **Least privilege by scope.** The deploy policy cannot push to other repositories, update other ECS services, or pass any role other than the two Pulse task roles to ECS. The task role itself still has no permissions.
- **Host hardening.** IMDSv2 required (hop limit 1), encrypted 30 GB gp3 root volume, AMI resolved from the public AL2023 SSM parameter, Docker socket access granted to the `jenkins` group (needed for builds and Trivy).

## Triggers and customization

- **Automatic builds without webhooks:** add a polling trigger to the `Jenkinsfile`, for example inside `pipeline { ... }`:

  ```groovy
  triggers { pollSCM('H/5 * * * *') }
  ```

  Jenkins polls your Git repository outbound through the NAT Gateway every few minutes and starts a build when the branch changes. A Multibranch Pipeline with periodic repository scanning is the other option. GitHub webhooks require an endpoint GitHub can reach, which this private host does not have.
- **Renamed project/environment:** update `ECR_REPOSITORY`, `ECS_CLUSTER`, `ECS_SERVICE`, `TASK_DEFINITION_FAMILY` (and `CONTAINER_NAME` if you changed it in Terraform) when clicking **Build with Parameters**, or edit the parameter defaults in `Jenkinsfile`.
- **Other tunables:** `TRIVY_IMAGE` (Trivy version), the 45-minute build timeout, the 15-minute wait timeout, image retention (`numToKeepStr: '20'`), and the Go/CGO build flags all live in `Jenkinsfile`. Changes to the pipeline itself deploy with the next commit — no Terraform apply needed.

## Troubleshooting

| Symptom | Likely cause | Fix |
| --- | --- | --- |
| `SessionManagerPlugin is not found` / plugin error | Session Manager plugin missing or not on `PATH` | Install the AWS Session Manager plugin, open a new terminal, retry. |
| Port-forward hangs or `TargetNotConnected` | Cloud-init still running, SSM agent not yet online, or instance has no egress to SSM | Wait a few minutes; check the instance is `Online` under Systems Manager; test the NAT Gateway. Run commands via SSM once online and inspect `/var/log/cloud-init-output.log`. |
| SSM `AccessDenied` when starting a session | Your operator credentials lack `ssm:StartSession`, wrong profile/region, or the instance profile lost `AmazonSSMManagedInstanceCore` | Check `aws sts get-caller-identity`, your `AWS_PROFILE`/region, and the instance profile `pulse-dev-jenkins`. |
| `get-command-invocation` returns `InvocationDoesNotExist` | Command not delivered yet (agent busy, instance offline) | Wait a few seconds and retry; confirm the command ID and instance ID. |
| Initial password file missing (`No such file or directory`) | Jenkins RPM not finished installing/starting | Wait; in an SSM session check `systemctl status jenkins` and `/var/log/cloud-init-output.log`. Path is `/var/lib/jenkins/secrets/initialAdminPassword`. |
| Setup wizard plugin installation fails or stalls | Slow or interrupted egress via NAT | Retry from the wizard, or continue and install the Git plugin (plus Pipeline plugins) from *Manage Jenkins → Plugins*. |
| `permission denied while trying to connect to the Docker daemon socket` | `jenkins` user is not in the `docker` group, or Jenkins was not restarted after the group change | In an SSM session: `id jenkins`, `sudo usermod -aG docker jenkins`, `sudo systemctl restart jenkins`, rebuild. (User data already does this; a restart is enough if you changed groups manually.) |
| `go: command not found` or `gcc: command not found` | Cloud-init still running or failed | Inspect `tail -n 50 /var/log/cloud-init-output.log`; wait for completion or fix the failing step and re-run the build. |
| Trivy cannot pull `aquasec/trivy:0.77.0` or fails downloading its database | No egress via NAT, Docker Hub rate limit, transient network failure | Retry the build; pre-pull with `docker pull aquasec/trivy:0.77.0` in an SSM session; the database is cached in volume `pulse-trivy-cache`. |
| Build fails in **Vulnerability scan** with HIGH/CRITICAL findings | Fixable vulnerabilities in the base images or Go dependencies | Update the base images / Go modules / Go version and push a new commit; reproduce locally with the same `docker run … trivy image …` command. |
| **Push to ECR** fails: `tag ... already exists` | The commit's immutable image tag was already pushed by an earlier run | Push a new commit, or deploy the already-registered revision manually (Step 10C). |
| `AccessDenied` on ECR or ECS | Parameter names don't match Terraform (`pulse-dev`, service `pulse-dev`, `pulse`), wrong region, or the host is not using the `pulse-dev-jenkins` role | Verify the parameters against the Terraform outputs; in an SSM session run `aws sts get-caller-identity` (must be `assumed-role/pulse-dev-jenkins/...`). |
| Deploy stage times out (15 min), `services-stable` never returns, or "did not converge" | New task cannot start or fails `/healthz`; the circuit breaker rolled back to the old revision; service settings mismatch | `aws ecs describe-services --cluster pulse-dev --services pulse-dev --region us-east-1 --query 'services[0].events[:10]'`; check stopped-task reason in ECS; `aws logs tail /ecs/pulse-dev --since 15m --region us-east-1`; check target health, image presence and EFS. Fix and push a new commit. |
| ECS is stable but the final `curl` / health check step fails | `APP_URL` is wrong, or `app_allowed_cidr` does not allow the Jenkins egress IP (the NAT Elastic IP), so the ALB blocks or drops the request | Test `curl -s "$APP_URL/healthz"` from your own machine; correct `APP_URL`; if you narrowed `app_allowed_cidr`, allow the NAT EIP or leave `APP_URL` empty during builds. |
| Post summary on an early failure shows ECR/ECS values from an older build | `.pulse-deploy.env` from a previous build is still in the reused workspace because this build failed before **Push to ECR** overwrote it | Cosmetic only — trust the stage logs for this build; reset the workspace (*Manage Jenkins → Workspaces*) if you want a clean directory. |
| Disk full on the Jenkins host during builds | 30 GB gp3 fills with images, BuildKit cache and Go caches | In an SSM session: `docker image prune -af`, `docker builder prune -f`, check `df -h`; raise `jenkins_volume_size` in Terraform if it keeps happening. |

## Checkpoint

- [ ] `terraform output -raw jenkins_port_forward_command` connects and <http://127.0.0.1:8080> shows Jenkins.
- [ ] Setup wizard complete; admin user created; suggested plugins (including Git) installed.
- [ ] Pipeline job `pulse-deploy` is configured as *Pipeline script from SCM* with `Jenkinsfile` at the repo root.
- [ ] A build completes all nine stages with `Finished: SUCCESS`.
- [ ] ECR holds `pulse-dev:<40-char-sha>` and no `latest` tag was pushed by the pipeline.
- [ ] A new task definition revision `pulse-dev:<n>` runs on ECS (`running: 1`, `rolloutState: COMPLETED`) and `GET /healthz` returns the same SHA as the build.
- [ ] You can roll back with `aws ecs update-service --task-definition <previous-arn>` or a Git revert, and you understand the immutable-tag recovery path.

## Limitations and next steps

- **Not included:** GitHub webhook triggers (no inbound endpoint), Jenkins high availability or backup (single EC2; Jenkins state lives on the encrypted root volume and is lost if the instance is replaced), blue/green or zero-downtime deploys (single-task SQLite design), image signing/SBOM attestation beyond Trivy and ECR scan-on-push, and storing secrets in Jenkins Credentials.
- **Sensible next steps:** enable SCM polling or a Multibranch Pipeline; move SQLite to PostgreSQL to allow `desired_count > 1` and rolling deploys; add manual approval or a staging environment; publish Trivy JSON results as a build artifact.

## Related guides

- [AWS Terraform deployment](06-aws-terraform.md) — the infrastructure this pipeline deploys to, SSM access details and destroy.
- [Operations, security and cleanup](08-operations-security-cleanup.md) — logs, alarms, backups, security review and cleanup.
- [Prometheus and Grafana](05-prometheus-grafana.md) — observing the deployed service privately.
- [Documentation index](README.md) · [Complete walkthrough](00-complete-walkthrough.md) · [README](../README.md)
