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
		{"local-exec", `resource "aws_vpc" "x" { provisioner "local-exec" { command = "id" } }`, "local-exec"},
		{"remote-exec", `resource "aws_vpc" "x" { provisioner "remote-exec" { inline = ["id"] } }`, "remote-exec"},
		{"external_ds", `data "external" "cmd" { program = ["sh", "-c", "id"] }`, "external"},
		{"http_ds", `data "http" "evil" { url = "http://169.254.169.254/" }`, "http"},
		{"null_resource", `resource "null_resource" "n" {}`, "null_resource"},
		{"non_aws_provider", `provider "local" {}`, "local"},
		{"non_aws_req_provider", `terraform { required_providers { null = { source = "hashicorp/null" } } }`, "hashicorp/null"},
	}
	for _, tc := range cases {
		err := ValidateTerraformHCL(tc.hcl)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}
