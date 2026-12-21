# tf-docker.ps1 — run Terraform (and AWS CLI helpers) from the Pulse Terraform Docker image.
#
# Examples (from the project root):
#   .\terraform\tf-docker.ps1 init
#   .\terraform\tf-docker.ps1 plan -out=tfplan
#   .\terraform\tf-docker.ps1 apply tfplan
#   .\terraform\tf-docker.ps1 output -raw app_url
#   .\terraform\tf-docker.ps1 destroy
#   .\terraform\tf-docker.ps1 aws sso login --profile pulse
#   .\terraform\tf-docker.ps1 aws sts get-caller-identity
#   .\terraform\tf-docker.ps1 sh
#
# First use automatically builds `pulse-terraform:1.10.5` from terraform/Dockerfile.
# Mounts terraform\ -> /workspace and %USERPROFILE%\.aws -> /root/.aws.
# Environment forwarded: AWS_PROFILE (default pulse), AWS_REGION (default us-east-1),
# optional AWS credential variables, TF_LOG and TF_VAR_* variables.
#
# Overrides: AWS_CONFIG_DIR, TF_DOCKER_IMAGE, DOCKER.
# If PowerShell blocks the script, run:
#   powershell -ExecutionPolicy Bypass -File .\terraform\tf-docker.ps1 init

$ErrorActionPreference = 'Stop'

$TfArgs = @($args)
$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$image = if ($env:TF_DOCKER_IMAGE) { $env:TF_DOCKER_IMAGE } else { 'pulse-terraform:1.10.5' }
$awsDir = if ($env:AWS_CONFIG_DIR) { $env:AWS_CONFIG_DIR } else { Join-Path $HOME '.aws' }
$docker = if ($env:DOCKER) { $env:DOCKER } else { 'docker' }

if (-not (Get-Command $docker -ErrorAction SilentlyContinue)) {
  Write-Error 'tf-docker: Docker CLI not found. Install Docker Desktop/Engine or set DOCKER.'
  exit 1
}

& $docker info *> $null
if ($LASTEXITCODE -ne 0) {
  Write-Error 'tf-docker: the Docker daemon is not running. Start Docker Desktop / the Docker service and retry.'
  exit 1
}

New-Item -ItemType Directory -Force -Path $awsDir | Out-Null

& $docker image inspect $image *> $null
if ($LASTEXITCODE -ne 0) {
  Write-Host "tf-docker: building runner image $image (Terraform 1.10.5 + AWS CLI v2 + jq) ..."
  & $docker build -t $image $scriptDir
  if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}

if (-not $env:AWS_PROFILE) { $env:AWS_PROFILE = 'pulse' }
if (-not $env:AWS_REGION) { $env:AWS_REGION = 'us-east-1' }
if (-not $env:AWS_DEFAULT_REGION) { $env:AWS_DEFAULT_REGION = $env:AWS_REGION }

# Docker Desktop accepts forward slashes for Windows host paths.
$scriptMount = $scriptDir -replace '\\', '/'
$awsMount = $awsDir -replace '\\', '/'

$runArgs = @('run', '--rm', '-i')
$isTty = $false
try {
  $isTty = (-not [Console]::IsInputRedirected) -and (-not [Console]::IsOutputRedirected)
} catch {
  $isTty = $false
}
if ($isTty) { $runArgs += '-t' }

$runArgs += @(
  '-v', "${scriptMount}:/workspace",
  '-v', "${awsMount}:/root/.aws",
  '-w', '/workspace',
  '-e', 'AWS_PROFILE',
  '-e', 'AWS_REGION',
  '-e', 'AWS_DEFAULT_REGION',
  '-e', 'TF_IN_AUTOMATION=1'
)

foreach ($name in @('AWS_ACCESS_KEY_ID', 'AWS_SECRET_ACCESS_KEY', 'AWS_SESSION_TOKEN', 'AWS_SECURITY_TOKEN', 'TF_LOG')) {
  if (Test-Path "Env:$name") { $runArgs += @('-e', $name) }
}

Get-ChildItem Env: | Where-Object { $_.Name -like 'TF_VAR_*' } | ForEach-Object {
  $runArgs += @('-e', $_.Name)
}

if ($null -eq $TfArgs -or $TfArgs.Count -eq 0) { $TfArgs = @('-help') }

if ($TfArgs[0] -in @('aws', 'sh', 'bash')) {
  $entry = $TfArgs[0]
  $runArgs += @('--entrypoint', $entry, $image)
  if ($TfArgs.Count -gt 1) { $runArgs += $TfArgs[1..($TfArgs.Count - 1)] }
} else {
  $runArgs += $image
  $runArgs += $TfArgs
}

& $docker @runArgs
exit $LASTEXITCODE
