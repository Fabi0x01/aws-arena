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
	tfTopBlockRe   = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)(?:\s+"([^"]*)")?(?:\s+"([^"]*)")?\s*\{$`)
	tfResDataRe    = regexp.MustCompile(`(?is)\b(resource|data)\s+"([^"]+)"`)
	tfAnyForbidRe  = regexp.MustCompile(`(?is)\b(module|provider|provisioner|backend|cloud)\s*(?:\{|")`)
	tfDangerousFn  = regexp.MustCompile(`(?i)\b(file|filebase64|filebase64sha256|filebase64sha512|fileexists|fileset|filemd5|filesha1|filesha256|filesha512|templatefile|template_dir|abspath|pathexpand)\s*\(`)
	tfTerraformBlk = regexp.MustCompile(`(?is)\bterraform\s*\{`)
	tfHeredocStart = regexp.MustCompile(`^<<-?([A-Za-z_][A-Za-z0-9_]*)\r?\n`)
	tfFileAttrRe   = regexp.MustCompile(`(?i)\bsource_code_file\s*=`)
	tfResFileAttr  = map[string]*regexp.Regexp{
		"aws_s3_object":            regexp.MustCompile(`(?i)\bsource\s*=`),
		"aws_s3_bucket_object":     regexp.MustCompile(`(?i)\bsource\s*=`),
		"aws_lambda_function":      regexp.MustCompile(`(?i)\bfilename\s*=`),
		"aws_lambda_layer_version": regexp.MustCompile(`(?i)\bfilename\s*=`),
	}
)

// stripHCLCommentsAndHeredocs removes #..., //... and /*...*/ comments outside strings,
// replaces heredoc bodies with empty quoted strings so braces/quotes inside heredocs
// cannot desync top-level block parsing, and returns all raw heredoc bodies so their
// template interpolations can be validated. Returns an error on unclosed heredocs.
func stripHCLCommentsAndHeredocs(src string) (string, []string, error) {
	var b strings.Builder
	var heredocs []string
	b.Grow(len(src))
	inStr := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr {
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '<' && i+1 < len(src) && src[i+1] == '<' {
			if m := tfHeredocStart.FindStringSubmatch(src[i:]); len(m) == 2 {
				marker := m[1]
				bodyStart := i + len(m[0])
				pos := bodyStart
				closed := false
				for pos < len(src) {
					endLine := strings.IndexByte(src[pos:], '\n')
					var line string
					var next int
					if endLine < 0 {
						line = src[pos:]
						next = len(src)
					} else {
						line = src[pos : pos+endLine]
						next = pos + endLine + 1
					}
					if strings.TrimSpace(strings.TrimSuffix(line, "\r")) == marker {
						heredocs = append(heredocs, src[bodyStart:pos])
						i = next - 1
						closed = true
						b.WriteString(`""` + "\n")
						break
					}
					pos = next
				}
				if !closed {
					return "", nil, fmt.Errorf("unclosed HCL heredoc marker %q", marker)
				}
				continue
			}
		}
		if c == '"' {
			inStr = true
			b.WriteByte(c)
			continue
		}
		if c == '#' || (c == '/' && i+1 < len(src) && src[i+1] == '/') {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				b.WriteByte('\n')
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			i++
			continue
		}
		b.WriteByte(c)
	}
	return b.String(), heredocs, nil
}

// validateHeredocTemplates inspects unescaped HCL template interpolations (${...})
// and directives (%{...}) inside a heredoc body against forbidden filesystem/template functions.
// Escaped sequences ($${...}, %%{...}) are treated as literal text.
func validateHeredocTemplates(body string) error {
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c != '$' && c != '%' {
			continue
		}
		runStart := i
		for i < len(body) && body[i] == c {
			i++
		}
		runLen := i - runStart
		if i >= len(body) || body[i] != '{' {
			// No opening brace after the run; step back one because loop increments i.
			i--
			continue
		}
		if runLen%2 == 0 {
			// Escaped literal ($${, %%{, $$$${, etc.).
			continue
		}
		// Unescaped template expression starts after '{'.
		exprStart := i + 1
		depth := 1
		inStr := false
		j := exprStart
		for j < len(body) && depth > 0 {
			ch := body[j]
			if inStr {
				if ch == '\\' && j+1 < len(body) {
					j++
				} else if ch == '"' {
					inStr = false
				}
			} else {
				switch ch {
				case '"':
					inStr = true
				case '{':
					depth++
				case '}':
					depth--
				}
			}
			j++
		}
		if depth != 0 {
			if m := tfDangerousFn.FindStringSubmatch(body[exprStart:]); len(m) >= 2 {
				return fmt.Errorf("forbidden Terraform filesystem function %q in heredoc template", strings.ToLower(m[1]))
			}
			return fmt.Errorf("unclosed HCL template expression in heredoc")
		}
		expr := body[exprStart : j-1]
		if m := tfDangerousFn.FindStringSubmatch(expr); len(m) >= 2 {
			return fmt.Errorf("forbidden Terraform filesystem function %q in heredoc template", strings.ToLower(m[1]))
		}
		i = j - 1
	}
	return nil
}

// ValidateTerraformHCL enforces a strict allowlist for scenario Terraform HCL:
// only variable, locals, output, and aws_* resource/data blocks are allowed.
// Rejects modules, custom providers, terraform/backend/cloud blocks, provisioners,
// and filesystem/template functions (including inside heredoc templates).
func ValidateTerraformHCL(hcl string) error {
	if strings.TrimSpace(hcl) == "" {
		return fmt.Errorf("terraform_hcl is empty")
	}
	stripped, heredocs, err := stripHCLCommentsAndHeredocs(hcl)
	if err != nil {
		return err
	}
	if tfTerraformBlk.MatchString(stripped) {
		return fmt.Errorf("forbidden terraform configuration block (managed automatically by AWS Arena)")
	}
	if m := tfAnyForbidRe.FindStringSubmatch(stripped); len(m) >= 2 {
		return fmt.Errorf("forbidden Terraform keyword %q", strings.ToLower(m[1]))
	}
	if m := tfDangerousFn.FindStringSubmatch(stripped); len(m) >= 2 {
		return fmt.Errorf("forbidden Terraform filesystem function %q", strings.ToLower(m[1]))
	}
	if tfFileAttrRe.MatchString(stripped) {
		return fmt.Errorf("forbidden Terraform host-file attribute \"source_code_file\"")
	}
	for _, body := range heredocs {
		if err := validateHeredocTemplates(body); err != nil {
			return err
		}
	}
	for _, m := range tfResDataRe.FindAllStringSubmatch(stripped, -1) {
		if len(m) >= 3 && !strings.HasPrefix(m[2], "aws_") {
			return fmt.Errorf("forbidden Terraform %s type %q (only aws_* allowed)", strings.ToLower(m[1]), m[2])
		}
	}
	// Walk top-level blocks (brace depth 0) using blockStart so multiline headers cannot bypass allowlist.
	depth := 0
	inStr := false
	blockStart := 0
	curResType := ""
	curResBodyStart := 0
	for i := 0; i < len(stripped); i++ {
		c := stripped[i]
		if inStr {
			if c == '\\' && i+1 < len(stripped) {
				i++
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			continue
		}
		if c == '{' {
			if depth == 0 {
				rawHeader := strings.Join(strings.Fields(stripped[blockStart:i+1]), " ")
				m := tfTopBlockRe.FindStringSubmatch(rawHeader)
				if len(m) < 2 {
					return fmt.Errorf("invalid or disallowed top-level Terraform block header %q", rawHeader)
				}
				kind := m[1]
				lbl1 := m[2]
				curResType = ""
				switch kind {
				case "variable", "locals", "output":
				case "resource", "data":
					if !strings.HasPrefix(lbl1, "aws_") {
						return fmt.Errorf("forbidden Terraform %s type %q (only aws_* allowed)", kind, lbl1)
					}
					if kind == "resource" {
						curResType = strings.ToLower(lbl1)
						curResBodyStart = i + 1
					}
				default:
					return fmt.Errorf("forbidden top-level Terraform block %q", kind)
				}
			}
			depth++
		} else if c == '}' && depth > 0 {
			depth--
			if depth == 0 {
				if re, ok := tfResFileAttr[curResType]; ok && re.MatchString(stripped[curResBodyStart:i]) {
					return fmt.Errorf("forbidden Terraform host-file attribute in %s", curResType)
				}
				curResType = ""
				blockStart = i + 1
			}
		}
	}
	if depth != 0 {
		return fmt.Errorf("unbalanced braces in Terraform HCL")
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

// arenaTerraformEndpoints lists canonical Terraform AWS Provider (v5/v6) endpoints block keys
// covering every supported AWS Arena service in registry/capabilities.yaml.
// (vpc/vpce/ebs route through ec2; elasticloadbalancing shares elbv2; dynamodbstreams has no TF endpoint attribute.)
var arenaTerraformEndpoints = []string{
	"accessanalyzer",
	"account",
	"acm",
	"acmpca",
	"apigateway",
	"apigatewayv2",
	"appconfig",
	"appconfigdata",
	"applicationautoscaling",
	"appsync",
	"athena",
	"autoscaling",
	"backup",
	"batch",
	"bedrock",
	"bedrockruntime",
	"billing",
	"budgets",
	"ce",
	"cloudformation",
	"cloudfront",
	"cloudhsmv2",
	"cloudtrail",
	"cloudwatch",
	"codeartifact",
	"codebuild",
	"codecommit",
	"codedeploy",
	"codepipeline",
	"cognitoidentity",
	"cognitoidp",
	"configservice",
	"controltower",
	"cur",
	"datasync",
	"dms",
	"docdb",
	"dynamodb",
	"ec2",
	"ecr",
	"ecs",
	"efs",
	"eks",
	"elasticache",
	"elasticbeanstalk",
	"elbv2",
	"events",
	"firehose",
	"freetier",
	"globalaccelerator",
	"glue",
	"guardduty",
	"iam",
	"identitystore",
	"iot",
	"iotdata",
	"kafka",
	"kinesis",
	"kinesisanalyticsv2",
	"kms",
	"lakeformation",
	"lambda",
	"logs",
	"memorydb",
	"mq",
	"neptune",
	"networkfirewall",
	"opensearch",
	"organizations",
	"pipes",
	"pricing",
	"ram",
	"rds",
	"redshift",
	"redshiftdata",
	"resourcegroups",
	"resourcegroupstaggingapi",
	"route53",
	"route53resolver",
	"s3",
	"s3tables",
	"scheduler",
	"secretsmanager",
	"securityhub",
	"servicecatalog",
	"servicediscovery",
	"ses",
	"sesv2",
	"sfn",
	"sns",
	"sqs",
	"ssm",
	"ssoadmin",
	"sts",
	"swf",
	"transfer",
	"verifiedpermissions",
	"wafv2",
	"xray",
}

func buildArenaProviderTF(gatewayURL, region, accessKey, secretKey string) string {
	gw := strings.TrimRight(gatewayURL, "/")
	if gw == "" {
		gw = "http://127.0.0.1:4566"
	}
	if region == "" {
		region = "us-east-1"
	}
	var ep strings.Builder
	for _, svc := range arenaTerraformEndpoints {
		fmt.Fprintf(&ep, "    %-14s = %q\n", svc, gw)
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
%s  }
}
`, region, accessKey, secretKey, ep.String())
}

// RunTerraformSetup validates HCL, runs init + apply against gatewayURL in a temp dir
// with a scrubbed environment, and returns flattened string outputs for CheckSpec substitution.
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

	safeEnv := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + dir,
		"TMPDIR=" + dir,
		"TF_IN_AUTOMATION=1",
		"CHECKPOINT_DISABLE=1",
	}
	if cache := os.Getenv("TF_PLUGIN_CACHE_DIR"); cache != "" {
		safeEnv = append(safeEnv, "TF_PLUGIN_CACHE_DIR="+cache)
	}

	run := func(timeout time.Duration, args ...string) (string, error) {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		cmd := exec.CommandContext(cctx, bin, args...)
		cmd.Dir = dir
		cmd.Env = safeEnv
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

	initArgs := []string{"init", "-backend=false", "-get=false", "-input=false", "-no-color"}
	if pluginDir := strings.TrimSpace(os.Getenv("ARENA_TF_PLUGIN_DIR")); pluginDir != "" {
		initArgs = append(initArgs, "-plugin-dir="+pluginDir)
	}
	if _, err := run(2*time.Minute, initArgs...); err != nil {
		return nil, err
	}
	if _, err := run(3*time.Minute, "apply", "-auto-approve", "-input=false", "-no-color"); err != nil {
		return nil, err
	}
	outJSON, err := run(30*time.Second, "output", "-json")
	if err != nil {
		return nil, fmt.Errorf("terraform output failed: %w", err)
	}
	if strings.TrimSpace(outJSON) == "" {
		return map[string]string{}, nil
	}
	var parsed map[string]struct {
		Value any `json:"value"`
	}
	if err := json.Unmarshal([]byte(outJSON), &parsed); err != nil {
		return nil, fmt.Errorf("parse terraform output JSON: %w", err)
	}
	vars := make(map[string]string, len(parsed))
	for k, v := range parsed {
		vars[k] = fmt.Sprint(v.Value)
	}
	return vars, nil
}
