variable "project_name" {
  description = "Project slug used in the repository name and tags."
  type        = string
}

variable "environment" {
  description = "Environment slug used in the repository name and tags."
  type        = string
}

variable "untagged_image_expiry_days" {
  description = "Delete untagged images (failed or interrupted pushes) after this many days."
  type        = number
  default     = 14

  validation {
    condition     = var.untagged_image_expiry_days >= 1 && var.untagged_image_expiry_days <= 90
    error_message = "untagged_image_expiry_days must be between 1 and 90."
  }
}

variable "max_image_count" {
  description = "Maximum number of tagged images kept (oldest images expire first). Jenkins deploys immutable commit-SHA tags, so this bounds storage cost."
  type        = number
  default     = 30

  validation {
    condition     = var.max_image_count >= 5 && var.max_image_count <= 500
    error_message = "max_image_count must be between 5 and 500."
  }
}
