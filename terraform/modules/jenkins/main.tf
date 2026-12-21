locals {
  name = "${var.project_name}-${var.environment}"

  tags = {
    Project     = var.project_name
    Environment = var.environment
  }

  # Pinned toolchain versions (verified against go.dev/dl and pkg.jenkins.io).
  go_version = "1.27.5"
  go_sha256  = "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91"

  # Official Jenkins stable RPM repository (Amazon Linux 2023 is RPM-based) and its signing key.
  jenkins_rpm_repo_url = "https://pkg.jenkins.io/rpm-stable/jenkins.repo"
  jenkins_rpm_key_url  = "https://pkg.jenkins.io/rpm-stable/jenkins.io-2026.key"

  # Public AWS SSM parameter that always resolves to the latest AL2023 x86_64 AMI (default kernel).
  al2023_ami_ssm_parameter = "/aws/service/ami-amazon-linux-latest/al2023-ami-kernel-default-x86_64"
}

data "aws_ssm_parameter" "al2023_ami" {
  name = local.al2023_ami_ssm_parameter
}

# ===========================================================================
# Security group: NO ingress rules. Access is SSM Session Manager only.
# ===========================================================================

resource "aws_security_group" "jenkins" {
  name        = "${local.name}-jenkins"
  description = "Pulse Jenkins build host: no inbound rules (SSM Session Manager only); egress all for SSM, NAT and AWS APIs"
  vpc_id      = var.vpc_id

  tags = merge(local.tags, {
    Name = "${local.name}-jenkins-sg"
  })
}

# Egress all: SSM endpoints and package mirrors via the NAT gateway, plus ECR, ECS and
# CloudWatch Logs APIs (public AWS endpoints). Deliberately no ingress rules.
resource "aws_vpc_security_group_egress_rule" "jenkins_all" {
  security_group_id = aws_security_group.jenkins.id
  description       = "Outbound to SSM, package mirrors, GitHub and AWS APIs (no inbound rules exist)"
  cidr_ipv4         = "0.0.0.0/0"
  ip_protocol       = "-1"
}

# ===========================================================================
# IAM: instance profile with SSM core + scoped deploy permissions
# ===========================================================================

data "aws_iam_policy_document" "ec2_assume" {
  statement {
    sid     = "Ec2AssumeRole"
    effect  = "Allow"
    actions = ["sts:AssumeRole"]

    principals {
      type        = "Service"
      identifiers = ["ec2.amazonaws.com"]
    }
  }
}

resource "aws_iam_role" "jenkins" {
  name               = "${local.name}-jenkins"
  description        = "Pulse Jenkins EC2 role: SSM Session Manager plus scoped ECR/ECS deploy permissions for Pulse (no static credentials in Jenkins)"
  assume_role_policy = data.aws_iam_policy_document.ec2_assume.json

  tags = merge(local.tags, {
    Name = "${local.name}-jenkins"
  })
}

resource "aws_iam_role_policy_attachment" "ssm_core" {
  role       = aws_iam_role.jenkins.name
  policy_arn = "arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore"
}

data "aws_iam_policy_document" "deploy" {
  statement {
    sid       = "EcrLogin"
    effect    = "Allow"
    actions   = ["ecr:GetAuthorizationToken"]
    resources = ["*"] # GetAuthorizationToken does not support resource-level permissions
  }

  statement {
    sid    = "EcrRepositoryPushPull"
    effect = "Allow"
    actions = [
      "ecr:BatchCheckLayerAvailability",
      "ecr:BatchGetImage",
      "ecr:GetDownloadUrlForLayer",
      "ecr:DescribeImages",
      "ecr:DescribeRepositories",
      "ecr:InitiateLayerUpload",
      "ecr:UploadLayerPart",
      "ecr:CompleteLayerUpload",
      "ecr:PutImage",
    ]
    resources = [var.ecr_repository_arn]
  }

  statement {
    sid    = "EcsTaskDefinition"
    effect = "Allow"
    actions = [
      "ecs:DescribeTaskDefinition",
      "ecs:RegisterTaskDefinition",
    ]
    # RegisterTaskDefinition creates a new revision ARN every run, so it cannot be scoped
    # to an existing resource. DescribeTaskDefinition is likewise not restrictable by family.
    resources = ["*"]
  }

  statement {
    sid    = "EcsServiceDeploy"
    effect = "Allow"
    actions = [
      "ecs:DescribeServices",
      "ecs:UpdateService",
    ]
    resources = [var.ecs_service_arn]
  }

  statement {
    sid       = "PassEcsTaskRoles"
    effect    = "Allow"
    actions   = ["iam:PassRole"]
    resources = [var.ecs_execution_role_arn, var.ecs_task_role_arn]

    condition {
      test     = "StringEquals"
      variable = "iam:PassedToService"
      values   = ["ecs-tasks.amazonaws.com"]
    }
  }
}

resource "aws_iam_role_policy" "deploy" {
  name   = "${local.name}-jenkins-deploy"
  role   = aws_iam_role.jenkins.id
  policy = data.aws_iam_policy_document.deploy.json
}

resource "aws_iam_instance_profile" "jenkins" {
  name = "${local.name}-jenkins"
  role = aws_iam_role.jenkins.name

  tags = merge(local.tags, {
    Name = "${local.name}-jenkins"
  })
}

# ===========================================================================
# EC2 instance: private subnet, IMDSv2 only, encrypted gp3 root volume
# ===========================================================================

resource "aws_instance" "jenkins" {
  ami                    = data.aws_ssm_parameter.al2023_ami.value
  instance_type          = var.instance_type
  subnet_id              = var.private_subnet_id
  vpc_security_group_ids = [aws_security_group.jenkins.id]
  iam_instance_profile   = aws_iam_instance_profile.jenkins.name

  # Private subnet only: no public IP and no SSH key pair. Reach Jenkins through
  # SSM Session Manager port forwarding (see outputs) or a corporate VPN.
  associate_public_ip_address = false

  # Changing the bootstrap script replaces the instance so the new user_data runs.
  # Jenkins state lives on the encrypted root volume and starts fresh after replacement.
  user_data_replace_on_change = true

  user_data = templatefile("${path.module}/user_data.sh.tftpl", {
    project_name         = var.project_name
    environment          = var.environment
    aws_region           = var.aws_region
    go_version           = local.go_version
    go_sha256            = local.go_sha256
    jenkins_rpm_repo_url = local.jenkins_rpm_repo_url
    jenkins_rpm_key_url  = local.jenkins_rpm_key_url
  })

  metadata_options {
    http_endpoint               = "enabled"
    http_tokens                 = "required" # IMDSv2 only
    http_put_response_hop_limit = 1
  }

  root_block_device {
    volume_type           = "gp3"
    volume_size           = var.volume_size
    encrypted             = true
    delete_on_termination = true
  }

  tags = merge(local.tags, {
    Name = "${local.name}-jenkins"
    Role = "jenkins"
  })

  depends_on = [
    aws_iam_instance_profile.jenkins,
    aws_iam_role_policy_attachment.ssm_core,
    aws_iam_role_policy.deploy,
  ]
}
