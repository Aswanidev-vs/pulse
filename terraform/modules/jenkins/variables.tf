variable "project_name" {
  description = "Project slug used in resource names and tags."
  type        = string
}

variable "environment" {
  description = "Environment slug used in resource names and tags."
  type        = string
}

variable "aws_region" {
  description = "AWS region, used in the SSM access helper commands."
  type        = string
}

variable "vpc_id" {
  description = "VPC ID in which the Jenkins security group is created."
  type        = string
}

variable "private_subnet_id" {
  description = "Private subnet ID for the Jenkins EC2 instance (no public IP; egress via NAT)."
  type        = string
}

variable "instance_type" {
  description = "EC2 instance type for the Jenkins build host."
  type        = string
  default     = "t3.medium"
}

variable "volume_size" {
  description = "Encrypted gp3 root volume size in GiB."
  type        = number
  default     = 30
}

variable "ecr_repository_arn" {
  description = "ARN of the ECR repository Jenkins may push to and pull from."
  type        = string
}

variable "ecs_service_arn" {
  description = "ARN of the ECS service Jenkins may update (scopes ecs:DescribeServices and ecs:UpdateService)."
  type        = string
}

variable "ecs_execution_role_arn" {
  description = "ARN of the ECS execution role that Jenkins must be allowed to pass to ecs-tasks.amazonaws.com."
  type        = string
}

variable "ecs_task_role_arn" {
  description = "ARN of the ECS task role that Jenkins must be allowed to pass to ecs-tasks.amazonaws.com."
  type        = string
}
