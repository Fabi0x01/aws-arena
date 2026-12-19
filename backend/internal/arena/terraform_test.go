package arena

import (
	"strings"
	"testing"
)

func TestValidateTerraformHCL(t *testing.T) {
	good := `
resource "aws_vpc" "main" {
  cidr_block = "10.90.0.0/16"
}
`
	if err := ValidateTerraformHCL(good); err != nil {
		t.Fatalf("expected valid AWS HCL accepted, got %v", err)
	}

	cases := []struct {
		name string
		hcl  string
		want string
	}{
		{"empty", "   ", "empty"},
		{"local-exec", `resource "aws_vpc" "x" { provisioner "local-exec" { command = "id" } }`, "provisioner"},
		{"remote-exec", `resource "aws_vpc" "x" { provisioner "remote-exec" { inline = ["id"] } }`, "provisioner"},
		{"external_ds", `data "external" "cmd" { program = ["sh", "-c", "id"] }`, "external"},
		{"http_ds", `data "http" "evil" { url = "http://169.254.169.254/" }`, "http"},
		{"null_resource", `resource "null_resource" "n" {}`, "null_resource"},
		{"non_aws_provider", `provider "local" {}`, "provider"},
		{"aws_provider_override", `provider "aws" { endpoints { ec2 = "http://127.0.0.1:4568" } }`, "provider"},
		{"module_block", `module "evil" { source = "git::https://example.com/m.git" }`, "module"},
		{"backend_block", `terraform { backend "local" { path = "/tmp/x" } }`, "terraform"},
		{"non_aws_req_provider", `terraform { required_providers { null = { source = "hashicorp/null" } } }`, "terraform"},
		{"multiline_archive", "resource \"archive_file\" \"zip\"\n{\n  output_path = \"/tmp/x\"\n}", "archive_file"},
		{"file_fn", `output "leak" { value = file("/etc/passwd") }`, "file"},
		{"templatefile_fn", `output "leak" { value = templatefile("/etc/passwd", {}) }`, "templatefile"},
		{"unclosed_heredoc", "output \"x\" {\n  value = <<EOF\nhello", "unclosed"},
	}
	for _, tc := range cases {
		err := ValidateTerraformHCL(tc.hcl)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}

	// Valid HCL with variable, locals, output, and heredoc containing braces/quotes.
	goodHeredoc := `
variable "cidr" { default = "10.90.0.0/16" }
locals { tag = "demo" }
resource "aws_vpc" "main" {
  cidr_block = var.cidr
  tags = {
    Note = <<-EOF
      { "not": "a top block" }
    EOF
  }
}
output "vpc_id" { value = aws_vpc.main.id }
`
	if err := ValidateTerraformHCL(goodHeredoc); err != nil {
		t.Fatalf("expected valid heredoc HCL accepted, got %v", err)
	}
}
