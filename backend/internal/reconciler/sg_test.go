package reconciler

import (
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
