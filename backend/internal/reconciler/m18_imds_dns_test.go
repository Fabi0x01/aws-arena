package reconciler

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
)

func TestM18IMDSLinkLocalRoutesAndSGOutputAllows(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "reconciler-m18-imds.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	store := ec2cp.NewStore(st)
	sid := "s-m18-sg"
	acct := "111111111111"
	_ = store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16", State: "available"})
	_ = store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24", RouterIP: "10.0.1.1"})

	fake := dockerctl.NewFakeClient()
	var capturedCmd string
	fake.WaitFn = func(_ context.Context, idOrName string) (int, error) {
		if spec, ok := fake.Containers[idOrName]; ok {
			capturedCmd = strings.Join(spec.Cmd, " ")
		}
		return 0, nil
	}
	r := New(fake, store, Config{RouterImage: "aws-arena/vpc-router:local"})

	// Even with restrictive empty-egress SG, link-local IMDSv2 and ECS task creds must be allowed on output.
	sgScript := r.BuildSGScript([]ec2cp.SecurityGroup{{ID: "sg-lockdown"}}, nil)
	for _, want := range []string{
		"nft add rule inet arena_sg output ip daddr 169.254.169.254 tcp dport 80 accept",
		"nft add rule inet arena_sg output ip daddr 169.254.170.2 tcp dport 80 accept",
	} {
		if !strings.Contains(sgScript, want) {
			t.Fatalf("expected %q in SG script:\n%s", want, sgScript)
		}
	}

	insts := []ec2cp.Instance{{ID: "i-1", VpcID: "vpc-1", SubnetID: "sub-1", State: "running", ContainerID: "ctr-1", PrivateIP: "10.0.1.10"}}
	if err := r.reconcileSGs(ctx, sid, nil, insts); err != nil {
		t.Fatalf("reconcileSGs: %v", err)
	}
	if capturedCmd == "" {
		t.Fatalf("expected sg-helper container run and waited")
	}
	for _, want := range []string{
		"ip route replace 169.254.169.254/32 via 10.0.1.1",
		"ip route replace 169.254.170.2/32 via 10.0.1.1",
		"nft add rule inet arena_sg output ip daddr 169.254.169.254 tcp dport 80 accept",
		"nft add rule inet arena_sg output ip daddr 169.254.170.2 tcp dport 80 accept",
	} {
		if !strings.Contains(capturedCmd, want) {
			t.Fatalf("expected %q in sg-helper cmd:\n%s", want, capturedCmd)
		}
	}
}

func TestM18DNSMasqDedupesAndDropsSelfCNAME(t *testing.T) {
	script := buildRoute53DNSScript([]Route53Record{
		{Name: "self.internal.", Type: "CNAME", Values: []string{"self.internal."}},
		{Name: "app.internal.", Type: "CNAME", Values: []string{"my-alb.alb.ingress.localhost."}},
		{Name: "app.internal.", Type: "CNAME", Values: []string{"duplicate.alb.ingress.localhost."}},
	})
	if strings.Contains(script, "cname=self.internal,self.internal") {
		t.Fatalf("self-CNAME should be dropped:\n%s", script)
	}
	if !strings.Contains(script, "cname=app.internal,my-alb.alb.ingress.localhost") {
		t.Fatalf("expected alias CNAME in script:\n%s", script)
	}
	if strings.Count(script, "cname=app.internal,") != 1 {
		t.Fatalf("expected duplicate CNAME for app.internal suppressed:\n%s", script)
	}
}
