output "vpc_id" {
  description = "VPC ID."
  value       = aws_vpc.this.id
}

output "vpc_cidr" {
  description = "VPC CIDR block."
  value       = aws_vpc.this.cidr_block
}

output "availability_zones" {
  description = "The two availability zones used by the subnets."
  value       = local.azs
}

output "public_subnet_ids" {
  description = "Public subnet IDs (one per AZ), in AZ order."
  value       = aws_subnet.public[*].id
}

output "private_subnet_ids" {
  description = "Private subnet IDs (one per AZ), in AZ order."
  value       = aws_subnet.private[*].id
}

output "internet_gateway_id" {
  description = "Internet gateway ID."
  value       = aws_internet_gateway.this.id
}

output "nat_gateway_id" {
  description = "Single NAT gateway ID (first public subnet)."
  value       = aws_nat_gateway.this.id
}

output "nat_public_ip" {
  description = "Elastic IP address of the NAT gateway (the source IP for outbound uptime checks and package downloads)."
  value       = aws_eip.nat.public_ip
}

output "public_route_table_id" {
  description = "Public route table ID."
  value       = aws_route_table.public.id
}

output "private_route_table_id" {
  description = "Private route table ID (default route via the NAT gateway)."
  value       = aws_route_table.private.id
}
