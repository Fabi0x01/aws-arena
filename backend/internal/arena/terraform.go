package arena

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	tfProvisionerRe = regexp.MustCompile(`(?is)\bprovisioner\s+"(local-exec|remote-exec|file)"`)
	tfDangerousDSRe = regexp.MustCompile(`(?is)\bdata\s+"(external|local_file|local_sensitive_file|local_command|http)"`)
	tfProviderRe    = regexp.MustCompile(`(?is)\bprovider\s+"([^"]+)"`)
	tfResourceExtRe = regexp.MustCompile(`(?is)\bresource\s+"(null_resource|local_file|local_sensitive_file|external_[^"]*)"`)
	tfReqProvRe     = regexp.MustCompile(`(?is)\brequired_providers\b`)
	tfSourceRe      = regexp.MustCompile(`(?is)\bsource\s*=\s*"([^"]+)"`)
)

// ValidateTerraformHCL rejects arbitrary host execution, external data sources,
// non-AWS providers, and local file manipulation inside scenario Terraform configs.
func ValidateTerraformHCL(hcl string) error {
	if strings.TrimSpace(hcl) == "" {
		return fmt.Errorf("terraform_hcl is empty")
	}
	if m := tfProvisionerRe.FindStringSubmatch(hcl); len(m) >= 2 {
		return fmt.Errorf("forbidden Terraform provisioner %q", m[1])
	}
	if m := tfDangerousDSRe.FindStringSubmatch(hcl); len(m) >= 2 {
		return fmt.Errorf("forbidden Terraform data source %q", m[1])
	}
	if m := tfResourceExtRe.FindStringSubmatch(hcl); len(m) >= 2 {
		return fmt.Errorf("forbidden Terraform resource type %q", m[1])
	}
	for _, m := range tfProviderRe.FindAllStringSubmatch(hcl, -1) {
		if len(m) >= 2 && !strings.EqualFold(m[1], "aws") {
			return fmt.Errorf("forbidden Terraform provider %q (only aws is allowed)", m[1])
		}
	}
	if tfReqProvRe.MatchString(hcl) {
		for _, m := range tfSourceRe.FindAllStringSubmatch(hcl, -1) {
			if len(m) >= 2 && !strings.EqualFold(m[1], "hashicorp/aws") {
				return fmt.Errorf("forbidden required_providers source %q (only hashicorp/aws is allowed)", m[1])
			}
		}
	}
	return nil
}

// DetectTerraformBin returns the configured OpenTofu/Terraform binary path or empty string.
func DetectTerraformBin() string {
	if env := strings.TrimSpace(os.Getenv("ARENA_TERRAFORM_BIN")); env != "" {
		if p, err := exec.LookPath(env); err == nil {
			return p
		}
	}
	for _, name := range []string{"tofu", "terraform"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func buildArenaProviderTF(gatewayURL, region, accessKey, secretKey string) string {
	gw := strings.TrimRight(gatewayURL, "/")
	if gw == "" {
		gw = "http://127.0.0.1:4566"
	}
	if region == "" {
		region = "us-east-1"
	}
	return fmt.Sprintf(`terraform {
  required_providers {
    aws = {
      source = "hashicorp/aws"
    }
  }
}

provider "aws" {
  region                      = %q
  access_key                  = %q
  secret_key                  = %q
  s3_use_path_style           = true
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = true

  endpoints {
    ec2            = %q
    iam            = %q
    sts            = %q
    s3             = %q
    kms            = %q
    dynamodb       = %q
    sqs            = %q
    sns            = %q
    lambda         = %q
    elbv2          = %q
    ecr            = %q
    ecs            = %q
    eks            = %q
    logs           = %q
    ssm            = %q
    secretsmanager = %q
    events         = %q
    kinesis        = %q
    apigateway     = %q
  }
}
`, region, accessKey, secretKey,
		gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw, gw)
}

// RunTerraformSetup validates HCL, runs init + apply against gatewayURL in a temp dir,
// and returns flattened string outputs for CheckSpec {{var}} substitution.
func RunTerraformSetup(ctx context.Context, hcl, gatewayURL, region, accessKey, secretKey string) (map[string]string, error) {
	if err := ValidateTerraformHCL(hcl); err != nil {
		return nil, err
	}
	bin := DetectTerraformBin()
	if bin == "" {
		return nil, fmt.Errorf("terraform/tofu binary not found in PATH (set ARENA_TERRAFORM_BIN or install tofu/terraform)")
	}
	dir, err := os.MkdirTemp("", "aws-arena-tf-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	if err := os.WriteFile(filepath.Join(dir, "arena_provider.tf"), []byte(buildArenaProviderTF(gatewayURL, region, accessKey, secretKey)), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(hcl), 0o600); err != nil {
		return nil, err
	}

	run := func(timeout time.Duration, args ...string) (string, error) {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(cctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "TF_IN_AUTOMATION=1", "CHECKPOINT_DISABLE=1")
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		if err := cmd.Run(); err != nil {
			msg := strings.TrimSpace(errBuf.String())
			if msg == "" {
				msg = strings.TrimSpace(outBuf.String())
			}
			return "", fmt.Errorf("%s %s failed: %w: %s", filepath.Base(bin), strings.Join(args, " "), err, msg)
		}
		return outBuf.String(), nil
	}

	if _, err := run(2*time.Minute, "init", "-input=false", "-no-color"); err != nil {
		return nil, err
	}
	if _, err := run(3*time.Minute, "apply", "-auto-approve", "-input=false", "-no-color"); err != nil {
		return nil, err
	}
	outJSON, err := run(30*time.Second, "output", "-json")
	if err != nil {
		return map[string]string{}, nil
	}
	var parsed map[string]struct {
		Value any `json:"value"`
	}
	if err := json.Unmarshal([]byte(outJSON), &parsed); err != nil {
		return map[string]string{}, nil
	}
	vars := make(map[string]string, len(parsed))
	for k, v := range parsed {
		vars[k] = fmt.Sprint(v.Value)
	}
	return vars, nil
}
