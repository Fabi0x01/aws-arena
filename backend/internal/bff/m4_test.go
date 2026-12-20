package bff

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecr"
	"github.com/Fabi0x01/aws-arena/backend/internal/ecs"
	"github.com/Fabi0x01/aws-arena/backend/internal/eks"
	"github.com/Fabi0x01/aws-arena/backend/internal/elbv2"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/reconciler"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestM4BFFOverviewAndKubeconfig(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "bff-m4.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	ctx := context.Background()
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, "arn:aws:iam::111111111111:role/ArenaAdmin", "Admin", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	caller, _ := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", "arn:aws:iam::111111111111:role/ArenaAdmin", false)
	ec2Store := ec2cp.NewStore(d)
	rec := reconciler.New(fake, ec2Store, reconciler.Config{})
	ec2Svc := ec2cp.NewService(ec2Store, iamStore, eval, nil)
	elbSvc := elbv2.NewService(elbv2.NewStore(d), ec2Store, rec, fake)
	ecrSvc := ecr.NewService(ecr.NewStore(d), iamStore, eval, dir, "127.0.0.1:5000", func() string { return sess.ID })
	ecsSvc := ecs.NewService(ecs.NewStore(d), fake, ec2Store, rec, stsSvc, iamStore, eval, ecrSvc, elbSvc)
	eksSvc := eks.NewService(eks.NewStore(d), eks.NewFakeDriver(), fake, ec2Store, stsSvc)
	noopH := bffHandlerFunc(func(w http.ResponseWriter, _ *http.Request, _ *gateway.ParsedRequest, _ *sts.CallerIdentity) bool {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
		return true
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"ec2":                  ec2Svc,
		"elasticloadbalancing": elbSvc,
		"ecr":                  ecrSvc,
		"ecs":                  ecsSvc,
		"eks":                  eksSvc,
		"s3":                   noopH,
		"kms":                  noopH,
		"lambda":               noopH,
		"cloudtrail":           noopH,
	})

	_ = ecrSvc.Store().PutRepo(ctx, sess.ID, ecr.Repository{
		RepositoryArn: "arn:aws:ecr:us-east-1:111111111111:repository/app/web",
		RegistryId: "111111111111", RepositoryName: "app/web",
		RepositoryUri: "127.0.0.1:5000/111111111111/app/web",
		AccountID: "111111111111", Region: "us-east-1",
	})
	_ = ecsSvc.Store().Put(ctx, sess.ID, "111111111111", "us-east-1", "cluster", "arn:aws:ecs:us-east-1:111111111111:cluster/c1", ecs.Cluster{
		ClusterArn: "arn:aws:ecs:us-east-1:111111111111:cluster/c1", ClusterName: "c1", Status: "ACTIVE",
	})
	_ = eksSvc.Store().PutCluster(ctx, sess.ID, eks.Cluster{
		Name: "k1", Status: "ACTIVE", Endpoint: "https://127.0.0.1:64431", HostKubeconfig: "apiVersion: v1\n",
		AccountID: "111111111111", Region: "us-east-1",
	})

	h := New(Deps{
		Sessions: sm, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store,
		ECR: ecrSvc, ECS: ecsSvc, EKS: eksSvc, Gateway: gw,
		DefaultCaller: func(sid string) *sts.CallerIdentity {
			return caller
		},
	})

	for _, tc := range []struct {
		path string
		want string
	}{
		{"/api/console/ecr/overview", "app/web"},
		{"/api/console/ecs/overview", `"clusterName":"c1"`},
		{"/api/console/eks/overview", `"name":"k1"`},
		{"/api/console/eks/clusters/k1/kubeconfig", "get-token"},
		{"/api/console/eks/clusters/k1/workloads", "fake-control-plane"},
		{"/api/console/ecr/overview", `"lifecycle_policies"`},
		{"/api/console/ecs/overview", `"families"`},
		{"/api/console/eks/overview", `"addons"`},
		{"/api/console/eks/clusters/k1/pods/kube-system/coredns-1/logs?tail=50", "fake-logs kube-system/coredns-1"},
		{"/api/console/home", `"ecr_repositories":1`},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), tc.want) {
			t.Fatalf("%s expected 200 containing %q, got %d: %s", tc.path, tc.want, rr.Code, rr.Body.String())
		}
		if strings.Contains(tc.path, "kubeconfig") && strings.Contains(rr.Body.String(), "client-key-data") {
			t.Fatalf("kubeconfig must not contain static client-key-data: %s", rr.Body.String())
		}
	}
}

func TestM4BFFEKSGatedByIAM(t *testing.T) {
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "bff-m4-iam.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "aws-arena/aws-emulator:local")
	sm := arena.NewSessionManager(d, fake, emu, nil)
	ctx := context.Background()
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{AccountID: "111111111111", Regions: []string{"us-east-1"}})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	iamSvc := iam.NewService(iamStore, eval)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	eksSvc := eks.NewService(eks.NewStore(d), eks.NewFakeDriver(), fake, ec2Store, stsSvc)
	_ = eksSvc.Store().PutCluster(ctx, sess.ID, eks.Cluster{
		Name: "k1", Status: "ACTIVE", Endpoint: "https://127.0.0.1:64431",
		AccountID: "111111111111", Region: "us-east-1",
	})
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, d, map[string]gateway.ServiceHandler{
		"eks": eksSvc,
	})

	// Unauthorized caller (no eks:DescribeCluster).
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "NoEKS", iam.PolicyDoc{})
	noEKS, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", "arn:aws:iam::111111111111:role/NoEKS", false)
	if err != nil {
		t.Fatalf("SeedPrincipal NoEKS: %v", err)
	}
	// Authorized caller.
	_, _ = iamStore.CreateRole(ctx, sess.ID, "111111111111", "YesEKS", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, "arn:aws:iam::111111111111:role/YesEKS", "AllowEKS", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"eks:DescribeCluster"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sess.ID)
	yesEKS, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", "arn:aws:iam::111111111111:role/YesEKS", false)
	if err != nil {
		t.Fatalf("SeedPrincipal YesEKS: %v", err)
	}

	h := New(Deps{
		Sessions: sm, IAMStore: iamStore, STS: stsSvc, EC2Store: ec2Store,
		Gateway: gw, EKS: eksSvc,
	})

	for _, p := range []string{"/api/console/eks/clusters/k1/kubeconfig", "/api/console/eks/clusters/k1/workloads"} {
		reqDeny := httptest.NewRequest(http.MethodGet, p, nil)
		reqDeny.AddCookie(&http.Cookie{Name: "arena_console_ak", Value: noEKS.AccessKeyID})
		rrDeny := httptest.NewRecorder()
		h.ServeHTTP(rrDeny, reqDeny)
		if rrDeny.Code != http.StatusForbidden {
			t.Fatalf("%s expected 403 for NoEKS, got %d: %s", p, rrDeny.Code, rrDeny.Body.String())
		}

		reqAllow := httptest.NewRequest(http.MethodGet, p, nil)
		reqAllow.AddCookie(&http.Cookie{Name: "arena_console_ak", Value: yesEKS.AccessKeyID})
		rrAllow := httptest.NewRecorder()
		h.ServeHTTP(rrAllow, reqAllow)
		if rrAllow.Code != http.StatusOK {
			t.Fatalf("%s expected 200 for YesEKS, got %d: %s", p, rrAllow.Code, rrAllow.Body.String())
		}
	}
}
