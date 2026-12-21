# syntax=docker/dockerfile:1
# Pulse Terraform runner image: Terraform 1.10.5 + AWS CLI v2 + jq.
# Used by terraform/tf-docker.sh (bash / Git Bash) and terraform/tf-docker.ps1 (PowerShell).
# The image contains only CLI tools; your HCL, state, plans and AWS profile are mounted at runtime.

FROM debian:bookworm-slim

ARG TERRAFORM_VERSION=1.10.5
ARG TARGETARCH=amd64

ENV DEBIAN_FRONTEND=noninteractive \
    TF_IN_AUTOMATION=1

RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl unzip jq \
 && rm -rf /var/lib/apt/lists/*

# AWS CLI v2 — used inside the runner for `aws sso login`, STS checks and S3/DynamoDB backend helpers.
RUN set -eux; \
    case "${TARGETARCH}" in \
      amd64) aws_arch="x86_64" ;; \
      arm64) aws_arch="aarch64" ;; \
      *) echo "unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    curl -fsSL "https://awscli.amazonaws.com/awscli-exe-linux-${aws_arch}.zip" -o /tmp/awscliv2.zip; \
    unzip -q /tmp/awscliv2.zip -d /tmp; \
    /tmp/aws/install; \
    rm -rf /tmp/aws /tmp/awscliv2.zip

# Terraform CLI — SHA-256 pinned for both amd64 and arm64.
RUN set -eux; \
    case "${TARGETARCH}" in \
      amd64) tf_arch="amd64"; tf_sha="0566a24f5332098b15716ebc394be503f4094acba5ba529bf5eb0698ed5e2a90" ;; \
      arm64) tf_arch="arm64"; tf_sha="0ca5d6977c7c46bfa4bbe030030b911e897cf0cb72bff5525fb76c10f1c3409a" ;; \
      *) echo "unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    zip="terraform_${TERRAFORM_VERSION}_linux_${tf_arch}.zip"; \
    curl -fsSL "https://releases.hashicorp.com/terraform/${TERRAFORM_VERSION}/${zip}" -o /tmp/terraform.zip; \
    printf '%s  %s\n' "${tf_sha}" /tmp/terraform.zip | sha256sum -c -; \
    unzip -q /tmp/terraform.zip -d /usr/local/bin; \
    rm -f /tmp/terraform.zip; \
    chmod 0755 /usr/local/bin/terraform; \
    terraform version; \
    aws --version; \
    jq --version

WORKDIR /workspace

ENTRYPOINT ["terraform"]
CMD ["-help"]
