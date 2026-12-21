# ---------------------------------------------------------------------------
# General
# ---------------------------------------------------------------------------

variable "aws_region" {
  description = "AWS region for all regional resources (VPC, ECR, ECS, EFS, ALB, alarms, Jenkins EC2)."
  type        = string
  default     = "us-east-1"

  validation {
    condition     = can(regex("^[a-z]{2}(-[a-z]+)+-[0-9]$", var.aws_region))
    error_message = "aws_region must be an AWS region code such as us-east-1."
  }
}

variable "project_name" {
  description = "Short project slug used in resource names (lowercase letters, digits and hyphens, 2-16 chars, must start and end alphanumeric)."
  type        = string
  default     = "pulse"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{0,14}[a-z0-9]$", var.project_name))
    error_message = "project_name must be 2-16 characters of lowercase letters, digits or hyphens, starting and ending with a letter or digit."
  }
}

variable "environment" {
  description = "Deployment environment slug used in resource names (lowercase letters, digits and hyphens, 2-8 chars)."
  type        = string
  default     = "dev"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{0,6}[a-z0-9]$", var.environment))
    error_message = "environment must be 2-8 characters of lowercase letters, digits or hyphens, starting and ending with a letter or digit (for example dev, staging, prod)."
  }
}

variable "vpc_cidr" {
  description = "CIDR block for the VPC. Subnets are carved out with cidrsubnet(..., 8, ...), so the block must be between /16 and /20 (giving /24 to /28 subnets)."
  type        = string
  default     = "10.0.0.0/16"

  validation {
    condition     = can(cidrhost(var.vpc_cidr, 0)) && can(regex("^[0-9.]+/(1[6-9]|20)$", var.vpc_cidr))
    error_message = "vpc_cidr must be a valid IPv4 CIDR block between /16 and /20, for example 10.0.0.0/16."
  }
}

# ---------------------------------------------------------------------------
# Jenkins build host
# ---------------------------------------------------------------------------

variable "instance_type" {
  description = "EC2 instance type for the private Jenkins build host (runs Go tests, Docker builds and Trivy scans)."
  type        = string
  default     = "t3.medium"

  validation {
    condition     = can(regex("^[a-z0-9]+\\.[a-z0-9]+$", var.instance_type))
    error_message = "instance_type must be an EC2 instance type such as t3.medium."
  }
}

variable "jenkins_volume_size" {
  description = "Size in GiB of the encrypted gp3 root volume for the Jenkins host (Jenkins home, Docker images, Go toolchain, Trivy cache)."
  type        = number
  default     = 30

  validation {
    condition     = var.jenkins_volume_size >= 20 && var.jenkins_volume_size <= 500
    error_message = "jenkins_volume_size must be between 20 and 500 GiB."
  }
}

# ---------------------------------------------------------------------------
# ECS / Fargate service
# ---------------------------------------------------------------------------

variable "ecs_cpu" {
  description = "Fargate task CPU units for the Pulse task (256 = 0.25 vCPU). Must pair with ecs_memory."
  type        = number
  default     = 256
}

variable "ecs_memory" {
  description = "Fargate task memory in MiB for the Pulse task. Must be a valid Fargate combination with ecs_cpu (256 CPU allows 512, 1024 or 2048)."
  type        = number
  default     = 512

  # Cross-variable validation rules require Terraform >= 1.9 (see versions.tf).
  validation {
    condition = (
      (var.ecs_cpu == 256 && contains([512, 1024, 2048], var.ecs_memory)) ||
      (var.ecs_cpu == 512 && contains([1024, 2048, 3072, 4096], var.ecs_memory)) ||
      (var.ecs_cpu == 1024 && var.ecs_memory >= 2048 && var.ecs_memory <= 8192 && var.ecs_memory % 1024 == 0) ||
      (var.ecs_cpu == 2048 && var.ecs_memory >= 4096 && var.ecs_memory <= 16384 && var.ecs_memory % 1024 == 0) ||
      (var.ecs_cpu == 4096 && var.ecs_memory >= 8192 && var.ecs_memory <= 30720 && var.ecs_memory % 1024 == 0) ||
      (var.ecs_cpu == 8192 && var.ecs_memory >= 16384 && var.ecs_memory <= 61440 && var.ecs_memory % 4096 == 0) ||
      (var.ecs_cpu == 16384 && var.ecs_memory >= 32768 && var.ecs_memory <= 122880 && var.ecs_memory % 8192 == 0)
    )
    error_message = "ecs_cpu and ecs_memory must form a valid Fargate combination (for example 256/512, 512/1024-4096, 1024/2048-8192, 2048/4096-16384)."
  }
}

variable "desired_count" {
  description = "Number of running Pulse tasks. Exists for clarity but is validated to exactly 1: SQLite on EFS is single-writer, so more than one task would corrupt the database."
  type        = number
  default     = 1

  validation {
    condition     = var.desired_count == 1
    error_message = "desired_count must be 1. Pulse stores SQLite on EFS, which is single-writer: multiple tasks mounting the same database would corrupt it, and deploys intentionally stop the old task before starting the new one."
  }
}

variable "container_port" {
  description = "TCP port the Pulse container listens on (the image sets PULSE_ADDR=:8080 and its healthcheck targets 8080, so keep 8080 unless the image is changed too)."
  type        = number
  default     = 8080

  validation {
    condition     = var.container_port >= 1 && var.container_port <= 65535
    error_message = "container_port must be a valid TCP port between 1 and 65535."
  }
}

variable "image_tag" {
  description = "Image tag the ECS task definition references at bootstrap (default \"latest\"). ECR tags are immutable and Jenkins deploys commit-SHA tags afterwards. Push one bootstrap image once, or set this to an existing SHA tag."
  type        = string
  default     = "latest"

  validation {
    condition     = can(regex("^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$", var.image_tag))
    error_message = "image_tag must be a valid Docker image tag (letters, digits, '.', '_' or '-', up to 128 characters)."
  }
}

# ---------------------------------------------------------------------------
# Network access
# ---------------------------------------------------------------------------

variable "app_allowed_cidr" {
  description = "IPv4 CIDR blocks allowed to reach the public ALB on HTTP port 80. Default is open to the internet for a demo; restrict it for anything shared."
  type        = list(string)
  default     = ["0.0.0.0/0"]

  validation {
    condition = alltrue([
      for cidr in var.app_allowed_cidr : can(cidrhost(cidr, 0)) && can(regex("^[0-9.]+/[0-9]+$", cidr))
    ])
    error_message = "app_allowed_cidr must be a list of valid IPv4 CIDR blocks, for example [\"203.0.113.0/24\"]."
  }
}

variable "prometheus_allowed_cidr" {
  description = "IPv4 CIDR blocks allowed to scrape /metrics through the ALB (ALB source-IP condition limit: 5 CIDRs). Empty list means nobody: all /metrics requests receive 403 Forbidden."
  type        = list(string)
  default     = []

  validation {
    condition = length(var.prometheus_allowed_cidr) <= 5 && alltrue([
      for cidr in var.prometheus_allowed_cidr : can(cidrhost(cidr, 0)) && can(regex("^[0-9.]+/[0-9]+$", cidr))
    ])
    error_message = "prometheus_allowed_cidr must contain at most 5 valid IPv4 CIDR blocks (ALB source-IP condition limit), for example [\"203.0.113.10/32\"]."
  }
}

# ---------------------------------------------------------------------------
# Observability
# ---------------------------------------------------------------------------

variable "alarm_email" {
  description = "Optional email address subscribed to the SNS topic used by the CloudWatch alarms. Leave empty to create the alarms without notifications (the subscription also requires clicking the AWS confirmation email)."
  type        = string
  default     = ""

  validation {
    condition     = var.alarm_email == "" || can(regex("^[^@\\s]+@[^@\\s]+\\.[^@\\s]+$", var.alarm_email))
    error_message = "alarm_email must be empty or a valid email address."
  }
}

variable "log_retention_days" {
  description = "Retention in days for the /ecs/<project>-<environment> CloudWatch log group."
  type        = number
  default     = 14

  validation {
    condition = contains([
      1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288, 3653
    ], var.log_retention_days)
    error_message = "log_retention_days must be one of the CloudWatch Logs retention values: 1, 3, 5, 7, 14, 30, 60, 90, 120, 150, 180, 365, 400, 545, 731, 1096, 1827, 2192, 2557, 2922, 3288 or 3653."
  }
}
