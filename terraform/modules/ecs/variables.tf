variable "project_name" {
  description = "Project slug used in resource names and tags."
  type        = string
}

variable "environment" {
  description = "Environment slug used in resource names and tags."
  type        = string
}

variable "aws_region" {
  description = "AWS region, passed to the awslogs driver."
  type        = string
}

variable "vpc_id" {
  description = "VPC ID hosting the ALB, ECS tasks and EFS mount targets."
  type        = string
}

variable "public_subnet_ids" {
  description = "Public subnet IDs for the internet-facing ALB (two AZs)."
  type        = list(string)
}

variable "private_subnet_ids" {
  description = "Private subnet IDs for ECS tasks and EFS mount targets (two AZs)."
  type        = list(string)
}

variable "container_port" {
  description = "TCP port Pulse listens on inside the container (also used by the ALB target group and security groups)."
  type        = number
  default     = 8080
}

variable "image_tag" {
  description = "Image tag used at bootstrap. Jenkins later registers task definitions with commit-SHA tags."
  type        = string
  default     = "latest"
}

variable "ecr_repository_url" {
  description = "ECR repository URI (registry/repository) for the Pulse image."
  type        = string
}

variable "ecr_repository_arn" {
  description = "ECR repository ARN, used to scope the execution role pull permissions."
  type        = string
}

variable "ecs_cpu" {
  description = "Fargate task CPU units."
  type        = number
  default     = 256
}

variable "ecs_memory" {
  description = "Fargate task memory in MiB."
  type        = number
  default     = 512
}

variable "desired_count" {
  description = "Running task count. Validated to 1: SQLite on EFS is single-writer."
  type        = number
  default     = 1

  validation {
    condition     = var.desired_count == 1
    error_message = "desired_count must be 1. SQLite on EFS is single-writer; additional tasks mounting the same database would corrupt it."
  }
}

variable "app_allowed_cidr" {
  description = "IPv4 CIDR blocks allowed to reach the ALB on port 80."
  type        = list(string)
  default     = ["0.0.0.0/0"]
}

variable "prometheus_allowed_cidr" {
  description = "IPv4 CIDR blocks allowed through the ALB to /metrics. Empty list means nobody (all /metrics requests get 403)."
  type        = list(string)
  default     = []

  validation {
    condition     = length(var.prometheus_allowed_cidr) <= 5
    error_message = "prometheus_allowed_cidr can contain at most 5 CIDRs (ALB listener rule source-IP condition limit)."
  }
}

variable "alarm_email" {
  description = "Optional email address for the alarm SNS topic. Empty string creates the alarms without actions."
  type        = string
  default     = ""
}

variable "log_retention_days" {
  description = "CloudWatch log group retention in days."
  type        = number
  default     = 14
}
