package eks

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupEKS(t *testing.T) (*Service, *FakeDriver, *sts.Service, *sts.CallerIdentity, *sts.CallerIdentity) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "eks.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	fakeDocker := dockerctl.NewFakeClient()
	ec2Store := ec2cp.NewStore(d)
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	fakeDriver := NewFakeDriver()
	svc := NewService(NewStore(d), fakeDriver, fakeDocker, ec2Store, stsSvc)
	svc.SetIAM(eval)

	ctx := context.Background()
	sid := "s-eks-1"
	acct := "111111111111"
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "vpc", "vpc-1", ec2cp.VPC{ID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.0.0/16"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "subnet", "sub-1", ec2cp.Subnet{ID: "sub-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1", CidrBlock: "10.0.1.0/24"})
	_ = ec2Store.Put(ctx, sid, acct, "us-east-1", "sg", "sg-1", ec2cp.SecurityGroup{ID: "sg-1", VpcID: "vpc-1", AccountID: acct, Region: "us-east-1"})

	admin, _ := stsSvc.SeedPrincipal(ctx, sid, acct, "arn:aws:iam::"+acct+":role/ArenaAdmin", false)
	_, _ = iamStore.CreateRole(ctx, sid, acct, "EksOperator", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Principal: map[string]any{"AWS": "*"}, Action: iam.StringOrSlice{"sts:AssumeRole"}}},
	})
	opCaller, err := stsSvc.AssumeRoleInternal(ctx, admin, "arn:aws:iam::"+acct+":role/EksOperator", "op-sess", "", "", 3600)
	if err != nil {
		t.Fatalf("AssumeRoleInternal: %v", err)
	}
	return svc, fakeDriver, stsSvc, admin, opCaller
}

func callEKS(svc *Service, caller *sts.CallerIdentity, method, path string, body any) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	gateway.SignRequestV4(req, raw, caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "eks", time.Now().UTC())
	p, err := gateway.ClassifyRequest(req, raw)
	if err != nil {
		panic(err)
	}
	rr := httptest.NewRecorder()
	svc.HandleAWS(rr, req, p, caller)
	return rr
}

func mintEKSToken(cluster string, caller *sts.CallerIdentity) string {
	now := time.Now().UTC()
	ad := now.Format("20060102T150405Z")
	ds := now.Format("20060102")
	q := url.Values{}
	q.Set("Action", "GetCallerIdentity")
	q.Set("Version", "2011-06-15")
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", caller.AccessKeyID+"/"+ds+"/us-east-1/sts/aws4_request")
	q.Set("X-Amz-Date", ad)
	q.Set("X-Amz-Expires", "60")
	q.Set("X-Amz-SignedHeaders", "host;x-k8s-aws-id")
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		q.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var qp []string
	esc := func(s string) string {
		e := url.QueryEscape(s)
		return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(e, "+", "%20"), "*", "%2A"), "%7E", "~")
	}
	for _, k := range keys {
		qp = append(qp, esc(k)+"="+esc(q.Get(k)))
	}
	emptyHash := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	canonReq := "GET\n/\n" + strings.Join(qp, "&") + "\nhost:sts.us-east-1.amazonaws.com\nx-k8s-aws-id:" + cluster + "\n\nhost;x-k8s-aws-id\n" + emptyHash
	sum := sha256.Sum256([]byte(canonReq))
	scope := ds + "/us-east-1/sts/aws4_request"
	s2s := "AWS4-HMAC-SHA256\n" + ad + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	hmacS := func(k []byte, d string) []byte {
		h := hmac.New(sha256.New, k)
		h.Write([]byte(d))
		return h.Sum(nil)
	}
	ksig := hmacS(hmacS(hmacS(hmacS([]byte("AWS4"+caller.SecretAccessKey), ds), "us-east-1"), "sts"), "aws4_request")
	q.Set("X-Amz-Signature", hex.EncodeToString(hmacS(ksig, s2s)))
	rawURL := "https://sts.us-east-1.amazonaws.com/?" + q.Encode()
	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(rawURL))
}

func reviewTokenWithSecret(svc *Service, sid, cluster, secret, tok string) (bool, []string) {
	body, _ := json.Marshal(map[string]any{
		"apiVersion": "authentication.k8s.io/v1",
		"kind":       "TokenReview",
		"spec":       map[string]string{"token": tok},
	})
	path := "/internal/eks/authenticate/" + url.PathEscape(sid) + "/" + url.PathEscape(cluster)
	if secret != "" {
		path += "/" + url.PathEscape(secret)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	rr := httptest.NewRecorder()
	svc.HandleTokenReview(rr, req)
	var out struct {
		Status struct {
			Authenticated bool `json:"authenticated"`
			User          struct {
				Groups []string `json:"groups"`
			} `json:"user"`
		} `json:"status"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return out.Status.Authenticated, out.Status.User.Groups
}

func reviewToken(svc *Service, sid, cluster, tok string) (bool, []string) {
	cl, ok, _ := svc.Store().GetCluster(context.Background(), sid, "111111111111", "us-east-1", cluster)
	secret := ""
	if ok {
		secret = cl.WebhookSecret
	}
	return reviewTokenWithSecret(svc, sid, cluster, secret, tok)
}

func TestEKSClusterAccessEntriesTokenReviewAndStopSession(t *testing.T) {
	svc, fakeDriver, _, admin, opCaller := setupEKS(t)
	ctx := context.Background()
	acct := admin.AccountID

	// Create cluster (default bootstrap creator admin = true).
	cr := callEKS(svc, admin, http.MethodPost, "/clusters", map[string]any{
		"name":    "demo-eks",
		"roleArn": "arn:aws:iam::" + acct + ":role/ArenaAdmin",
		"resourcesVpcConfig": map[string]any{
			"subnetIds":        []string{"sub-1"},
			"securityGroupIds": []string{"sg-1"},
		},
	})
	if cr.Code != http.StatusOK || !strings.Contains(cr.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("CreateCluster failed: %d %s", cr.Code, cr.Body.String())
	}

	// Creator is automatically authenticated with system:masters (test both query and path webhook routing).
	okAdmin, grpAdmin := reviewToken(svc, admin.SessionID, "demo-eks", mintEKSToken("demo-eks", admin))
	if !okAdmin || !strings.Contains(strings.Join(grpAdmin, ","), "system:masters") {
		t.Fatalf("expected creator authenticated as system:masters, got ok=%v groups=%v", okAdmin, grpAdmin)
	}
	clRec, _, _ := svc.Store().GetCluster(ctx, admin.SessionID, acct, "us-east-1", "demo-eks")
	pathBody, _ := json.Marshal(map[string]any{
		"apiVersion": "authentication.k8s.io/v1",
		"kind":       "TokenReview",
		"spec":       map[string]string{"token": mintEKSToken("demo-eks", admin)},
	})
	pathReq := httptest.NewRequest(http.MethodPost, "/internal/eks/authenticate/"+admin.SessionID+"/demo-eks/"+clRec.WebhookSecret, bytes.NewReader(pathBody))
	pathRR := httptest.NewRecorder()
	svc.HandleTokenReview(pathRR, pathReq)
	var pathOut struct {
		Status struct {
			Authenticated bool `json:"authenticated"`
		} `json:"status"`
	}
	_ = json.Unmarshal(pathRR.Body.Bytes(), &pathOut)
	if !pathOut.Status.Authenticated {
		t.Fatalf("expected path-based TokenReview authenticated, got %s", pathRR.Body.String())
	}

	// Assumed EksOperator WITHOUT Access Entry must be rejected.
	if okOp, _ := reviewToken(svc, opCaller.SessionID, "demo-eks", mintEKSToken("demo-eks", opCaller)); okOp {
		t.Fatalf("expected EksOperator rejected before CreateAccessEntry")
	}

	// Create Nodegroup.
	ng := callEKS(svc, admin, http.MethodPost, "/clusters/demo-eks/node-groups", map[string]any{
		"nodegroupName": "ng-1",
		"nodeRole":      "arn:aws:iam::" + acct + ":role/ArenaAdmin",
		"subnets":       []string{"sub-1"},
	})
	if ng.Code != http.StatusOK {
		t.Fatalf("CreateNodegroup failed: %d %s", ng.Code, ng.Body.String())
	}

	// Create Access Entry for base IAM role ARN (matching canonicalized assumed-role STS ARN!).
	opRoleARN := "arn:aws:iam::" + acct + ":role/EksOperator"
	ae := callEKS(svc, admin, http.MethodPost, "/clusters/demo-eks/access-entries", map[string]any{
		"principalArn": opRoleARN,
	})
	if ae.Code != http.StatusOK {
		t.Fatalf("CreateAccessEntry failed: %d %s", ae.Code, ae.Body.String())
	}
	adminPolARN := "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy"
	assoc := callEKS(svc, admin, http.MethodPost, "/clusters/demo-eks/access-entries/"+url.PathEscape(opRoleARN)+"/access-policies", map[string]any{
		"policyArn":   adminPolARN,
		"accessScope": map[string]any{"type": "cluster"},
	})
	if assoc.Code != http.StatusOK {
		t.Fatalf("AssociateAccessPolicy failed: %d %s", assoc.Code, assoc.Body.String())
	}

	// Now assumed-role EksOperator authenticates cleanly with system:masters!
	okOp2, grpOp2 := reviewToken(svc, opCaller.SessionID, "demo-eks", mintEKSToken("demo-eks", opCaller))
	if !okOp2 || !strings.Contains(strings.Join(grpOp2, ","), "system:masters") {
		t.Fatalf("expected assumed-role EksOperator authenticated as system:masters, got ok=%v groups=%v", okOp2, grpOp2)
	}

	// Disassociate policy using %2F-escaped policyArn -> still authenticated, no system:masters.
	dis := callEKS(svc, admin, http.MethodDelete, "/clusters/demo-eks/access-entries/"+url.PathEscape(opRoleARN)+"/access-policies/"+url.PathEscape(adminPolARN), nil)
	if dis.Code != http.StatusOK {
		t.Fatalf("DisassociateAccessPolicy failed: %d %s", dis.Code, dis.Body.String())
	}
	okOp3, grpOp3 := reviewToken(svc, opCaller.SessionID, "demo-eks", mintEKSToken("demo-eks", opCaller))
	if !okOp3 || strings.Contains(strings.Join(grpOp3, ","), "system:masters") {
		t.Fatalf("expected system:masters revoked after DisassociateAccessPolicy, got ok=%v groups=%v", okOp3, grpOp3)
	}

	// DeleteAccessEntry -> rejected again.
	delAE := callEKS(svc, admin, http.MethodDelete, "/clusters/demo-eks/access-entries/"+url.PathEscape(opRoleARN), nil)
	if delAE.Code != http.StatusOK {
		t.Fatalf("DeleteAccessEntry failed: %d %s", delAE.Code, delAE.Body.String())
	}
	if okOp4, _ := reviewToken(svc, opCaller.SessionID, "demo-eks", mintEKSToken("demo-eks", opCaller)); okOp4 {
		t.Fatalf("expected EksOperator rejected after DeleteAccessEntry")
	}

	// StopSession deletes kind cluster cleanly.
	if err := svc.StopSession(ctx, admin.SessionID); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if len(fakeDriver.Clusters) != 0 {
		t.Fatalf("expected 0 kind clusters after StopSession, got %v", fakeDriver.Clusters)
	}

	// Helper sanity check: patchAPIServerManifest is idempotent.
	m := "spec:\n  containers:\n  - command:\n    - kube-apiserver\n    - --bind-address=0.0.0.0\n"
	p1 := patchAPIServerManifest(m)
	p2 := patchAPIServerManifest(p1)
	if !strings.Contains(p1, "--authentication-token-webhook-config-file=/etc/kubernetes/pki/arena-webhook.yaml") || !strings.Contains(p1, "--authentication-token-webhook-version=v1") || p1 != p2 {
		t.Fatalf("unexpected patchAPIServerManifest result:\n%s", p1)
	}
}

func TestEKSRemediationSecurityChecks(t *testing.T) {
	svc, _, _, admin, opCaller := setupEKS(t)
	ctx := context.Background()
	acct := admin.AccountID

	cr := callEKS(svc, admin, http.MethodPost, "/clusters", map[string]any{
		"name":    "sec-eks",
		"roleArn": "arn:aws:iam::" + acct + ":role/ArenaAdmin",
		"resourcesVpcConfig": map[string]any{
			"subnetIds":        []string{"sub-1"},
			"securityGroupIds": []string{"sg-1"},
		},
	})
	if cr.Code != http.StatusOK {
		t.Fatalf("CreateCluster failed: %d %s", cr.Code, cr.Body.String())
	}

	// Wrong or missing webhookSecret must be rejected.
	if ok, _ := reviewTokenWithSecret(svc, admin.SessionID, "sec-eks", "", mintEKSToken("sec-eks", admin)); ok {
		t.Fatalf("expected missing webhookSecret rejected")
	}
	if ok, _ := reviewTokenWithSecret(svc, admin.SessionID, "sec-eks", "wrong-secret", mintEKSToken("sec-eks", admin)); ok {
		t.Fatalf("expected wrong webhookSecret rejected")
	}

	// Inactive session must be rejected.
	svc.SetActiveSessionFunc(func() string { return "other-session" })
	if ok, _ := reviewToken(svc, admin.SessionID, "sec-eks", mintEKSToken("sec-eks", admin)); ok {
		t.Fatalf("expected inactive session rejected")
	}
	svc.SetActiveSessionFunc(func() string { return admin.SessionID })

	// CreateAccessEntry rejects system:masters in kubernetesGroups and newlines in username/principalArn.
	opRoleARN := "arn:aws:iam::" + acct + ":role/EksOperator"
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries", map[string]any{
		"principalArn":     opRoleARN,
		"kubernetesGroups": []string{"system:masters"},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected system:masters group rejected, got %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries", map[string]any{
		"principalArn": opRoleARN,
		"username":     "bad\nuser",
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected newline username rejected, got %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries", map[string]any{
		"principalArn": opRoleARN + "\ninjected",
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected newline principalArn rejected, got %d %s", r.Code, r.Body.String())
	}

	// Valid access entry + namespace-scope validation.
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries", map[string]any{
		"principalArn": opRoleARN,
	}); r.Code != http.StatusOK {
		t.Fatalf("CreateAccessEntry failed: %d %s", r.Code, r.Body.String())
	}
	adminPolARN := "arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy"
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries/"+url.PathEscape(opRoleARN)+"/access-policies", map[string]any{
		"policyArn":   adminPolARN,
		"accessScope": map[string]any{"type": "namespace", "namespaces": []string{}},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected empty namespaces rejected, got %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries/"+url.PathEscape(opRoleARN)+"/access-policies", map[string]any{
		"policyArn":   adminPolARN,
		"accessScope": map[string]any{"type": "namespace", "namespaces": []string{"BAD_NS!"}},
	}); r.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid namespace rejected, got %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodPost, "/clusters/sec-eks/access-entries/"+url.PathEscape(opRoleARN)+"/access-policies", map[string]any{
		"policyArn":   adminPolARN,
		"accessScope": map[string]any{"type": "namespace", "namespaces": []string{"team-a"}},
	}); r.Code != http.StatusOK {
		t.Fatalf("namespace-scoped AssociateAccessPolicy failed: %d %s", r.Code, r.Body.String())
	}
	okOp, grpOp := reviewToken(svc, opCaller.SessionID, "sec-eks", mintEKSToken("sec-eks", opCaller))
	if !okOp || strings.Contains(strings.Join(grpOp, ","), "system:masters") {
		t.Fatalf("namespace-scoped ClusterAdminPolicy must NOT grant system:masters, got ok=%v groups=%v", okOp, grpOp)
	}

	// GetClusterKubeconfig returns IAM exec-plugin YAML and never static client key/cert.
	kc, _, _, err := svc.GetClusterKubeconfig(ctx, admin.SessionID, acct, "sec-eks")
	if err != nil {
		t.Fatalf("GetClusterKubeconfig: %v", err)
	}
	if !strings.Contains(kc, "get-token") || !strings.Contains(kc, "command: aws") {
		t.Fatalf("expected exec-plugin kubeconfig, got:\n%s", kc)
	}
	if strings.Contains(kc, "client-key-data") || strings.Contains(kc, "client-certificate-data") {
		t.Fatalf("kubeconfig must not leak static client cert/key:\n%s", kc)
	}
}

func TestEKSFargateProfilesAndPodIdentity(t *testing.T) {
	svc, _, _, admin, _ := setupEKS(t)
	acct := admin.AccountID
	roleARN := "arn:aws:iam::" + acct + ":role/ArenaAdmin"

	if r := callEKS(svc, admin, http.MethodPost, "/clusters", map[string]any{
		"name":    "fp-eks",
		"roleArn": roleARN,
		"resourcesVpcConfig": map[string]any{
			"subnetIds":        []string{"sub-1"},
			"securityGroupIds": []string{"sg-1"},
		},
	}); r.Code != http.StatusOK {
		t.Fatalf("CreateCluster: %d %s", r.Code, r.Body.String())
	}

	// Fargate Profile CRUD.
	fpCreate := callEKS(svc, admin, http.MethodPost, "/clusters/fp-eks/fargate-profiles", map[string]any{
		"fargateProfileName":  "fp-batch",
		"podExecutionRoleArn": roleARN,
		"subnets":             []string{"sub-1"},
		"selectors":           []map[string]any{{"namespace": "batch"}},
	})
	if fpCreate.Code != http.StatusOK || !strings.Contains(fpCreate.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("CreateFargateProfile: %d %s", fpCreate.Code, fpCreate.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodGet, "/clusters/fp-eks/fargate-profiles", nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "fp-batch") {
		t.Fatalf("ListFargateProfiles: %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodGet, "/clusters/fp-eks/fargate-profiles/fp-batch", nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "batch") {
		t.Fatalf("DescribeFargateProfile: %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodDelete, "/clusters/fp-eks/fargate-profiles/fp-batch", nil); r.Code != http.StatusOK {
		t.Fatalf("DeleteFargateProfile: %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodGet, "/clusters/fp-eks/fargate-profiles", nil); strings.Contains(r.Body.String(), "fp-batch") {
		t.Fatalf("expected fp-batch deleted: %s", r.Body.String())
	}

	// Pod Identity Association CRUD.
	piCreate := callEKS(svc, admin, http.MethodPost, "/clusters/fp-eks/pod-identity-associations", map[string]any{
		"namespace":      "payments",
		"serviceAccount": "pay-sa",
		"roleArn":        roleARN,
	})
	if piCreate.Code != http.StatusOK {
		t.Fatalf("CreatePodIdentityAssociation: %d %s", piCreate.Code, piCreate.Body.String())
	}
	var piResp struct {
		Association PodIdentityAssociation `json:"association"`
	}
	_ = json.Unmarshal(piCreate.Body.Bytes(), &piResp)
	if piResp.Association.AssociationId == "" {
		t.Fatalf("missing associationId: %s", piCreate.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodGet, "/clusters/fp-eks/pod-identity-associations", nil); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "pay-sa") {
		t.Fatalf("ListPodIdentityAssociations: %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodGet, "/clusters/fp-eks/pod-identity-associations/"+piResp.Association.AssociationId, nil); r.Code != http.StatusOK {
		t.Fatalf("DescribePodIdentityAssociation: %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodDelete, "/clusters/fp-eks/pod-identity-associations/"+piResp.Association.AssociationId, nil); r.Code != http.StatusOK {
		t.Fatalf("DeletePodIdentityAssociation: %d %s", r.Code, r.Body.String())
	}
	if r := callEKS(svc, admin, http.MethodGet, "/clusters/fp-eks/pod-identity-associations", nil); strings.Contains(r.Body.String(), "pay-sa") {
		t.Fatalf("expected pod identity association deleted: %s", r.Body.String())
	}
}
