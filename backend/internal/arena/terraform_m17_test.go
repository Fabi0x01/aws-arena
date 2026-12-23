package arena

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestBuildArenaProviderTFEndpoints(t *testing.T) {
	gw := "http://127.0.0.1:4566"
	tf := buildArenaProviderTF(gw+"/", "us-west-2", "AKIA123", "SECRET456")

	if strings.Count(tf, "{") != strings.Count(tf, "}") {
		t.Fatalf("unbalanced braces in generated provider TF:\n%s", tf)
	}

	idx := strings.Index(tf, "endpoints {")
	if idx < 0 {
		t.Fatalf("missing endpoints block in:\n%s", tf)
	}
	rest := tf[idx+len("endpoints {"):]
	end := strings.Index(rest, "}")
	if end < 0 {
		t.Fatalf("unclosed endpoints block in:\n%s", tf)
	}
	block := rest[:end]

	lineRe := regexp.MustCompile(`^\s*([a-z0-9_]+)\s*=\s*"([^"]+)"\s*$`)
	got := make(map[string]string)
	for _, line := range strings.Split(block, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := lineRe.FindStringSubmatch(line)
		if len(m) != 3 {
			t.Fatalf("unexpected endpoint line: %q", line)
		}
		k, v := m[1], m[2]
		if _, dup := got[k]; dup {
			t.Fatalf("duplicate endpoint attribute %q", k)
		}
		if v != gw {
			t.Fatalf("endpoint %q = %q, want %q", k, v, gw)
		}
		got[k] = v
	}

	// Canonical Terraform AWS Provider v5/v6 endpoint attributes covering all 52 capabilities.yaml entries:
	// (vpc/vpce/ebs use ec2; elasticloadbalancing shares elbv2; dynamodbstreams has no TF endpoint attribute).
	want := []string{
		"ec2", "iam", "sts", "s3", "kms", "dynamodb", "sqs", "sns", "lambda",
		"elbv2", "ecr", "ecs", "eks", "logs", "ssm", "secretsmanager", "events",
		"kinesis", "apigateway",
		"route53", "cloudwatch", "rds", "elasticache", "autoscaling", "efs",
		"apigatewayv2", "cloudfront", "cloudformation", "cloudtrail",
		"configservice", "guardduty", "xray", "wafv2", "acm", "glue", "athena",
		"opensearch", "backup", "scheduler", "organizations", "controltower",
		"firehose", "sfn", "codecommit", "codebuild", "codepipeline", "cognitoidp",
	}
	for _, k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("missing expected endpoint attribute %q", k)
		}
	}

	// Guard against non-canonical aliases or bogus attribute names.
	forbidden := []string{
		"config", "eventbridge", "cloudwatchevents", "cloudwatchlogs",
		"stepfunctions", "states", "monitoring", "elasticfilesystem",
		"cognitoidentityprovider", "opensearchservice", "dynamodbstreams",
		"vpc", "vpce", "ebs", "es",
	}
	for _, bad := range forbidden {
		if _, ok := got[bad]; ok {
			t.Errorf("unexpected non-canonical or invalid endpoint attribute %q", bad)
		}
	}

	if len(got) != len(arenaTerraformEndpoints) {
		t.Fatalf("got %d endpoints, want %d (diff: %s)", len(got), len(arenaTerraformEndpoints), fmt.Sprintf("%v", got))
	}
}
