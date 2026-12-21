# Pulse - developer entry points.
# Targets assume a Unix-like shell (Linux, macOS, WSL or Git Bash on Windows).
# On native Windows PowerShell/cmd, run the underlying commands directly (see README).

SHELL := /bin/sh
BINARY := bin/pulse
VERSION ?= dev
COMPOSE ?= docker compose
TF_DOCKER ?= ./terraform/tf-docker.sh
TF_IMAGE ?= pulse-terraform:1.10.5

.DEFAULT_GOAL := help

.PHONY: help run build test fmt fmt-check vet check docker-build up down logs clean clean-data \
	terraform-build terraform-check terraform-init terraform-plan terraform-apply terraform-destroy

help: ## Show this list of targets
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  \033[36m%-14s\033[0m %s\n", $$1, $$2}' $(MAKEFILE_LIST)

run: ## Run Pulse locally with demo endpoints (CGO + go run)
	CGO_ENABLED=1 PULSE_SEED_DEMO=true go run ./cmd/pulse

build: ## Build the Pulse binary into bin/pulse
	CGO_ENABLED=1 go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(BINARY) ./cmd/pulse

test: ## Run all Go tests
	CGO_ENABLED=1 go test -count=1 ./...

fmt: ## Format Go sources and web/embed.go
	gofmt -w cmd internal web/embed.go

fmt-check: ## Fail if any Go file needs formatting
	@files="$$(gofmt -l cmd internal web/embed.go)"; \
	if [ -n "$$files" ]; then echo "gofmt needed for:"; echo "$$files"; exit 1; fi

vet: ## Run go vet
	CGO_ENABLED=1 go vet ./...

check: fmt-check vet test ## Run format check, vet and tests

docker-build: ## Build the container image locally as pulse:local
	docker build --build-arg VERSION=$(VERSION) -t pulse:local .

up: ## Start Pulse, Prometheus and Grafana with docker compose
	$(COMPOSE) up --build

down: ## Stop the local stack (named volumes are kept)
	$(COMPOSE) down

logs: ## Follow logs from the local stack
	$(COMPOSE) logs -f

terraform-build: ## Build the Terraform-in-Docker runner image (Terraform + AWS CLI + jq)
	docker build -t $(TF_IMAGE) terraform

terraform-check: ## Run terraform init -backend=false, fmt -check and validate in Docker
	$(TF_DOCKER) init -backend=false
	$(TF_DOCKER) fmt -check -recursive
	$(TF_DOCKER) validate

terraform-init: ## Run terraform init in Docker (uses backend.tf/tfvars in terraform/)
	$(TF_DOCKER) init

terraform-plan: ## Run terraform plan in Docker; writes terraform/tfplan
	$(TF_DOCKER) plan -out=tfplan

terraform-apply: ## Apply the saved Terraform plan in Docker
	$(TF_DOCKER) apply tfplan

terraform-destroy: ## Destroy Pulse AWS resources using Terraform in Docker
	$(TF_DOCKER) destroy

clean: ## Remove the local binary (bin/); local data and volumes are kept
	rm -rf bin

clean-data: ## Remove the local dev database directory (data/)
	rm -rf data
