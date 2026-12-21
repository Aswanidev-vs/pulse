#!/usr/bin/env bash
# tf-docker.sh — run Terraform (and AWS CLI helpers) from the Pulse Terraform Docker image.
#
# Usage (from the project root or anywhere):
#   ./terraform/tf-docker.sh init
#   ./terraform/tf-docker.sh plan -out=tfplan
#   ./terraform/tf-docker.sh apply tfplan
#   ./terraform/tf-docker.sh output -raw app_url
#   ./terraform/tf-docker.sh destroy
#   ./terraform/tf-docker.sh aws sso login --profile pulse
#   ./terraform/tf-docker.sh aws sts get-caller-identity
#   ./terraform/tf-docker.sh sh              # shell inside the runner (for debugging)
#
# First use automatically builds the image `pulse-terraform:1.10.5` from terraform/Dockerfile.
# Mounts:
#   <this directory> -> /workspace   (read-write: HCL, state, plans, .terraform provider cache)
#   ~/.aws           -> /root/.aws   (read-write: AWS profile, config and SSO token cache)
# Environment forwarded: AWS_PROFILE (default pulse), AWS_REGION (default us-east-1),
# optional AWS credential variables, TF_LOG and any TF_VAR_* variables.
#
# Useful overrides:
#   AWS_CONFIG_DIR=/path/to/.aws    host AWS directory to mount (default: ~/.aws)
#   TF_DOCKER_IMAGE=custom:tag      runner image name/tag
#   DOCKER=/path/to/docker          Docker CLI binary

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
IMAGE="${TF_DOCKER_IMAGE:-pulse-terraform:1.10.5}"
AWS_DIR="${AWS_CONFIG_DIR:-$HOME/.aws}"
DOCKER="${DOCKER:-docker}"

if ! command -v "$DOCKER" >/dev/null 2>&1; then
  echo "tf-docker: Docker CLI not found. Install Docker Desktop/Engine or set DOCKER=/path/to/docker." >&2
  exit 1
fi

# Git Bash / MSYS / Cygwin: convert mount sources to Windows paths (C:/...) and stop MSYS from
# rewriting container-side paths such as "/workspace" into "C:/Program Files/Git/workspace".
IS_MSYS=false
HOST_SCRIPT_DIR="$SCRIPT_DIR"
HOST_AWS_DIR="$AWS_DIR"
case "$(uname -s 2>/dev/null || true)" in
  MINGW*|MSYS*|CYGWIN*)
    IS_MSYS=true
    if command -v cygpath >/dev/null 2>&1; then
      HOST_SCRIPT_DIR="$(cygpath -m "$SCRIPT_DIR")"
      HOST_AWS_DIR="$(cygpath -m "$AWS_DIR")"
    fi
    ;;
esac

run_docker() {
  if [ "$IS_MSYS" = true ]; then
    MSYS_NO_PATHCONV=1 "$DOCKER" "$@"
  else
    "$DOCKER" "$@"
  fi
}

if ! run_docker info >/dev/null 2>&1; then
  echo "tf-docker: the Docker daemon is not running. Start Docker Desktop / the Docker service and retry." >&2
  exit 1
fi

mkdir -p "$AWS_DIR"

# Recompute after mkdir so a freshly created ~/.aws exists as a Windows path too.
if [ "$IS_MSYS" = true ] && command -v cygpath >/dev/null 2>&1; then
  HOST_AWS_DIR="$(cygpath -m "$AWS_DIR")"
fi

if ! run_docker image inspect "$IMAGE" >/dev/null 2>&1; then
  echo "tf-docker: building runner image $IMAGE (Terraform 1.10.5 + AWS CLI v2 + jq) ..." >&2
  run_docker build -t "$IMAGE" "$HOST_SCRIPT_DIR"
fi

# Defaults match the walkthrough; override them in the environment if your profile/region differ.
export AWS_PROFILE="${AWS_PROFILE:-pulse}"
export AWS_REGION="${AWS_REGION:-us-east-1}"
export AWS_DEFAULT_REGION="${AWS_DEFAULT_REGION:-$AWS_REGION}"

args=(run --rm)
if [ -t 0 ] && [ -t 1 ]; then
  args+=(-it)
fi
args+=(
  -v "${HOST_SCRIPT_DIR}:/workspace"
  -v "${HOST_AWS_DIR}:/root/.aws"
  -w /workspace
  -e AWS_PROFILE
  -e AWS_REGION
  -e AWS_DEFAULT_REGION
  -e TF_IN_AUTOMATION=1
)

# Forward optional environment-provided credentials / logging switch when set.
for name in AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_SECURITY_TOKEN TF_LOG; do
  if [ -n "${!name:-}" ]; then
    args+=(-e "$name")
  fi
done

# Forward any TF_VAR_* variables from the calling shell.
while IFS= read -r name; do
  if [ -n "$name" ]; then
    args+=(-e "$name")
  fi
done < <(compgen -e | grep '^TF_VAR_' || true)

# `aws ...` and `sh`/`bash` run those tools directly; everything else runs `terraform ...`.
if [ "$#" -gt 0 ]; then
  case "$1" in
    aws|sh|bash)
      cmd="$1"
      shift
      if [ "$IS_MSYS" = true ]; then
        exec env MSYS_NO_PATHCONV=1 "$DOCKER" "${args[@]}" --entrypoint "$cmd" "$IMAGE" "$@"
      fi
      exec "$DOCKER" "${args[@]}" --entrypoint "$cmd" "$IMAGE" "$@"
      ;;
  esac
fi

if [ "$IS_MSYS" = true ]; then
  exec env MSYS_NO_PATHCONV=1 "$DOCKER" "${args[@]}" "$IMAGE" "$@"
fi
exec "$DOCKER" "${args[@]}" "$IMAGE" "$@"
