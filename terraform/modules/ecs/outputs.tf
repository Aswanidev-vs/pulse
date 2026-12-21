output "alb_dns_name" {
  description = "Public DNS name of the Application Load Balancer."
  value       = aws_lb.app.dns_name
}

output "alb_arn" {
  description = "ARN of the Application Load Balancer."
  value       = aws_lb.app.arn
}

output "alb_zone_id" {
  description = "Canonical hosted zone ID of the ALB (for optional Route 53 alias records)."
  value       = aws_lb.app.zone_id
}

output "target_group_arn" {
  description = "ARN of the ALB target group pointing at Pulse tasks."
  value       = aws_lb_target_group.app.arn
}

output "cluster_name" {
  description = "ECS cluster name (<project>-<environment>)."
  value       = aws_ecs_cluster.app.name
}

output "cluster_arn" {
  description = "ECS cluster ARN."
  value       = aws_ecs_cluster.app.arn
}

output "service_name" {
  description = "ECS service name (<project>-<environment>)."
  value       = aws_ecs_service.app.name
}

output "service_arn" {
  description = "ECS service ARN, used to scope Jenkins UpdateService/DescribeServices permissions."
  # AWS provider 5.x does not export an ARN for aws_ecs_service, so derive it from the
  # cluster ARN: arn:...:cluster/<cluster> -> arn:...:service/<cluster>/<service>.
  value = "${replace(aws_ecs_cluster.app.arn, ":cluster/", ":service/")}/${aws_ecs_service.app.name}"
}

output "task_definition_family" {
  description = "ECS task definition family (<project>-<environment>)."
  value       = aws_ecs_task_definition.app.family
}

output "task_definition_arn" {
  description = "ARN of the bootstrap task definition revision created by Terraform."
  value       = aws_ecs_task_definition.app.arn
}

output "task_definition_revision" {
  description = "Revision of the bootstrap task definition created by Terraform."
  value       = aws_ecs_task_definition.app.revision
}

output "execution_role_arn" {
  description = "ARN of the ECS task execution role (ECR pull + CloudWatch Logs)."
  value       = aws_iam_role.execution.arn
}

output "execution_role_name" {
  description = "Name of the ECS task execution role."
  value       = aws_iam_role.execution.name
}

output "task_role_arn" {
  description = "ARN of the Pulse application task role (intentionally without AWS permissions)."
  value       = aws_iam_role.task.arn
}

output "task_role_name" {
  description = "Name of the Pulse application task role."
  value       = aws_iam_role.task.name
}

output "log_group_name" {
  description = "CloudWatch log group for container logs."
  value       = aws_cloudwatch_log_group.app.name
}

output "log_group_arn" {
  description = "ARN of the CloudWatch log group for container logs."
  value       = aws_cloudwatch_log_group.app.arn
}

output "efs_file_system_id" {
  description = "EFS file system ID backing the SQLite database."
  value       = aws_efs_file_system.pulse.id
}

output "efs_access_point_id" {
  description = "EFS access point ID (root /pulse, POSIX 10001:10001, mode 0755) used by the task definition."
  value       = aws_efs_access_point.pulse.id
}

output "alarm_topic_arn" {
  description = "ARN of the alarm SNS topic, or null when alarm_email is empty."
  value       = one(aws_sns_topic.alarms[*].arn)
}

output "alarm_names" {
  description = "CloudWatch alarms watching the ECS service behind the ALB."
  value = [
    aws_cloudwatch_metric_alarm.alb_unhealthy_hosts.alarm_name,
    aws_cloudwatch_metric_alarm.alb_target_5xx.alarm_name,
    aws_cloudwatch_metric_alarm.alb_no_healthy_hosts.alarm_name,
  ]
}
