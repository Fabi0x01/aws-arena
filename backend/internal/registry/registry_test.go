package registry

import (
	"path/filepath"
	"testing"
)

func TestRegistryLoadAndIsSupported(t *testing.T) {
	regPath := filepath.Join("..", "..", "..", "registry", "capabilities.yaml")
	reg, err := Load(regPath)
	if err != nil {
		t.Fatalf("Load(%s) unexpected error: %v", regPath, err)
	}

	cases := []struct {
		service string
		action  string
		want    bool
	}{
		{"iam", "CreateRole", true},
		{"ec2", "CreateVpc", true},
		{"s3", "PutObject", true},
		{"kms", "Encrypt", true},
		{"organizations", "CreateAccount", true},
		{"controltower", "EnableControl", true},
		{"lambda", "CreateFunction", true},
		{"elbv2", "CreateLoadBalancer", true},
		{"dynamodb", "CreateTable", true},
		{"sqs", "CreateQueue", true},
		{"kinesis", "PutRecord", true},
		{"rds", "CreateDBInstance", true},
		{"cloudtrail", "LookupEvents", true},
		{"ecr", "CreateRepository", true},
		{"ecs", "CreateCluster", true},
		{"eks", "CreateCluster", true},
		{"sagemaker", "CreateNotebookInstance", false},
		{"s3", "NonExistentOp", false},
	}
	for _, tc := range cases {
		got := reg.IsSupported(tc.service, tc.action)
		if got != tc.want {
			t.Errorf("IsSupported(%q, %q) = %v, want %v", tc.service, tc.action, got, tc.want)
		}
	}

	if len(reg.Services()) < 6 {
		t.Fatalf("expected at least 6 services, got %d", len(reg.Services()))
	}
	if _, err := reg.MarshalJSON(); err != nil {
		t.Fatalf("MarshalJSON() error: %v", err)
	}
}
