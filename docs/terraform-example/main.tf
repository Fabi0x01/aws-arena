terraform {
  required_version = ">= 1.5.0"
  required_providers {
    aws = {
      source  = "hashicorp/aws"
      version = "~> 5.0"
    }
  }
}

variable "access_key" {
  type    = string
  default = "test"
}

variable "secret_key" {
  type      = string
  default   = "test"
  sensitive = true
}

variable "endpoint_url" {
  type    = string
  default = "http://127.0.0.1:4566"
}

provider "aws" {
  region                      = "us-east-1"
  access_key                  = var.access_key
  secret_key                  = var.secret_key
  s3_use_path_style           = true
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    ec2 = var.endpoint_url
    iam = var.endpoint_url
    sts = var.endpoint_url
    s3  = var.endpoint_url
  }
}

resource "aws_vpc" "arena" {
  cidr_block           = "10.120.0.0/16"
  enable_dns_support   = true
  enable_dns_hostnames = true

  tags = {
    Name = "arena-tf-vpc"
  }
}

resource "aws_subnet" "app" {
  vpc_id            = aws_vpc.arena.id
  cidr_block        = "10.120.1.0/24"
  availability_zone = "us-east-1a"

  tags = {
    Name = "arena-tf-subnet"
  }
}

resource "aws_security_group" "web" {
  name        = "arena-tf-web-sg"
  description = "Managed by Terraform against AWS Arena"
  vpc_id      = aws_vpc.arena.id

  ingress {
    from_port   = 80
    to_port     = 80
    protocol    = "tcp"
    cidr_blocks = ["0.0.0.0/0"]
  }

  tags = {
    Name = "arena-tf-web-sg"
  }
}

resource "aws_iam_role" "app" {
  name = "arena-tf-app-role"
  assume_role_policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect    = "Allow"
      Principal = { Service = "ec2.amazonaws.com" }
      Action    = "sts:AssumeRole"
    }]
  })
}

resource "aws_iam_role_policy" "app_read" {
  name = "arena-tf-read"
  role = aws_iam_role.app.id
  policy = jsonencode({
    Version = "2012-10-17"
    Statement = [{
      Effect   = "Allow"
      Action   = ["s3:GetObject"]
      Resource = "*"
    }]
  })
}

resource "aws_s3_bucket" "data" {
  bucket = "arena-tf-compat-bucket"
}

output "vpc_id" {
  value = aws_vpc.arena.id
}

output "subnet_id" {
  value = aws_subnet.app.id
}

output "sg_id" {
  value = aws_security_group.web.id
}

output "role_arn" {
  value = aws_iam_role.app.arn
}

output "bucket_name" {
  value = aws_s3_bucket.data.bucket
}
