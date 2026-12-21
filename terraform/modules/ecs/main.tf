locals {
  # Contract with the Jenkinsfile defaults:
  #   cluster, service, task definition family = <project>-<environment> (e.g. pulse-dev)
  #   container name                           = pulse
  name           = "${var.project_name}-${var.environment}"
  container_name = "pulse"
  log_group_name = "/ecs/${local.name}"

  tags = {
    Project     = var.project_name
    Environment = var.environment
  }

  # CloudWatch alarm actions are attached only when an alert email is configured:
  # the splat is [] for zero topics and [arn] for one topic, with no invalid indexing.
  alarm_actions = aws_sns_topic.alarms[*].arn

  # Runtime environment for the container. PULSE_SEED_DEMO is forced to false in AWS.
  container_environment = [
    { name = "PULSE_ADDR", value = ":${var.container_port}" },
    { name = "PULSE_DB_PATH", value = "/data/pulse.db" },
    { name = "PULSE_SEED_DEMO", value = "false" },
    { name = "PULSE_LOG_LEVEL", value = "info" },
    { name = "PULSE_CHECK_TIMEOUT", value = "5s" },
    { name = "PULSE_DEFAULT_INTERVAL", value = "30s" },
    { name = "PULSE_MIN_INTERVAL", value = "5s" },
    { name = "PULSE_MAX_INTERVAL", value = "24h" },
    { name = "PULSE_SHUTDOWN_TIMEOUT", value = "15s" },
  ]
}

# ===========================================================================
# Security groups
#
# Rules are separate resources (aws_vpc_security_group_*_rule) because the ALB
# and ECS groups reference each other; inline rules would create a cycle.
# ===========================================================================

# --- ALB: public HTTP 80 in, egress only to Pulse tasks on the container port ---
resource "aws_security_group" "alb" {
  name        = "${local.name}-alb"
  description = "Pulse ALB: HTTP 80 from app_allowed_cidr; egress only to Pulse tasks on the container port"
  vpc_id      = var.vpc_id

  tags = merge(local.tags, {
    Name = "${local.name}-alb-sg"
  })
}

resource "aws_vpc_security_group_ingress_rule" "alb_http" {
  count = length(var.app_allowed_cidr)

  security_group_id = aws_security_group.alb.id
  description       = "HTTP 80 from app_allowed_cidr"
  cidr_ipv4         = var.app_allowed_cidr[count.index]
  from_port         = 80
  to_port           = 80
  ip_protocol       = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "alb_to_ecs" {
  security_group_id            = aws_security_group.alb.id
  description                  = "Forward requests (and health checks) to Pulse tasks only"
  referenced_security_group_id = aws_security_group.ecs.id
  from_port                    = var.container_port
  to_port                      = var.container_port
  ip_protocol                  = "tcp"
}

# --- ECS tasks: ingress only from the ALB; egress anywhere for ECR, logs, EFS and monitored URLs ---
resource "aws_security_group" "ecs" {
  name        = "${local.name}-ecs"
  description = "Pulse ECS tasks: ingress only from the ALB on the container port; egress for ECR, CloudWatch Logs, EFS and monitored endpoints"
  vpc_id      = var.vpc_id

  tags = merge(local.tags, {
    Name = "${local.name}-ecs-sg"
  })
}

resource "aws_vpc_security_group_ingress_rule" "ecs_from_alb" {
  security_group_id            = aws_security_group.ecs.id
  description                  = "Application traffic from the Pulse ALB only (no 0.0.0.0/0 ingress)"
  referenced_security_group_id = aws_security_group.alb.id
  from_port                    = var.container_port
  to_port                      = var.container_port
  ip_protocol                  = "tcp"
}

resource "aws_vpc_security_group_egress_rule" "ecs_all" {
  security_group_id = aws_security_group.ecs.id
  description       = "Outbound: ECR image pulls via NAT, CloudWatch Logs, EFS, and HTTP(S) uptime checks to arbitrary monitored endpoints"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# --- EFS: NFS 2049 from Pulse tasks only ---
resource "aws_security_group" "efs" {
  name        = "${local.name}-efs"
  description = "Pulse EFS: NFS 2049 from Pulse ECS tasks only"
  vpc_id      = var.vpc_id

  tags = merge(local.tags, {
    Name = "${local.name}-efs-sg"
  })
}

resource "aws_vpc_security_group_ingress_rule" "efs_from_ecs" {
  security_group_id            = aws_security_group.efs.id
  description                  = "NFS from Pulse ECS tasks only (no broad ingress)"
  referenced_security_group_id = aws_security_group.ecs.id
  from_port                    = 2049
  to_port                      = 2049
  ip_protocol                  = "tcp"
}

# ===========================================================================
# EFS: persistent /data for SQLite (single writer, encrypted in transit)
# ===========================================================================

resource "aws_efs_file_system" "pulse" {
  creation_token  = "${local.name}-pulse-data"
  encrypted       = true
  throughput_mode = "elastic"

  # No lifecycle_policy is set on purpose: EFS lifecycle management (IA transition)
  # is not available with elastic throughput, and the database stays small anyway.

  tags = merge(local.tags, {
    Name = "${local.name}-pulse-data"
  })
}

resource "aws_efs_mount_target" "pulse" {
  count = length(var.private_subnet_ids)

  file_system_id  = aws_efs_file_system.pulse.id
  subnet_id       = var.private_subnet_ids[count.index]
  security_groups = [aws_security_group.efs.id]
}

# Access point enforces the /pulse root directory and POSIX identity 10001:10001
# (the UID/GID of the `pulse` user in the image), mode 0755. No EFS IAM
# authorization is used: mounts are restricted by security groups and encrypted
# in transit, so the task role needs no AWS permissions at all.
resource "aws_efs_access_point" "pulse" {
  file_system_id = aws_efs_file_system.pulse.id

  posix_user {
    uid = 10001
    gid = 10001
  }

  root_directory {
    path = "/pulse"

    creation_info {
      owner_uid   = 10001
      owner_gid   = 10001
      permissions = "0755"
    }
  }

  tags = merge(local.tags, {
    Name = "${local.name}-pulse-ap"
  })
}

# ===========================================================================
# Logging
# ===========================================================================

resource "aws_cloudwatch_log_group" "app" {
  name              = local.log_group_name
  retention_in_days = var.log_retention_days

  tags = merge(local.tags, {
    Name = local.log_group_name
  })
}

# ===========================================================================
# IAM roles
# ===========================================================================

data "aws_iam_policy_document" "ecs_tasks_assume" {
  statement {
    sid     = "EcsTasksAssumeRole"
    effect  = "Allow"
    actions = ["sts:AssumeRole"]

    principals {
      type        = "Service"
      identifiers = ["ecs-tasks.amazonaws.com"]
    }
  }
}

# --- Execution role: used by the ECS agent, not by application code ---
resource "aws_iam_role" "execution" {
  name               = "${local.name}-ecs-execution"
  description        = "ECS agent role for Pulse: pull the image from ECR and write container logs to CloudWatch"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_assume.json

  tags = merge(local.tags, {
    Name = "${local.name}-ecs-execution"
  })
}

data "aws_iam_policy_document" "execution" {
  statement {
    sid       = "EcrAuthorizationToken"
    effect    = "Allow"
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"] # GetAuthorizationToken does not support resource-level permissions
  }

  statement {
    sid       = "EcrPullPulseImage"
    effect    = "Allow"
    actions   = ["ecr:BatchCheckLayerAvailability", "ecr:BatchGetImage", "ecr:GetDownloadUrlForLayer"]
    resources = [var.ecr_repository_arn]
  }

  statement {
    sid       = "CloudWatchLogsWrite"
    effect    = "Allow"
    actions   = ["logs:CreateLogStream", "logs:PutLogEvents"]
    resources = [aws_cloudwatch_log_group.app.arn, "${aws_cloudwatch_log_group.app.arn}:*"]
  }
}

resource "aws_iam_role_policy" "execution" {
  name   = "${local.name}-ecs-execution"
  role   = aws_iam_role.execution.id
  policy = data.aws_iam_policy_document.execution.json
}

# --- Task role: assumed by the Pulse container itself. Intentionally has NO policies. ---
# Pulse only talks to its own SQLite file on EFS (no IAM auth) and to arbitrary monitored
# URLs, so it needs zero AWS API permissions. Keeping the role empty limits blast radius
# if the app is ever compromised; attach scoped policies here only when the app truly
# needs an AWS API.
resource "aws_iam_role" "task" {
  name               = "${local.name}-ecs-task"
  description        = "Pulse application task role: intentionally has no AWS API permissions"
  assume_role_policy = data.aws_iam_policy_document.ecs_tasks_assume.json

  tags = merge(local.tags, {
    Name = "${local.name}-ecs-task"
  })
}

# ===========================================================================
# Application Load Balancer
# ===========================================================================

resource "aws_lb" "app" {
  name               = "${local.name}-alb"
  internal           = false
  load_balancer_type = "application"
  security_groups    = [aws_security_group.alb.id]
  subnets            = var.public_subnet_ids
  idle_timeout       = 60

  tags = merge(local.tags, {
    Name = "${local.name}-alb"
  })
}

resource "aws_lb_target_group" "app" {
  name                 = "${local.name}-tg"
  port                 = var.container_port
  protocol             = "HTTP"
  target_type          = "ip"
  vpc_id               = var.vpc_id
  deregistration_delay = 15

  health_check {
    enabled             = true
    healthy_threshold   = 2
    unhealthy_threshold = 3
    interval            = 15
    timeout             = 5
    path                = "/healthz"
    port                = "traffic-port"
    protocol            = "HTTP"
    matcher             = "200"
  }

  tags = merge(local.tags, {
    Name = "${local.name}-tg"
  })
}

resource "aws_lb_listener" "http" {
  load_balancer_arn = aws_lb.app.arn
  port              = 80
  protocol          = "HTTP"

  default_action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.app.arn
  }

  tags = merge(local.tags, {
    Name = "${local.name}-http"
  })
}

# Keep /metrics private:
#   priority 10 (only when prometheus_allowed_cidr is non-empty):
#       path /metrics AND source_ip in prometheus_allowed_cidr -> forward to Pulse
#   priority 20 (always):
#       path /metrics (everyone else) -> fixed 403 Forbidden
#
# Because the allowlist rule has the lower priority number, public clients never match
# it and fall through to the 403 rule.
resource "aws_lb_listener_rule" "metrics_allowlisted" {
  count = length(var.prometheus_allowed_cidr) > 0 ? 1 : 0

  listener_arn = aws_lb_listener.http.arn
  priority     = 10

  action {
    type             = "forward"
    target_group_arn = aws_lb_target_group.app.arn
  }

  condition {
    path_pattern {
      values = ["/metrics"]
    }
  }

  condition {
    source_ip {
      values = var.prometheus_allowed_cidr
    }
  }

  tags = merge(local.tags, {
    Name = "${local.name}-metrics-allowlist"
  })
}

resource "aws_lb_listener_rule" "metrics_deny" {
  listener_arn = aws_lb_listener.http.arn
  priority     = 20

  action {
    type = "fixed-response"

    fixed_response {
      content_type = "text/plain"
      message_body = "Forbidden"
      status_code  = "403"
    }
  }

  condition {
    path_pattern {
      values = ["/metrics"]
    }
  }

  tags = merge(local.tags, {
    Name = "${local.name}-metrics-deny"
  })
}

# ===========================================================================
# ECS cluster, task definition and service
# ===========================================================================

resource "aws_ecs_cluster" "app" {
  name = local.name

  # Container Insights is intentionally not enabled (cost); service health is
  # covered by the ALB and ECS alarms below.
  tags = merge(local.tags, {
    Name = local.name
  })
}

resource "aws_ecs_task_definition" "app" {
  family                   = local.name
  requires_compatibilities = ["FARGATE"]
  network_mode             = "awsvpc"
  cpu                      = tostring(var.ecs_cpu)
  memory                   = tostring(var.ecs_memory)
  execution_role_arn       = aws_iam_role.execution.arn
  task_role_arn            = aws_iam_role.task.arn

  runtime_platform {
    operating_system_family = "LINUX"
    cpu_architecture        = "X86_64"
  }

  # EFS-backed volume for the SQLite database. With an access point the volume's
  # root directory must be omitted (the access point's /pulse root applies).
  # IAM authorization is explicitly disabled: the mount is restricted by the EFS
  # security group and encrypted in transit, so no task-role permissions are needed.
  volume {
    name = "pulse-data"

    efs_volume_configuration {
      file_system_id     = aws_efs_file_system.pulse.id
      transit_encryption = "ENABLED"

      authorization_config {
        access_point_id = aws_efs_access_point.pulse.id
        iam             = "DISABLED"
      }
    }
  }

  container_definitions = jsonencode([
    {
      name      = local.container_name
      image     = "${var.ecr_repository_url}:${var.image_tag}"
      essential = true

      portMappings = [
        {
          containerPort = var.container_port
          hostPort      = var.container_port
          protocol      = "tcp"
        }
      ]

      environment = local.container_environment

      mountPoints = [
        {
          sourceVolume  = "pulse-data"
          containerPath = "/data"
          readOnly      = false
        }
      ]

      logConfiguration = {
        logDriver = "awslogs"
        options = {
          "awslogs-group"         = aws_cloudwatch_log_group.app.name
          "awslogs-region"        = var.aws_region
          "awslogs-stream-prefix" = "pulse"
        }
      }

      healthCheck = {
        command     = ["CMD-SHELL", "curl -fsS http://127.0.0.1:${var.container_port}/healthz >/dev/null || exit 1"]
        interval    = 15
        timeout     = 5
        retries     = 3
        startPeriod = 10
      }

      # Grace period for SIGTERM before ECS sends SIGKILL. Pulse's own
      # PULSE_SHUTDOWN_TIMEOUT is 15 s, and Fargate requires at least 30 s.
      stopTimeout = 30
    }
  ])

  tags = merge(local.tags, {
    Name = local.name
  })

  depends_on = [aws_iam_role_policy.execution]
}

resource "aws_ecs_service" "app" {
  name             = local.name
  cluster          = aws_ecs_cluster.app.id
  task_definition  = aws_ecs_task_definition.app.arn
  desired_count    = var.desired_count
  launch_type      = "FARGATE"
  platform_version = "1.4.0"

  # Give the container time to pass /healthz before the ALB starts failing it.
  health_check_grace_period_seconds = 30

  # Single-writer SQLite on EFS: never run the old and new task at the same time.
  # With desired_count = 1, 0%/100% means "stop the old task, then start the new one"
  # (a short intentional gap during deploys).
  deployment_minimum_healthy_percent = 0
  deployment_maximum_percent         = 100

  network_configuration {
    subnets          = var.private_subnet_ids
    security_groups  = [aws_security_group.ecs.id]
    assign_public_ip = false
  }

  load_balancer {
    target_group_arn = aws_lb_target_group.app.arn
    container_name   = local.container_name
    container_port   = var.container_port
  }

  deployment_circuit_breaker {
    enable   = true
    rollback = true
  }

  # Jenkins registers new task definition revisions and calls UpdateService.
  # Terraform must not fight it by reverting to the bootstrap image on the next apply.
  lifecycle {
    ignore_changes = [task_definition]
  }

  depends_on = [
    aws_lb_listener.http,
    aws_lb_listener_rule.metrics_allowlisted,
    aws_lb_listener_rule.metrics_deny,
    aws_iam_role_policy.execution,
    aws_efs_mount_target.pulse,
  ]

  tags = merge(local.tags, {
    Name = local.name
  })
}

# ===========================================================================
# CloudWatch alarms (ECS service health via ALB + ECS metrics)
# ===========================================================================

resource "aws_sns_topic" "alarms" {
  count = var.alarm_email != "" ? 1 : 0

  name = "${local.name}-alarms"

  tags = merge(local.tags, {
    Name = "${local.name}-alarms"
  })
}

resource "aws_sns_topic_subscription" "alarm_email" {
  count = var.alarm_email != "" ? 1 : 0

  topic_arn = aws_sns_topic.alarms[0].arn
  protocol  = "email"
  endpoint  = var.alarm_email
}

# At least one target is unhealthy for 2 consecutive 1-minute periods.
resource "aws_cloudwatch_metric_alarm" "alb_unhealthy_hosts" {
  alarm_name          = "${local.name}-alb-unhealthy-hosts"
  alarm_description   = "Pulse: the ALB target group reports at least one unhealthy target for 2 consecutive minutes (task failing /healthz or not registered)."
  namespace           = "AWS/ApplicationELB"
  metric_name         = "UnHealthyHostCount"
  statistic           = "Maximum"
  period              = 60
  evaluation_periods  = 2
  threshold           = 1
  comparison_operator = "GreaterThanOrEqualToThreshold"
  treat_missing_data  = "notBreaching"

  dimensions = {
    LoadBalancer = aws_lb.app.arn_suffix
    TargetGroup  = aws_lb_target_group.app.arn_suffix
  }

  alarm_actions             = local.alarm_actions
  ok_actions                = local.alarm_actions
  insufficient_data_actions = []

  tags = local.tags
}

# Five or more 5xx responses generated by Pulse targets in 2 consecutive minutes.
resource "aws_cloudwatch_metric_alarm" "alb_target_5xx" {
  alarm_name          = "${local.name}-alb-target-5xx"
  alarm_description   = "Pulse: the ALB target group returned 5 or more 5xx responses in each of 2 consecutive minutes."
  namespace           = "AWS/ApplicationELB"
  metric_name         = "HTTPCode_Target_5XX_Count"
  statistic           = "Sum"
  period              = 60
  evaluation_periods  = 2
  threshold           = 5
  comparison_operator = "GreaterThanOrEqualToThreshold"
  treat_missing_data  = "notBreaching"

  dimensions = {
    LoadBalancer = aws_lb.app.arn_suffix
    TargetGroup  = aws_lb_target_group.app.arn_suffix
  }

  alarm_actions             = local.alarm_actions
  ok_actions                = local.alarm_actions
  insufficient_data_actions = []

  tags = local.tags
}

# No healthy target registered behind the ALB for 2 consecutive 1-minute periods.
# Missing data is treated as breaching so a fully absent task also pages.
resource "aws_cloudwatch_metric_alarm" "alb_no_healthy_hosts" {
  alarm_name          = "${local.name}-alb-no-healthy-hosts"
  alarm_description   = "Pulse: the ALB target group has fewer than 1 healthy host for 2 consecutive minutes (service down or single task not passing /healthz)."
  namespace           = "AWS/ApplicationELB"
  metric_name         = "HealthyHostCount"
  statistic           = "Minimum"
  period              = 60
  evaluation_periods  = 2
  threshold           = 1
  comparison_operator = "LessThanThreshold"
  treat_missing_data  = "breaching"

  dimensions = {
    LoadBalancer = aws_lb.app.arn_suffix
    TargetGroup  = aws_lb_target_group.app.arn_suffix
  }

  alarm_actions             = local.alarm_actions
  ok_actions                = local.alarm_actions
  insufficient_data_actions = []

  tags = local.tags
}
