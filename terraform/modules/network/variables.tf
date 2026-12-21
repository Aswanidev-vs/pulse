variable "project_name" {
  description = "Project slug used in resource names and tags."
  type        = string
}

variable "environment" {
  description = "Environment slug used in resource names and tags."
  type        = string
}

variable "vpc_cidr" {
  description = "CIDR block for the VPC (/16 to /20; four extra bits are used to carve subnets)."
  type        = string
  default     = "10.0.0.0/16"
}
