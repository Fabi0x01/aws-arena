package reconciler

import (
	"context"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestBuildSGScriptStatefulAndDynamicSGToSGSets(t *testing.T) {
	r := New(dockerctl.NewFakeClient(), nil, Config{})
	sgs := []ec2cp.SecurityGroup{{
		ID: "sg-app",
		Ingress: []ec2cp.SGRule{
			{Protocol: "tcp", FromPort: 8080, ToPort: 8080, SourceSecurityGroupID: "sg-web"},
		},
		Egress: []ec2cp.SGRule{
			{Protocol: "-1", CidrIP: "0.0.0.0/0"},
		},
	}}
	script := r.BuildSGScript(sgs, map[string][]string{"sg-web": {"10.0.1.10", "10.0.1.11"}})

	idxCT := strings.Index(script, "ct state established,related accept")
	idxSet := strings.Index(script, "add set inet arena_sg sg_web")
	idxMember := strings.Index(script, "10.0.1.10")
	if idxCT < 0 {
		t.Fatalf("expected stateful conntrack rule first:\n%s", script)
	}
	if idxSet < 0 || idxMember < 0 {
		t.Fatalf("expected dynamic nft set for sg-web with member IPs:\n%s", script)
	}
	if !strings.Contains(script, "ip saddr @sg_web tcp dport 8080 accept") {
		t.Fatalf("expected SG-to-SG match rule:\n%s", script)
	}
}

func TestReconcileSGWaitsBeforeRemoveAndHandlesEmptySG(t *testing.T) {
	fake := dockerctl.NewFakeClient()
	r := New(fake, nil, Config{RouterImage: "aws-arena/vpc-router:local"})
	insts := []ec2cp.Instance{{ID: "i-1", State: "running", ContainerID: "ctr-1", PrivateIP: "10.0.1.10"}}
	if err := r.reconcileSGs(context.Background(), "s-1", nil, insts); err != nil {
		t.Fatalf("reconcileSGs: %v", err)
	}
	if len(fake.Waited) != 1 || fake.Waited[0] != "aws-arena-sg-helper-i-1" {
		t.Fatalf("expected WaitContainer called for sg-helper even with 0 SGs, got waited=%v", fake.Waited)
	}
	// Verify injectable SG CIDR is skipped.
	bad := r.BuildSGScript([]ec2cp.SecurityGroup{{
		ID:      "sg-bad",
		Ingress: []ec2cp.SGRule{{Protocol: "tcp", FromPort: 80, ToPort: 80, CidrIP: "0.0.0.0/0; id"}},
	}}, nil)
	if strings.Contains(bad, "; id") {
		t.Fatalf("command injection leaked into SG script:\n%s", bad)
	}
}
