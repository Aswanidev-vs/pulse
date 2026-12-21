output "repository_url" {
  description = "ECR repository URI (registry/repository), used as the image prefix in ECS task definitions."
  value       = aws_ecr_repository.this.repository_url
}

output "repository_arn" {
  description = "ECR repository ARN, used to scope IAM pull/push permissions."
  value       = aws_ecr_repository.this.arn
}

output "repository_name" {
  description = "ECR repository name (<project>-<environment>)."
  value       = aws_ecr_repository.this.name
}
