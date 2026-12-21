# ---------------------------------------------------------------------------
# Application access
# ---------------------------------------------------------------------------

output "app_url" {
  description = "Public HTTP URL of the Pulse dashboard and API behind the ALB."
  value       = "http://${module.ecs.alb_dns_name}"
}

output "alb_dns_name" {
  description = "DNS name of the internet-facing Application Load Balancer."
  value       = module.ecs.alb_dns_name
}

output "metrics_endpoint_note" {
  description = "How to reach /metrics safely."
  value       = "http://${module.ecs.alb_dns_name}/metrics returns 403 Forbidden unless the client source IP is in prometheus_allowed_cidr (then it is forwarded to Pulse). Scrape it from an allowlisted Prometheus host, or keep /metrics private and use Prometheus inside the VPC. No IAM or ALB authentication is configured."
}

# ---------------------------------------------------------------------------
# Registry, ECS and logs (values for the Jenkins pipeline parameters)
# ---------------------------------------------------------------------------

output "ecr_repository_url" {
  description = "ECR repository URI (push target, e.g. <account>.dkr.ecr.<region>.amazonaws.com/pulse-dev)."
  value       = module.ecr.repository_url
}

output "ecr_repository_name" {
  description = "ECR repository name; pass as the ECR_REPOSITORY Jenkins parameter."
  value       = module.ecr.repository_name
}

output "ecs_cluster_name" {
  description = "ECS cluster name; pass as the ECS_CLUSTER Jenkins parameter."
  value       = module.ecs.cluster_name
}

output "ecs_service_name" {
  description = "ECS service name; pass as the ECS_SERVICE Jenkins parameter."
  value       = module.ecs.service_name
}

output "task_definition_family" {
  description = "ECS task definition family; pass as the TASK_DEFINITION_FAMILY Jenkins parameter."
  value       = module.ecs.task_definition_family
}

output "container_name" {
  description = "Container name inside the task definition; pass as the CONTAINER_NAME Jenkins parameter."
  value       = "pulse"
}

output "cloudwatch_log_group" {
  description = "CloudWatch Logs log group receiving container logs (awslogs driver, stream prefix pulse)."
  value       = module.ecs.log_group_name
}

output "efs_file_system_id" {
  description = "EFS file system holding the persistent SQLite database (mounted at /data through an access point as UID/GID 10001)."
  value       = module.ecs.efs_file_system_id
}

output "alarm_topic_arn" {
  description = "SNS topic ARN for CloudWatch alarm notifications, or null when alarm_email is empty."
  value       = module.ecs.alarm_topic_arn
}

# ---------------------------------------------------------------------------
# Jenkins host (private subnet, SSM Session Manager only)
# ---------------------------------------------------------------------------

output "jenkins_instance_id" {
  description = "Instance ID of the private Jenkins EC2 build host."
  value       = module.jenkins.instance_id
}

output "jenkins_port_forward_command" {
  description = "Open Jenkins in a browser: run this AWS CLI command (requires the Session Manager plugin) and browse http://127.0.0.1:8080. Port 8080 is never exposed publicly."
  value       = module.jenkins.port_forward_command
}

output "jenkins_ssm_session_command" {
  description = "Interactive shell on the Jenkins host through SSM Session Manager (no SSH key or bastion). Inside the session, read the first-run admin password with: sudo cat /var/lib/jenkins/secrets/initialAdminPassword"
  value       = module.jenkins.ssm_session_command
}

output "jenkins_initial_password_command" {
  description = "Runs `cat /var/lib/jenkins/secrets/initialAdminPassword` on the Jenkins host through SSM send-command. Read the output with: aws ssm get-command-invocation --region <AWS_REGION> --command-id <CommandId> --instance-id <instance_id> --query StandardOutputContent --output text (wait a few seconds after sending). Alternatively use jenkins_ssm_session_command and run `sudo cat /var/lib/jenkins/secrets/initialAdminPassword`."
  value       = module.jenkins.initial_password_command
}

output "jenkins_notes" {
  description = "How to access Jenkins and what it needs."
  value       = "Jenkins listens on port 8080 inside the private subnet. Use jenkins_port_forward_command (operator machine needs the AWS CLI, SSM:StartSession permission and the Session Manager plugin) to open http://127.0.0.1:8080. The host has no inbound ports and no SSH; its instance profile allows ECR push, ECS task definition registration and ECS service updates for Pulse only."
}
