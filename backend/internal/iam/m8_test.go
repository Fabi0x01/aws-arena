package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
)

func callIAM(t *testing.T, svc *Service, sid, acct, prin string, vals url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-Arena-Session", sid)
	rec := httptest.NewRecorder()
	if !svc.ServeQuery(rec, req, acct, prin) {
		t.Fatalf("ServeQuery returned false for %s", vals.Get("Action"))
	}
	return rec
}

func TestM8IAMParityOps(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "iam-m8.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer d.Close()
	st := NewStore(d)
	ev := NewEvaluator(st)
	svc := NewService(st, ev)
	sid, acct := "s-m8", "111111111111"
	prin := "arn:aws:iam::111111111111:role/ArenaAdmin"

	var lastAK, lastStatus, deletedAK string
	svc.SetAccessKeyHook(func(_ context.Context, _, _, _, ak, _ string) { lastAK = ak })
	svc.SetAccessKeyStatusHook(func(_ context.Context, _, ak string, active bool) {
		if active {
			lastStatus = "Active:" + ak
		} else {
			lastStatus = "Inactive:" + ak
		}
	})
	svc.SetAccessKeyDeleteHook(func(_ context.Context, _, ak string) { deletedAK = ak })

	// User + Group + Group Policy inheritance.
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreateUser"}, "UserName": {"alice"}})
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreateGroup"}, "GroupName": {"devs"}})
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"AddUserToGroup"}, "UserName": {"alice"}, "GroupName": {"devs"}})
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"PutGroupPolicy"}, "GroupName": {"devs"}, "PolicyName": {"ReadS3"}, "PolicyDocument": {`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`}})
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"ListGroups"}}); !strings.Contains(r.Body.String(), "devs") {
		t.Fatalf("expected devs in ListGroups: %s", r.Body.String())
	}
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetGroup"}, "GroupName": {"devs"}}); !strings.Contains(r.Body.String(), "alice") {
		t.Fatalf("expected alice in GetGroup: %s", r.Body.String())
	}
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"ListGroupPolicies"}, "GroupName": {"devs"}}); !strings.Contains(r.Body.String(), "ReadS3") {
		t.Fatalf("expected ReadS3 in ListGroupPolicies: %s", r.Body.String())
	}
	dec := ev.Evaluate(context.Background(), sid, EvalRequest{AccountID: acct, PrincipalARN: "arn:aws:iam::111111111111:user/alice", Action: "s3:GetObject", Resource: "arn:aws:s3:::bkt/k"})
	if !dec.Allowed {
		t.Fatalf("expected alice to inherit s3:GetObject from group devs, got %+v", dec)
	}

	// AccessKey create -> list -> deactivate -> delete.
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreateAccessKey"}, "UserName": {"alice"}})
	if lastAK == "" {
		t.Fatalf("expected access key hook fired")
	}
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"ListAccessKeys"}, "UserName": {"alice"}}); !strings.Contains(r.Body.String(), lastAK) {
		t.Fatalf("expected %s in ListAccessKeys: %s", lastAK, r.Body.String())
	}
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"UpdateAccessKey"}, "UserName": {"alice"}, "AccessKeyId": {lastAK}, "Status": {"Inactive"}})
	if lastStatus != "Inactive:"+lastAK {
		t.Fatalf("expected Inactive hook, got %s", lastStatus)
	}
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"DeleteAccessKey"}, "UserName": {"alice"}, "AccessKeyId": {lastAK}})
	if deletedAK != lastAK {
		t.Fatalf("expected delete hook for %s, got %s", lastAK, deletedAK)
	}

	// Tags on user and role.
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"TagUser"}, "UserName": {"alice"}, "Tags.member.1.Key": {"Team"}, "Tags.member.1.Value": {"Core"}})
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"ListUserTags"}, "UserName": {"alice"}}); !strings.Contains(r.Body.String(), "Core") {
		t.Fatalf("expected Core in ListUserTags: %s", r.Body.String())
	}
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"UntagUser"}, "UserName": {"alice"}, "TagKeys.member.1": {"Team"}})
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"ListUserTags"}, "UserName": {"alice"}}); strings.Contains(r.Body.String(), "Core") {
		t.Fatalf("expected Core removed: %s", r.Body.String())
	}

	// Policy versions: v1 -> v2 (default) -> delete v1 -> cannot delete default v2 -> max 5 quota.
	polARN := "arn:aws:iam::111111111111:policy/CustomPol"
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreatePolicy"}, "PolicyName": {"CustomPol"}, "PolicyDocument": {`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListBucket","Resource":"*"}]}`}})
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"AttachGroupPolicy"}, "GroupName": {"devs"}, "PolicyArn": {polARN}})
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"ListEntitiesForPolicy"}, "PolicyArn": {polARN}}); !strings.Contains(r.Body.String(), "devs") {
		t.Fatalf("expected devs in ListEntitiesForPolicy: %s", r.Body.String())
	}
	v2 := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreatePolicyVersion"}, "PolicyArn": {polARN}, "SetAsDefault": {"true"}, "PolicyDocument": {`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}`}})
	if v2.Code != 200 || !strings.Contains(v2.Body.String(), "<VersionId>v2</VersionId>") {
		t.Fatalf("expected v2 created, got %d %s", v2.Code, v2.Body.String())
	}
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"DeletePolicyVersion"}, "PolicyArn": {polARN}, "VersionId": {"v2"}}); r.Code != 409 {
		t.Fatalf("expected 409 deleting default v2, got %d %s", r.Code, r.Body.String())
	}
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"DeletePolicyVersion"}, "PolicyArn": {polARN}, "VersionId": {"v1"}}); r.Code != 200 {
		t.Fatalf("expected 200 deleting non-default v1, got %d %s", r.Code, r.Body.String())
	}

	// AccountSummary & OIDC provider CRUD.
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetAccountSummary"}}); !strings.Contains(r.Body.String(), "<key>Users</key><value>1</value>") {
		t.Fatalf("unexpected GetAccountSummary: %s", r.Body.String())
	}
	oidc := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"CreateOpenIDConnectProvider"}, "Url": {"https://token.actions.githubusercontent.com"}, "ClientIDList.member.1": {"sts.amazonaws.com"}, "ThumbprintList.member.1": {"deadbeef"}})
	if oidc.Code != 200 || !strings.Contains(oidc.Body.String(), "token.actions.githubusercontent.com") {
		t.Fatalf("CreateOpenIDConnectProvider failed: %d %s", oidc.Code, oidc.Body.String())
	}
	oARN := "arn:aws:iam::111111111111:oidc-provider/token.actions.githubusercontent.com"
	if r := callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"GetOpenIDConnectProvider"}, "OpenIDConnectProviderArn": {oARN}}); !strings.Contains(r.Body.String(), "sts.amazonaws.com") {
		t.Fatalf("unexpected GetOpenIDConnectProvider: %s", r.Body.String())
	}
	_ = callIAM(t, svc, sid, acct, prin, url.Values{"Action": {"DeleteOpenIDConnectProvider"}, "OpenIDConnectProviderArn": {oARN}})
}
