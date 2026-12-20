package bff

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
	"github.com/Fabi0x01/aws-arena/backend/internal/controltower"
	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/orgs"
	"github.com/Fabi0x01/aws-arena/backend/internal/sso"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestAccessPortalReflectsControlTowerAndSSOProfilesAndCredentials(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "portal.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(st)
	orgsSvc := orgs.NewService(orgsStore, eval)
	ec2Store := ec2cp.NewStore(st)
	ctSvc := controltower.NewService(st, orgsSvc, ec2Store)
	ctSvc.SetIAMStore(iamStore)
	stsSvc := sts.NewService(st, iamStore, eval)
	stsSvc.SetAccountValidator(orgsStore.AccountActive)
	ssoSvc := sso.NewService(st, iamStore, eval, orgsStore)

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "emu")
	sm := arena.NewSessionManager(st, fake, emu, nil)

	// Start a session with BootstrapOrg: true
	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID:    "111111111111",
		Regions:      []string{"us-east-1"},
		BootstrapOrg: true,
	})
	if err != nil {
		t.Fatalf("StartSession(bootstrap_org=true): %v", err)
	}
	if !sess.BootstrapOrg {
		t.Fatalf("expected sess.BootstrapOrg == true")
	}

	// Seed default caller + cross-account hook (matching main.go)
	orgsSvc.SetAccountCreatedHook(func(hctx context.Context, sid, mgmtAcct, newAcct, roleName string) error {
		trust := iam.PolicyDoc{
			Version: "2012-10-17",
			Statement: []iam.Statement{{
				Effect:    "Allow",
				Principal: map[string]any{"AWS": "arn:aws:iam::" + mgmtAcct + ":root"},
				Action:    iam.StringOrSlice{"sts:AssumeRole"},
			}},
		}
		rARN, err := iamStore.CreateRole(hctx, sid, newAcct, roleName, trust)
		if err != nil {
			return err
		}
		return iamStore.AttachManagedPolicy(hctx, sid, rARN, "arn:aws:iam::aws:policy/AdministratorAccess")
	})
	mgmtTrust := iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	}
	adminARN, _ := iamStore.CreateRole(ctx, sess.ID, "111111111111", "ArenaAdmin", mgmtTrust)
	_ = iamStore.AttachManagedPolicy(ctx, sess.ID, adminARN, "arn:aws:iam::aws:policy/AdministratorAccess")
	mgmtCaller, err := stsSvc.SeedPrincipal(ctx, sess.ID, "111111111111", adminARN, true)
	if err != nil {
		t.Fatalf("SeedPrincipal: %v", err)
	}

	// Simulate OnSessionStarted bootstrap
	if _, err := orgsSvc.CreateOrganization(ctx, sess.ID, sess.AccountID, "ALL"); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	inst, user, err := ssoSvc.SeedPortalDefaults(ctx, sess.ID, sess.AccountID)
	if err != nil {
		t.Fatalf("SeedPortalDefaults: %v", err)
	}

	iamSvc := iam.NewService(iamStore, eval)
	gw := gateway.New(gateway.Config{}, sm, stsSvc, iamSvc, iamStore, eval, emu, st, map[string]gateway.ServiceHandler{
		"organizations": orgsSvc,
		"controltower":  ctSvc,
		"sso":           ssoSvc,
		"identitystore": ssoSvc,
	})

	h := New(Deps{
		Store:         st,
		Sessions:      sm,
		IAMStore:      iamStore,
		STS:           stsSvc,
		EC2Store:      ec2Store,
		Gateway:       gw,
		Orgs:          orgsSvc,
		ControlTower:  ctSvc,
		SSO:           ssoSvc,
		DefaultCaller: func(sid string) *sts.CallerIdentity { return mgmtCaller },
	})

	// 1. Check /api/console/session exposes access_portal: true and organization_id.
	sReq := httptest.NewRequest(http.MethodGet, "/api/console/session", nil)
	sReq.Host = sess.ID + ".console.localhost:8080"
	sRec := httptest.NewRecorder()
	h.ServeHTTP(sRec, sReq)
	var sResp map[string]any
	_ = json.Unmarshal(sRec.Body.Bytes(), &sResp)
	if sResp["access_portal"] != true || sResp["organization_id"] == "" {
		t.Fatalf("expected access_portal=true and organization_id, got %+v", sResp)
	}

	// 2. Configure Control Tower Landing Zone (creates Security/Sandbox OUs + Log Archive + Audit accounts).
	if _, _, err := ctSvc.CreateLandingZone(ctx, sess.ID, sess.AccountID, []string{"us-east-1"}); err != nil {
		t.Fatalf("CreateLandingZone: %v", err)
	}
	allAccts, _ := orgsStore.ListAllAccounts(ctx, sess.ID)
	var auditAcctID string
	for _, a := range allAccts {
		if a.Name == "Audit" {
			auditAcctID = a.ID
		}
	}
	if auditAcctID == "" {
		t.Fatalf("expected Audit account created by Landing Zone, got %+v", allAccts)
	}

	// Assign SSO permission set to Audit account.
	psList, _ := ssoSvc.Store().ListPermissionSets(ctx, sess.ID, inst.InstanceArn)
	psBytes, _ := json.Marshal(map[string]any{
		"InstanceArn": inst.InstanceArn, "TargetId": auditAcctID, "TargetType": "AWS_ACCOUNT",
		"PermissionSetArn": psList[0].PermissionSetArn, "PrincipalType": "USER", "PrincipalId": user.UserID,
	})
	assignReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(psBytes))
	assignReq.Header.Set("Content-Type", "application/x-amz-json-1.1")
	assignReq.Header.Set("X-Amz-Target", "SWBExternalService.CreateAccountAssignment")
	assignRec := httptest.NewRecorder()
	ssoSvc.HandleAWS(assignRec, assignReq, &gateway.ParsedRequest{
		Service: "sso", Operation: "CreateAccountAssignment", RawBody: psBytes, Region: "us-east-1",
	}, mgmtCaller)
	if assignRec.Code != 200 {
		t.Fatalf("CreateAccountAssignment: %d %s", assignRec.Code, assignRec.Body.String())
	}

	// 3. Even with cookie switched to a restricted member role, GET /api/console/access-portal returns ALL accounts!
	restricted, _ := stsSvc.AssumeRoleInternal(ctx, mgmtCaller, "arn:aws:iam::"+auditAcctID+":role/OrganizationAccountAccessRole", "restrict", "", `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"organizations:*","Resource":"*"}]}`, 3600)
	pReq := httptest.NewRequest(http.MethodGet, "/api/console/access-portal", nil)
	pReq.Host = sess.ID + ".console.localhost:8080"
	pReq.AddCookie(&http.Cookie{Name: consoleCookieName, Value: restricted.AccessKeyID})
	pRec := httptest.NewRecorder()
	h.ServeHTTP(pRec, pReq)
	if pRec.Code != 200 {
		t.Fatalf("GET /api/console/access-portal: %d %s", pRec.Code, pRec.Body.String())
	}
	var portal struct {
		Organization *struct {
			ID string `json:"id"`
		} `json:"organization"`
		LandingZone *struct {
			Status string `json:"status"`
		} `json:"landing_zone"`
		Accounts []struct {
			ID                   string   `json:"id"`
			Name                 string   `json:"name"`
			OUPath               string   `json:"ou_path"`
			ControlTowerGoverned bool     `json:"control_tower_governed"`
			Profiles             []struct {
				RoleName string `json:"role_name"`
				RoleARN  string `json:"role_arn"`
				Source   string `json:"source"`
			} `json:"profiles"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(pRec.Body.Bytes(), &portal); err != nil {
		t.Fatalf("unmarshal portal: %v", err)
	}
	if portal.Organization == nil || portal.LandingZone == nil || len(portal.Accounts) != 3 {
		t.Fatalf("expected org + landing zone + 3 accounts, got %s", pRec.Body.String())
	}
	foundAudit := false
	for _, a := range portal.Accounts {
		if a.Name == "Audit" {
			foundAudit = true
			if a.OUPath != "Root / Security" || !a.ControlTowerGoverned {
				t.Fatalf("expected Audit in Root / Security & CT governed, got %+v", a)
			}
			hasSSO := false
			for _, pr := range a.Profiles {
				if pr.Source == "sso" && strings.HasPrefix(pr.RoleName, "AWSReservedSSO_") {
					hasSSO = true
				}
			}
			if !hasSSO {
				t.Fatalf("expected SSO profile on Audit account, got %+v", a.Profiles)
			}
		}
	}
	if !foundAudit {
		t.Fatalf("Audit account missing from portal response")
	}

	// 4. POST /api/console/access-portal/credentials returns temporary ASIA creds WITHOUT setting cookie.
	credBody, _ := json.Marshal(map[string]string{
		"account_id": auditAcctID,
		"role_arn":   "arn:aws:iam::" + auditAcctID + ":role/OrganizationAccountAccessRole",
		"role_name":  "OrganizationAccountAccessRole",
	})
	cReq := httptest.NewRequest(http.MethodPost, "/api/console/access-portal/credentials", bytes.NewReader(credBody))
	cReq.Host = sess.ID + ".console.localhost:8080"
	cReq.Header.Set("Content-Type", "application/json")
	cRec := httptest.NewRecorder()
	h.ServeHTTP(cRec, cReq)
	if cRec.Code != 200 {
		t.Fatalf("POST /api/console/access-portal/credentials: %d %s", cRec.Code, cRec.Body.String())
	}
	if len(cRec.Result().Cookies()) > 0 {
		t.Fatalf("credentials endpoint must NOT overwrite arena_console_ak cookie")
	}
	var credResp map[string]any
	_ = json.Unmarshal(cRec.Body.Bytes(), &credResp)
	ak, _ := credResp["access_key_id"].(string)
	if !strings.HasPrefix(ak, "ASIA") || !strings.Contains(credResp["credentials_ini"].(string), ak) {
		t.Fatalf("expected temporary ASIA creds and credentials_ini, got %+v", credResp)
	}
}

func TestStartSessionDefaultBootstrapOrgFalse(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "default.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fake := dockerctl.NewFakeClient()
	fake.Files["any:/home/emulator/.aws/emulator/ca.pem"] = []byte("FAKECA")
	fake.Files["any:/home/emulator/.aws/emulator/emulator_credentials"] = []byte("[default]\naws_access_key_id = AKIAEMU\naws_secret_access_key = SECEMU\n")
	emu := emulator.NewManager(fake, "emu")
	sm := arena.NewSessionManager(st, fake, emu, nil)

	sess, err := sm.StartSession(ctx, arena.StartSessionRequest{
		AccountID: "111111111111",
		Regions:   []string{"us-east-1"},
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if sess.BootstrapOrg {
		t.Fatalf("expected default BootstrapOrg == false")
	}

	iamStore := iam.NewStore(st)
	eval := iam.NewEvaluator(iamStore)
	orgsStore := orgs.NewStore(st)
	orgsSvc := orgs.NewService(orgsStore, eval)
	if org, err := orgsStore.GetOrganization(ctx, sess.ID); err == nil && org != nil {
		t.Fatalf("expected no organization for default session, got %+v", org)
	}
	_ = orgsSvc
}
