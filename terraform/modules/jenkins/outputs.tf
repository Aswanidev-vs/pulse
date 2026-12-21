output "instance_id" {
  description = "Instance ID of the Jenkins build host."
  value       = aws_instance.jenkins.id
}

output "private_ip" {
  description = "Private IPv4 address of the Jenkins build host."
  value       = aws_instance.jenkins.private_ip
}

output "security_group_id" {
  description = "Security group attached to the Jenkins host (no ingress rules)."
  value       = aws_security_group.jenkins.id
}

output "iam_role_arn" {
  description = "ARN of the Jenkins instance role (SSM core + scoped Pulse deploy policy)."
  value       = aws_iam_role.jenkins.arn
}

output "instance_profile_name" {
  description = "Name of the IAM instance profile attached to the Jenkins host."
  value       = aws_iam_instance_profile.jenkins.name
}

output "ssm_session_command" {
  description = "Start an interactive shell on the Jenkins host through SSM Session Manager (no SSH key or bastion). Requires the AWS CLI and ssm:StartSession permission. Inside the session run: sudo cat /var/lib/jenkins/secrets/initialAdminPassword"
  value       = "aws ssm start-session --target ${aws_instance.jenkins.id} --region ${var.aws_region}"
}

output "port_forward_command" {
  description = "Forward local port 8080 to the Jenkins UI over SSM (requires the Session Manager plugin for the AWS CLI), then open http://127.0.0.1:8080. Example: aws ssm start-session --target <instance-id> --document-name AWS-StartPortForwardingSession --parameters '{\"portNumber\":[\"8080\"],\"localPortNumber\":[\"8080\"]}' --region <region>"
  value       = "aws ssm start-session --target ${aws_instance.jenkins.id} --document-name AWS-StartPortForwardingSession --parameters '{\"portNumber\":[\"8080\"],\"localPortNumber\":[\"8080\"]}' --region ${var.aws_region}"
}

output "initial_password_command" {
  description = "Ask SSM to run `cat /var/lib/jenkins/secrets/initialAdminPassword` on the host and return the command ID. Then read the password with: aws ssm get-command-invocation --region <region> --command-id <CommandId> --instance-id <instance-id> --query StandardOutputContent --output text"
  value       = "aws ssm send-command --region ${var.aws_region} --instance-ids ${aws_instance.jenkins.id} --document-name AWS-RunShellScript --parameters 'commands=[\"cat /var/lib/jenkins/secrets/initialAdminPassword\"]' --query 'Command.CommandId' --output text"
}
