package ecr

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupECR(t *testing.T) (*Service, *iam.Store, *iam.Evaluator, *sts.CallerIdentity, string) {
	t.Helper()
	dir := t.TempDir()
	d, err := db.Open(filepath.Join(dir, "ecr.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	sid := "s-ecr-1"
	acct := "111111111111"
	caller := &sts.CallerIdentity{SessionID: sid, AccountID: acct, PrincipalARN: "arn:aws:iam::" + acct + ":role/Dev"}
	_, _ = iamStore.CreateRole(context.Background(), sid, acct, "Dev", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(context.Background(), sid, caller.PrincipalARN, "AllowAll", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecr:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	svc := NewService(NewStore(d), iamStore, eval, dir, "127.0.0.1:5000", func() string { return sid })
	return svc, iamStore, eval, caller, dir
}

func callECR(svc *Service, caller *sts.CallerIdentity, op string, body any) *httptest.ResponseRecorder {
	raw, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
	req.Header.Set("X-Amz-Target", "AmazonEC2ContainerRegistry_V20150921."+op)
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	p := &gateway.ParsedRequest{Service: "ecr", Operation: op, Action: "ecr:" + op, Region: "us-east-1", Protocol: "json-1.1", RawBody: raw}
	rr := httptest.NewRecorder()
	svc.HandleAWS(rr, req, p, caller)
	return rr
}

func TestECRControlPlaneCRUDAndImmutableTags(t *testing.T) {
	svc, _, _, caller, _ := setupECR(t)

	// Create repository with IMMUTABLE tags.
	cr := callECR(svc, caller, "CreateRepository", map[string]any{
		"repositoryName":     "team/api",
		"imageTagMutability": "IMMUTABLE",
	})
	if cr.Code != http.StatusOK || !strings.Contains(cr.Body.String(), "127.0.0.1:5000/111111111111/team/api") {
		t.Fatalf("CreateRepository failed: %d %s", cr.Code, cr.Body.String())
	}
	// Duplicate fails.
	if dup := callECR(svc, caller, "CreateRepository", map[string]any{"repositoryName": "team/api"}); dup.Code != http.StatusBadRequest {
		t.Fatalf("expected duplicate rejected, got %d", dup.Code)
	}
	// Invalid path traversal fails.
	if bad := callECR(svc, caller, "CreateRepository", map[string]any{"repositoryName": "team/../evil"}); bad.Code != http.StatusBadRequest {
		t.Fatalf("expected path traversal repo name rejected, got %d", bad.Code)
	}

	// PutImage v1.
	m1 := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"size":10},"layers":[]}`
	p1 := callECR(svc, caller, "PutImage", map[string]any{"repositoryName": "team/api", "imageTag": "v1", "imageManifest": m1})
	if p1.Code != http.StatusOK {
		t.Fatalf("PutImage v1 failed: %d %s", p1.Code, p1.Body.String())
	}
	// Overwriting v1 with different manifest must fail on IMMUTABLE repo.
	m2 := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"size":99},"layers":[]}`
	if p2 := callECR(svc, caller, "PutImage", map[string]any{"repositoryName": "team/api", "imageTag": "v1", "imageManifest": m2}); p2.Code != http.StatusBadRequest || !strings.Contains(p2.Body.String(), "ImageTagAlreadyExistsException") {
		t.Fatalf("expected immutable tag conflict, got %d %s", p2.Code, p2.Body.String())
	}

	// Delete without force fails when non-empty.
	if d1 := callECR(svc, caller, "DeleteRepository", map[string]any{"repositoryName": "team/api"}); d1.Code != http.StatusBadRequest {
		t.Fatalf("expected RepositoryNotEmptyException, got %d %s", d1.Code, d1.Body.String())
	}

	// Set/Get/Delete repository policy.
	pol := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"ecr:BatchGetImage","Resource":"*"}]}`
	if sp := callECR(svc, caller, "SetRepositoryPolicy", map[string]any{"repositoryName": "team/api", "policyText": pol}); sp.Code != http.StatusOK {
		t.Fatalf("SetRepositoryPolicy failed: %d %s", sp.Code, sp.Body.String())
	}
	gp := callECR(svc, caller, "GetRepositoryPolicy", map[string]any{"repositoryName": "team/api"})
	if gp.Code != http.StatusOK || !strings.Contains(gp.Body.String(), "BatchGetImage") {
		t.Fatalf("GetRepositoryPolicy failed: %d %s", gp.Code, gp.Body.String())
	}
	if dp := callECR(svc, caller, "DeleteRepositoryPolicy", map[string]any{"repositoryName": "team/api"}); dp.Code != http.StatusOK {
		t.Fatalf("DeleteRepositoryPolicy failed: %d %s", dp.Code, dp.Body.String())
	}

	// DescribeImages + BatchDeleteImage + DeleteRepository(force).
	di := callECR(svc, caller, "DescribeImages", map[string]any{"repositoryName": "team/api"})
	if di.Code != http.StatusOK || !strings.Contains(di.Body.String(), `"v1"`) {
		t.Fatalf("DescribeImages failed: %d %s", di.Code, di.Body.String())
	}
	if bd := callECR(svc, caller, "BatchDeleteImage", map[string]any{"repositoryName": "team/api", "imageIds": []map[string]string{{"imageTag": "v1"}}}); bd.Code != http.StatusOK {
		t.Fatalf("BatchDeleteImage failed: %d %s", bd.Code, bd.Body.String())
	}
	if df := callECR(svc, caller, "DeleteRepository", map[string]any{"repositoryName": "team/api", "force": true}); df.Code != http.StatusOK {
		t.Fatalf("DeleteRepository failed: %d %s", df.Code, df.Body.String())
	}
}

func TestECROCIRegistryPushPullPolicyAndStopSession(t *testing.T) {
	svc, _, _, caller, dir := setupECR(t)
	h := svc.RegistryHandler()

	// Create repo.
	callECR(svc, caller, "CreateRepository", map[string]any{"repositoryName": "demo/app"})

	// Unauthenticated request -> 401 with WWW-Authenticate.
	unauth := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	ur := httptest.NewRecorder()
	h.ServeHTTP(ur, unauth)
	if ur.Code != http.StatusUnauthorized || !strings.Contains(ur.Header().Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("expected 401 Basic challenge, got %d hdr=%v", ur.Code, ur.Header())
	}

	// Mint token via GetAuthorizationToken.
	authRes := callECR(svc, caller, "GetAuthorizationToken", map[string]any{})
	var authOut struct {
		AuthorizationData []struct {
			AuthorizationToken string `json:"authorizationToken"`
		} `json:"authorizationData"`
	}
	_ = json.Unmarshal(authRes.Body.Bytes(), &authOut)
	authHdr := "Basic " + authOut.AuthorizationData[0].AuthorizationToken

	// Chunked blob upload: POST -> PATCH -> PUT ?digest=
	blobData := []byte("hello-ecr-layer-payload")
	blobSum := sha256.Sum256(blobData)
	blobDigest := "sha256:" + hex.EncodeToString(blobSum[:])

	postUp := httptest.NewRequest(http.MethodPost, "/v2/111111111111/demo/app/blobs/uploads/", nil)
	postUp.Header.Set("Authorization", authHdr)
	pr := httptest.NewRecorder()
	h.ServeHTTP(pr, postUp)
	if pr.Code != http.StatusAccepted {
		t.Fatalf("POST upload expected 202, got %d %s", pr.Code, pr.Body.String())
	}
	loc := pr.Header().Get("Location")

	patchReq := httptest.NewRequest(http.MethodPatch, loc, bytes.NewReader(blobData[:10]))
	patchReq.Header.Set("Authorization", authHdr)
	par := httptest.NewRecorder()
	h.ServeHTTP(par, patchReq)
	if par.Code != http.StatusAccepted {
		t.Fatalf("PATCH upload expected 202, got %d %s", par.Code, par.Body.String())
	}

	// Wrong digest rejected.
	badPut := httptest.NewRequest(http.MethodPut, loc+"?digest=sha256:"+strings.Repeat("0", 64), bytes.NewReader(blobData[10:]))
	badPut.Header.Set("Authorization", authHdr)
	bpr := httptest.NewRecorder()
	h.ServeHTTP(bpr, badPut)
	if bpr.Code != http.StatusBadRequest {
		t.Fatalf("expected digest mismatch 400, got %d", bpr.Code)
	}

	// Correct upload via monolithic POST ?digest=.
	mono := httptest.NewRequest(http.MethodPost, "/v2/111111111111/demo/app/blobs/uploads/?digest="+blobDigest, bytes.NewReader(blobData))
	mono.Header.Set("Authorization", authHdr)
	mr := httptest.NewRecorder()
	h.ServeHTTP(mr, mono)
	if mr.Code != http.StatusCreated || mr.Header().Get("Docker-Content-Digest") != blobDigest {
		t.Fatalf("monolithic upload failed: %d %s", mr.Code, mr.Body.String())
	}

	// Push manifest.
	manifest := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"size":23},"layers":[{"size":23}]}`
	putM := httptest.NewRequest(http.MethodPut, "/v2/111111111111/demo/app/manifests/latest", strings.NewReader(manifest))
	putM.Header.Set("Authorization", authHdr)
	putM.Header.Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
	pmr := httptest.NewRecorder()
	h.ServeHTTP(pmr, putM)
	if pmr.Code != http.StatusCreated {
		t.Fatalf("PUT manifest failed: %d %s", pmr.Code, pmr.Body.String())
	}

	// Pull manifest + blob.
	getM := httptest.NewRequest(http.MethodGet, "/v2/111111111111/demo/app/manifests/latest", nil)
	getM.Header.Set("Authorization", authHdr)
	gmr := httptest.NewRecorder()
	h.ServeHTTP(gmr, getM)
	if gmr.Code != http.StatusOK || gmr.Body.String() != manifest {
		t.Fatalf("GET manifest mismatch: %d %s", gmr.Code, gmr.Body.String())
	}

	// Repository Policy Explicit Deny blocks OCI pull with 403 DENIED.
	denyPol := `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"ecr:BatchGetImage","Resource":"*"}]}`
	callECR(svc, caller, "SetRepositoryPolicy", map[string]any{"repositoryName": "demo/app", "policyText": denyPol})
	deniedPull := httptest.NewRequest(http.MethodGet, "/v2/111111111111/demo/app/manifests/latest", nil)
	deniedPull.Header.Set("Authorization", authHdr)
	dpr := httptest.NewRecorder()
	h.ServeHTTP(dpr, deniedPull)
	if dpr.Code != http.StatusForbidden || !strings.Contains(dpr.Body.String(), "DENIED") {
		t.Fatalf("expected 403 DENIED under repository policy, got %d %s", dpr.Code, dpr.Body.String())
	}

	// Remove deny -> pull succeeds again.
	callECR(svc, caller, "DeleteRepositoryPolicy", map[string]any{"repositoryName": "demo/app"})
	getTags := httptest.NewRequest(http.MethodGet, "/v2/111111111111/demo/app/tags/list", nil)
	getTags.Header.Set("Authorization", authHdr)
	gtr := httptest.NewRecorder()
	h.ServeHTTP(gtr, getTags)
	if gtr.Code != http.StatusOK || !strings.Contains(gtr.Body.String(), `"latest"`) {
		t.Fatalf("tags/list failed: %d %s", gtr.Code, gtr.Body.String())
	}

	// Invalid Basic payload rejected cleanly.
	badBasic := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	badBasic.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte("WRONG:tok")))
	bbr := httptest.NewRecorder()
	h.ServeHTTP(bbr, badBasic)
	if bbr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad username, got %d", bbr.Code)
	}

	// StopSession invalidates tokens and removes session directory.
	if err := svc.StopSession(context.Background(), caller.SessionID); err != nil {
		t.Fatalf("StopSession: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ecr", caller.SessionID)); !os.IsNotExist(err) {
		t.Fatalf("expected session ECR dir removed after StopSession")
	}
	postStop := httptest.NewRequest(http.MethodGet, "/v2/", nil)
	postStop.Header.Set("Authorization", authHdr)
	psr := httptest.NewRecorder()
	h.ServeHTTP(psr, postStop)
	if psr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after StopSession invalidated token, got %d", psr.Code)
	}
}

func TestECRRemediationCrossAccountAndSecurity(t *testing.T) {
	svc, iamStore, eval, caller1, _ := setupECR(t)
	h := svc.RegistryHandler()
	ctx := context.Background()
	sid := caller1.SessionID
	acct2 := "222222222222"
	caller2 := &sts.CallerIdentity{SessionID: sid, AccountID: acct2, PrincipalARN: "arn:aws:iam::" + acct2 + ":role/Other"}
	_, _ = iamStore.CreateRole(ctx, sid, acct2, "Other", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sid, caller2.PrincipalARN, "AllowECR", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecr:*"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)

	callECR(svc, caller1, "CreateRepository", map[string]any{"repositoryName": "priv/app"})

	mintTok := func(c *sts.CallerIdentity) string {
		res := callECR(svc, c, "GetAuthorizationToken", map[string]any{})
		var out struct {
			AuthorizationData []struct {
				AuthorizationToken string `json:"authorizationToken"`
			} `json:"authorizationData"`
		}
		_ = json.Unmarshal(res.Body.Bytes(), &out)
		return "Basic " + out.AuthorizationData[0].AuthorizationToken
	}
	auth1 := mintTok(caller1)
	auth2 := mintTok(caller2)

	// Cross-account DescribeRepositories must be denied without repository policy.
	if dr := callECR(svc, caller2, "DescribeRepositories", map[string]any{"registryId": caller1.AccountID, "repositoryNames": []string{"priv/app"}}); dr.Code != http.StatusForbidden {
		t.Fatalf("expected cross-account DescribeRepositories denied, got %d %s", dr.Code, dr.Body.String())
	}

	// Push manifest with malicious Content-Type -> sanitized to OCI media type + nosniff header.
	manifest := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"size":1},"layers":[]}`
	putM := httptest.NewRequest(http.MethodPut, "/v2/111111111111/priv/app/manifests/v1", strings.NewReader(manifest))
	putM.Header.Set("Authorization", auth1)
	putM.Header.Set("Content-Type", "text/html")
	pmr := httptest.NewRecorder()
	h.ServeHTTP(pmr, putM)
	if pmr.Code != http.StatusCreated {
		t.Fatalf("PUT manifest failed: %d %s", pmr.Code, pmr.Body.String())
	}
	getM := httptest.NewRequest(http.MethodGet, "/v2/111111111111/priv/app/manifests/v1", nil)
	getM.Header.Set("Authorization", auth1)
	gmr := httptest.NewRecorder()
	h.ServeHTTP(gmr, getM)
	if gmr.Code != http.StatusOK || strings.Contains(gmr.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected sanitized Content-Type, got %d %q", gmr.Code, gmr.Header().Get("Content-Type"))
	}
	if gmr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff, got %q", gmr.Header().Get("X-Content-Type-Options"))
	}

	// Cross-account OCI pull & put must be denied without repository policy.
	xPull := httptest.NewRequest(http.MethodGet, "/v2/111111111111/priv/app/manifests/v1", nil)
	xPull.Header.Set("Authorization", auth2)
	xpr := httptest.NewRecorder()
	h.ServeHTTP(xpr, xPull)
	if xpr.Code != http.StatusForbidden {
		t.Fatalf("expected cross-account OCI pull 403, got %d %s", xpr.Code, xpr.Body.String())
	}
	xPut := httptest.NewRequest(http.MethodPut, "/v2/111111111111/priv/app/manifests/v2", strings.NewReader(manifest))
	xPut.Header.Set("Authorization", auth2)
	xputr := httptest.NewRecorder()
	h.ServeHTTP(xputr, xPut)
	if xputr.Code != http.StatusForbidden {
		t.Fatalf("expected cross-account OCI put 403, got %d %s", xputr.Code, xputr.Body.String())
	}

	// Grant account 2 BatchGetImage via repo policy -> pull succeeds.
	allowPol := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::222222222222:root"},"Action":["ecr:BatchGetImage","ecr:GetDownloadUrlForLayer","ecr:DescribeRepositories"],"Resource":"*"}]}`
	callECR(svc, caller1, "SetRepositoryPolicy", map[string]any{"repositoryName": "priv/app", "policyText": allowPol})
	xPull2 := httptest.NewRequest(http.MethodGet, "/v2/111111111111/priv/app/manifests/v1", nil)
	xPull2.Header.Set("Authorization", auth2)
	xpr2 := httptest.NewRecorder()
	h.ServeHTTP(xpr2, xPull2)
	if xpr2.Code != http.StatusOK {
		t.Fatalf("expected cross-account OCI pull 200 with repo policy, got %d %s", xpr2.Code, xpr2.Body.String())
	}

	// Cross-account blob & upload UUID isolation.
	blobData := []byte("acct1-secret-layer")
	sum := sha256.Sum256(blobData)
	dig := "sha256:" + hex.EncodeToString(sum[:])
	postUp := httptest.NewRequest(http.MethodPost, "/v2/111111111111/priv/app/blobs/uploads/", nil)
	postUp.Header.Set("Authorization", auth1)
	pr := httptest.NewRecorder()
	h.ServeHTTP(pr, postUp)
	loc := pr.Header().Get("Location")
	callECR(svc, caller2, "CreateRepository", map[string]any{"repositoryName": "priv/app"})
	upUUID := loc[strings.LastIndex(loc, "/")+1:]
	hijack := httptest.NewRequest(http.MethodPut, "/v2/222222222222/priv/app/blobs/uploads/"+upUUID+"?digest="+dig, bytes.NewReader(blobData))
	hijack.Header.Set("Authorization", auth2)
	hr := httptest.NewRecorder()
	h.ServeHTTP(hr, hijack)
	if hr.Code == http.StatusCreated {
		t.Fatalf("expected cross-account upload UUID hijack rejected, got %d", hr.Code)
	}
	mono := httptest.NewRequest(http.MethodPost, "/v2/111111111111/priv/app/blobs/uploads/?digest="+dig, bytes.NewReader(blobData))
	mono.Header.Set("Authorization", auth1)
	mr := httptest.NewRecorder()
	h.ServeHTTP(mr, mono)
	if mr.Code != http.StatusCreated {
		t.Fatalf("acct1 upload failed: %d %s", mr.Code, mr.Body.String())
	}
	xBlob := httptest.NewRequest(http.MethodGet, "/v2/222222222222/priv/app/blobs/"+dig, nil)
	xBlob.Header.Set("Authorization", auth2)
	xbr := httptest.NewRecorder()
	h.ServeHTTP(xbr, xBlob)
	if xbr.Code != http.StatusNotFound {
		t.Fatalf("expected acct1 blob invisible in acct2 repo (404), got %d", xbr.Code)
	}

	// Unsupported HTTP method on blob endpoint returns 405.
	badMethod := httptest.NewRequest(http.MethodDelete, "/v2/111111111111/priv/app/blobs/"+dig, nil)
	badMethod.Header.Set("Authorization", auth1)
	bmr := httptest.NewRecorder()
	h.ServeHTTP(bmr, badMethod)
	if bmr.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 on DELETE blob, got %d", bmr.Code)
	}

	// OCI DELETE manifest enforces ecr:BatchDeleteImage.
	roCaller := &sts.CallerIdentity{SessionID: sid, AccountID: caller1.AccountID, PrincipalARN: "arn:aws:iam::111111111111:role/ReadOnly"}
	_, _ = iamStore.CreateRole(ctx, sid, caller1.AccountID, "ReadOnly", iam.PolicyDoc{})
	_ = iamStore.PutInlinePolicy(ctx, sid, roCaller.PrincipalARN, "RO", iam.PolicyDoc{
		Version:   "2012-10-17",
		Statement: []iam.Statement{{Effect: "Allow", Action: iam.StringOrSlice{"ecr:GetAuthorizationToken", "ecr:BatchGetImage"}, Resource: iam.StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)
	roAuth := mintTok(roCaller)
	delM := httptest.NewRequest(http.MethodDelete, "/v2/111111111111/priv/app/manifests/v1", nil)
	delM.Header.Set("Authorization", roAuth)
	dmr := httptest.NewRecorder()
	h.ServeHTTP(dmr, delM)
	if dmr.Code != http.StatusForbidden {
		t.Fatalf("expected OCI DELETE manifest 403 without ecr:BatchDeleteImage, got %d %s", dmr.Code, dmr.Body.String())
	}
}
