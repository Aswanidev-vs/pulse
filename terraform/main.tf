locals {
  # Naming contract shared with the Jenkinsfile parameters and the ECS task definition:
  #   cluster / service / task definition family / ECR repository = <project>-<environment>
  #   container name                                              = pulse
  name = "${var.project_name}-${var.environment}"
}

# ---------------------------------------------------------------------------
# Networking: 2 AZs, 2 public + 2 private subnets, single NAT gateway
# ---------------------------------------------------------------------------
module "network" {
  source = "./modules/network"

  project_name = var.project_name
  environment  = var.environment
  vpc_cidr     = var.vpc_cidr
}

# ---------------------------------------------------------------------------
# Container registry: immutable tags, scan on push, lifecycle cleanup
# ---------------------------------------------------------------------------
module "ecr" {
  source = "./modules/ecr"

  project_name = var.project_name
  environment  = var.environment
}

# ---------------------------------------------------------------------------
# Runtime: ALB, ECS Fargate service, EFS for SQLite, logs, alarms
# ---------------------------------------------------------------------------
module "ecs" {
  source = "./modules/ecs"

  project_name = var.project_name
  environment  = var.environment
  aws_region   = var.aws_region

  vpc_id             = module.network.vpc_id
  public_subnet_ids  = module.network.public_subnet_ids
  private_subnet_ids = module.network.private_subnet_ids

  container_port = var.container_port
  image_tag      = var.image_tag

  ecr_repository_url = module.ecr.repository_url
  ecr_repository_arn = module.ecr.repository_arn

  ecs_cpu       = var.ecs_cpu
  ecs_memory    = var.ecs_memory
  desired_count = var.desired_count

  app_allowed_cidr        = var.app_allowed_cidr
  prometheus_allowed_cidr = var.prometheus_allowed_cidr

  alarm_email        = var.alarm_email
  log_retention_days = var.log_retention_days
}

# ---------------------------------------------------------------------------
# CI/CD: private Jenkins EC2 host, SSM-only access, least-privilege instance profile
# ---------------------------------------------------------------------------
module "jenkins" {
  source = "./modules/jenkins"

  project_name = var.project_name
  environment  = var.environment
  aws_region   = var.aws_region

  vpc_id            = module.network.vpc_id
  private_subnet_id = module.network.private_subnet_ids[0]

  instance_type = var.instance_type
  volume_size   = var.jenkins_volume_size

  # Deployment permissions are scoped to this ECR repository, ECS service and the two ECS roles.
  ecr_repository_arn     = module.ecr.repository_arn
  ecs_service_arn        = module.ecs.service_arn
  ecs_execution_role_arn = module.ecs.execution_role_arn
  ecs_task_role_arn      = module.ecs.task_role_arn
}
