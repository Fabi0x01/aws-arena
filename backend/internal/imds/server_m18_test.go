package imds

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func setupM18IMDSFixture(t *testing.T) (*Server, string, ec2cp.Instance) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "imds-m18.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	iamStore := iam.NewStore(d)
	eval := iam.NewEvaluator(iamStore)
	stsSvc := sts.NewService(d, iamStore, eval)
	ec2Store := ec2cp.NewStore(d)
	ctx := context.Background()
	sid := "s-m18-imds"

	roleARN, _ := iamStore.CreateRole(ctx, sid, "111111111111", "AppRole", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "ec2.amazonaws.com"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	profARN, _ := iamStore.CreateInstanceProfile(ctx, sid, "111111111111", "AppProfile")
	_ = iamStore.AddRoleToInstanceProfile(ctx, sid, profARN, roleARN)

	_ = ec2Store.Put(ctx, sid, "111111111111", "us-west-2", "sg", "sg-web", ec2cp.SecurityGroup{
		ID:   "sg-web",
		Name: "web-sg",
	})
	_ = ec2Store.Put(ctx, sid, "111111111111", "us-west-2", "sg", "sg-db-client", ec2cp.SecurityGroup{
		ID:   "sg-db-client",
		Name: "db-client-sg",
	})

	userData := "#!/bin/bash\necho hello-m18\n"
	inst := ec2cp.Instance{
		ID:                    "i-0abc123def456",
		AccountID:             "111111111111",
		Region:                "us-west-2",
		VpcID:                 "vpc-1234",
		SubnetID:              "subnet-5678",
		AvailabilityZone:      "us-west-2a",
		ImageID:               "ami-0123456789abcdef0",
		InstanceType:          "t3.small",
		PrivateIP:             "10.0.2.25",
		PublicIP:              "203.0.113.42",
		SecurityGroupIDs:      []string{"sg-web", "sg-db-client"},
		IamInstanceProfileARN: profARN,
		UserData:              base64.StdEncoding.EncodeToString([]byte(userData)),
		HttpTokens:            "required",
		State:                 "running",
	}
	if err := ec2Store.Put(ctx, sid, inst.AccountID, inst.Region, "instance", inst.ID, inst); err != nil {
		t.Fatalf("put instance: %v", err)
	}
	_ = ec2Store.Put(ctx, sid, inst.AccountID, inst.Region, "instance", "i-bare", ec2cp.Instance{
		ID:               "i-bare",
		AccountID:        inst.AccountID,
		Region:           inst.Region,
		VpcID:            inst.VpcID,
		SubnetID:         inst.SubnetID,
		AvailabilityZone: "us-west-2b",
		ImageID:          "ami-bare",
		InstanceType:     "t3.micro",
		PrivateIP:        "10.0.2.30",
		HttpTokens:       "required",
		State:            "running",
	})

	srv := NewServer(ec2Store, iamStore, stsSvc, func() string { return sid })
	srv.SetTunnelTokenFunc(func(s string) string {
		if s == sid {
			return "secret-tunnel-token-m18"
		}
		return ""
	})
	return srv, sid, inst
}

func TestIMDSv2TunnelTokenAuthVerification(t *testing.T) {
	srv, _, inst := setupM18IMDSFixture(t)

	// Spoofed X-Arena-Real-Source-IP with NO tunnel token -> ignored, RemoteAddr doesn't match -> 403.
	reqNoTok := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	reqNoTok.RemoteAddr = "172.20.0.5:40000"
	reqNoTok.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "60")
	reqNoTok.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
	recNoTok := httptest.NewRecorder()
	srv.ServeHTTP(recNoTok, reqNoTok)
	if recNoTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when tunnel token missing, got %d (%s)", recNoTok.Code, recNoTok.Body.String())
	}

	// Spoofed X-Arena-Real-Source-IP with WRONG tunnel token -> ignored -> 403.
	reqBadTok := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	reqBadTok.RemoteAddr = "172.20.0.5:40001"
	reqBadTok.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "60")
	reqBadTok.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
	reqBadTok.Header.Set("X-Arena-Tunnel-Token", "wrong-token")
	recBadTok := httptest.NewRecorder()
	srv.ServeHTTP(recBadTok, reqBadTok)
	if recBadTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when tunnel token wrong, got %d (%s)", recBadTok.Code, recBadTok.Body.String())
	}

	// Valid tunnel token -> trusts X-Arena-Real-Source-IP -> 200.
	reqOK := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	reqOK.RemoteAddr = "172.20.0.5:40002"
	reqOK.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "60")
	reqOK.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
	reqOK.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
	recOK := httptest.NewRecorder()
	srv.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK || strings.TrimSpace(recOK.Body.String()) == "" {
		t.Fatalf("expected 200 with valid tunnel token, got %d (%s)", recOK.Code, recOK.Body.String())
	}
}

func TestIMDSv2FullMetadataPaths(t *testing.T) {
	srv, _, inst := setupM18IMDSFixture(t)

	getWith := func(ip, path, imdsTok string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "172.20.0.5:41000"
		req.Header.Set("X-Arena-Real-Source-IP", ip)
		req.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
		if imdsTok != "" {
			req.Header.Set("X-aws-ec2-metadata-token", imdsTok)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Fetch valid token for primary instance.
	tokReq := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	tokReq.RemoteAddr = "172.20.0.5:41001"
	tokReq.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
	tokReq.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
	tokReq.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "300")
	tokRec := httptest.NewRecorder()
	srv.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token fetch failed: %d %s", tokRec.Code, tokRec.Body.String())
	}
	tok := strings.TrimSpace(tokRec.Body.String())

	// All new paths must return 401 without IMDSv2 token.
	authPaths := []string{
		"/latest/meta-data/",
		"/latest/meta-data/ami-id",
		"/latest/meta-data/instance-type",
		"/latest/meta-data/hostname",
		"/latest/meta-data/local-hostname",
		"/latest/meta-data/public-ipv4",
		"/latest/meta-data/mac",
		"/latest/meta-data/network/interfaces/macs/",
		"/latest/meta-data/placement/region",
		"/latest/meta-data/security-groups",
		"/latest/meta-data/iam/info",
		"/latest/dynamic/instance-identity/document",
		"/latest/user-data",
	}
	for _, p := range authPaths {
		rec := getWith(inst.PrivateIP, p, "")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without token on %s, got %d", p, rec.Code)
		}
	}

	// Index listing.
	idx := getWith(inst.PrivateIP, "/latest/meta-data/", tok)
	if idx.Code != http.StatusOK {
		t.Fatalf("index status %d", idx.Code)
	}
	for _, key := range []string{"ami-id", "instance-id", "instance-type", "hostname", "local-hostname", "local-ipv4", "public-ipv4", "mac", "network/", "placement/", "security-groups", "iam/"} {
		if !strings.Contains(idx.Body.String(), key) {
			t.Fatalf("expected key %q in index:\n%s", key, idx.Body.String())
		}
	}

	// Scalar metadata values.
	checks := map[string]string{
		"/latest/meta-data/ami-id":                      inst.ImageID,
		"/latest/meta-data/instance-type":               inst.InstanceType,
		"/latest/meta-data/hostname":                    "ip-10-0-2-25.us-west-2.compute.internal",
		"/latest/meta-data/local-hostname":              "ip-10-0-2-25.us-west-2.compute.internal",
		"/latest/meta-data/public-ipv4":                 inst.PublicIP,
		"/latest/meta-data/placement/availability-zone": inst.AvailabilityZone,
		"/latest/meta-data/placement/region":            inst.Region,
		"/latest/meta-data/security-groups":             "web-sg\ndb-client-sg",
		"/latest/user-data":                             "#!/bin/bash\necho hello-m18\n",
	}
	for path, want := range checks {
		rec := getWith(inst.PrivateIP, path, tok)
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("%s: got (%d) %q, want (200) %q", path, rec.Code, rec.Body.String(), want)
		}
	}

	// Deterministic MAC and network interfaces subtree.
	macRec := getWith(inst.PrivateIP, "/latest/meta-data/mac", tok)
	mac := strings.TrimSpace(macRec.Body.String())
	if macRec.Code != http.StatusOK || !strings.HasPrefix(mac, "02:") || len(mac) != 17 {
		t.Fatalf("unexpected mac %d %q", macRec.Code, mac)
	}
	macsList := getWith(inst.PrivateIP, "/latest/meta-data/network/interfaces/macs/", tok)
	if macsList.Code != http.StatusOK || strings.TrimSpace(macsList.Body.String()) != mac+"/" {
		t.Fatalf("unexpected macs list: %d %q", macsList.Code, macsList.Body.String())
	}
	baseMAC := "/latest/meta-data/network/interfaces/macs/" + mac + "/"
	macChecks := map[string]string{
		baseMAC + "local-ipv4s":        inst.PrivateIP,
		baseMAC + "public-ipv4s":       inst.PublicIP,
		baseMAC + "subnet-id":          inst.SubnetID,
		baseMAC + "vpc-id":             inst.VpcID,
		baseMAC + "mac":                mac,
		baseMAC + "security-group-ids": "sg-web\nsg-db-client",
	}
	for path, want := range macChecks {
		rec := getWith(inst.PrivateIP, path, tok)
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Fatalf("%s: got (%d) %q, want %q", path, rec.Code, rec.Body.String(), want)
		}
	}
	if rec := getWith(inst.PrivateIP, "/latest/meta-data/network/interfaces/macs/02:ff:ff:ff:ff:ff/subnet-id", tok); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown mac, got %d", rec.Code)
	}

	// IAM info JSON.
	iamInfoRec := getWith(inst.PrivateIP, "/latest/meta-data/iam/info", tok)
	if iamInfoRec.Code != http.StatusOK {
		t.Fatalf("iam/info status %d: %s", iamInfoRec.Code, iamInfoRec.Body.String())
	}
	var iamInfo map[string]string
	if err := json.Unmarshal(iamInfoRec.Body.Bytes(), &iamInfo); err != nil {
		t.Fatalf("unmarshal iam/info: %v", err)
	}
	if iamInfo["Code"] != "Success" || iamInfo["InstanceProfileArn"] != inst.IamInstanceProfileARN || iamInfo["LastUpdated"] == "" {
		t.Fatalf("unexpected iam/info payload: %+v", iamInfo)
	}

	// Instance identity document JSON.
	docRec := getWith(inst.PrivateIP, "/latest/dynamic/instance-identity/document", tok)
	if docRec.Code != http.StatusOK {
		t.Fatalf("instance-identity status %d: %s", docRec.Code, docRec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(docRec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal identity doc: %v", err)
	}
	wantDoc := map[string]string{
		"accountId":        inst.AccountID,
		"availabilityZone": inst.AvailabilityZone,
		"imageId":          inst.ImageID,
		"instanceId":       inst.ID,
		"instanceType":     inst.InstanceType,
		"privateIp":        inst.PrivateIP,
		"region":           inst.Region,
		"architecture":     "x86_64",
		"version":          "2017-09-30",
	}
	for k, want := range wantDoc {
		if got, _ := doc[k].(string); got != want {
			t.Fatalf("identity doc[%q] = %q, want %q", k, got, want)
		}
	}
	if pt, _ := doc["pendingTime"].(string); pt == "" {
		t.Fatalf("expected non-empty pendingTime in identity doc: %+v", doc)
	}

	// Bare instance without public IP, IAM profile, or user-data -> 404 on those endpoints.
	tokBareReq := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	tokBareReq.RemoteAddr = "172.20.0.5:41002"
	tokBareReq.Header.Set("X-Arena-Real-Source-IP", "10.0.2.30")
	tokBareReq.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
	tokBareReq.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "300")
	tokBareRec := httptest.NewRecorder()
	srv.ServeHTTP(tokBareRec, tokBareReq)
	tokBare := strings.TrimSpace(tokBareRec.Body.String())
	for _, p := range []string{"/latest/meta-data/public-ipv4", "/latest/meta-data/iam/info", "/latest/user-data"} {
		if rec := getWith("10.0.2.30", p, tokBare); rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 for bare instance %s, got %d", p, rec.Code)
		}
	}
}

func TestIMDSv2VPCDisambiguationAndClearSession(t *testing.T) {
	srv, sid, inst := setupM18IMDSFixture(t)
	ctx := context.Background()

	// Insert another running instance with the SAME PrivateIP in a different VPC/account.
	_ = srv.ec2Store.Put(ctx, sid, "222222222222", "us-west-2", "instance", "i-other-vpc", ec2cp.Instance{
		ID:         "i-other-vpc",
		AccountID:  "222222222222",
		Region:     "us-west-2",
		VpcID:      "vpc-9999",
		SubnetID:   "subnet-9999",
		PrivateIP:  inst.PrivateIP,
		HttpTokens: "optional",
		State:      "running",
	})

	getID := func(vpcID string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/latest/meta-data/instance-id", nil)
		req.RemoteAddr = "172.20.0.5:42000"
		req.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
		req.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
		req.Header.Set("X-Arena-Vpc-Id", vpcID)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// Scoped to vpc-9999 must resolve to i-other-vpc, NOT inst (vpc-1234).
	if rec := getID("vpc-9999"); rec.Code != http.StatusOK || rec.Body.String() != "i-other-vpc" {
		t.Fatalf("expected vpc-9999 -> i-other-vpc, got %d %q", rec.Code, rec.Body.String())
	}
	// Scoped to unknown vpc-0000 -> 403.
	if rec := getID("vpc-0000"); rec.Code != http.StatusForbidden {
		t.Fatalf("expected vpc-0000 -> 403, got %d", rec.Code)
	}

	// ClearSession drops issued IMDSv2 tokens for sid.
	tokReq := httptest.NewRequest(http.MethodPut, "/latest/api/token", nil)
	tokReq.RemoteAddr = "172.20.0.5:42001"
	tokReq.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
	tokReq.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
	tokReq.Header.Set("X-Arena-Vpc-Id", inst.VpcID)
	tokReq.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "300")
	tokRec := httptest.NewRecorder()
	srv.ServeHTTP(tokRec, tokReq)
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token fetch failed: %d %s", tokRec.Code, tokRec.Body.String())
	}
	srv.ClearSession(sid)
	checkReq := httptest.NewRequest(http.MethodGet, "/latest/meta-data/instance-id", nil)
	checkReq.RemoteAddr = "172.20.0.5:42002"
	checkReq.Header.Set("X-Arena-Real-Source-IP", inst.PrivateIP)
	checkReq.Header.Set("X-Arena-Tunnel-Token", "secret-tunnel-token-m18")
	checkReq.Header.Set("X-Arena-Vpc-Id", inst.VpcID)
	checkReq.Header.Set("X-aws-ec2-metadata-token", strings.TrimSpace(tokRec.Body.String()))
	checkRec := httptest.NewRecorder()
	srv.ServeHTTP(checkRec, checkReq)
	if checkRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after ClearSession purged IMDSv2 token, got %d", checkRec.Code)
	}
}
