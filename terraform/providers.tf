provider "aws" {
  region = var.aws_region

  # Applied to every taggable resource created by this configuration and its modules.
  default_tags {
    tags = {
      Project     = var.project_name
      Environment = var.environment
      Application = "pulse"
      ManagedBy   = "terraform"
    }
  }
}
