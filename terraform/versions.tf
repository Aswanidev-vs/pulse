terraform {
  required_version = ">= 1.9.0"

  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }

  # Remote state is optional and intentionally not configured here so that
  # `terraform init` works with local state. See backend.tf.example for an S3 backend.
}
