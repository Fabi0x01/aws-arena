package appconfig

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestAppConfigFullDeploymentAndDataPolling(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "appconfig.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	svc := NewService(store)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(service, method, path, op, body, ct string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: service, Operation: op, Region: "us-east-1", RawBody: []byte(body)}
		if !svc.HandleAWS(rr, req, p, caller) {
			t.Fatalf("op %s not handled", op)
		}
		return rr
	}

	// Create App, Env, Profile
	ar := call("appconfig", http.MethodPost, "/applications", "CreateApplication", `{"Name":"my-app","Description":"flags"}`, "application/json")
	var app Application
	_ = json.Unmarshal(ar.Body.Bytes(), &app)
	er := call("appconfig", http.MethodPost, "/applications/"+app.ID+"/environments", "CreateEnvironment", `{"Name":"prod"}`, "application/json")
	var env Environment
	_ = json.Unmarshal(er.Body.Bytes(), &env)
	pr := call("appconfig", http.MethodPost, "/applications/"+app.ID+"/configurationprofiles", "CreateConfigurationProfile", `{"Name":"flags","Type":"AWS.Freeform","LocationUri":"hosted"}`, "application/json")
	var prof ConfigurationProfile
	_ = json.Unmarshal(pr.Body.Bytes(), &prof)

	// Upload v1 and v2
	v1 := call("appconfig", http.MethodPost, "/applications/"+app.ID+"/configurationprofiles/"+prof.ID+"/hostedconfigurationversions", "CreateHostedConfigurationVersion", `{"darkMode":true}`, "application/json")
	if v1.Code != http.StatusCreated || v1.Header().Get("Version-Number") != "1" {
		t.Fatalf("v1 failed: %d %v %s", v1.Code, v1.Header(), v1.Body.String())
	}
	v2 := call("appconfig", http.MethodPost, "/applications/"+app.ID+"/configurationprofiles/"+prof.ID+"/hostedconfigurationversions", "CreateHostedConfigurationVersion", `{"darkMode":false}`, "application/json")
	if v2.Code != http.StatusCreated || v2.Header().Get("Version-Number") != "2" {
		t.Fatalf("v2 failed: %d", v2.Code)
	}

	// Deploy v1
	d1 := call("appconfig", http.MethodPost, "/applications/"+app.ID+"/environments/"+env.ID+"/deployments", "StartDeployment",
		`{"DeploymentStrategyId":"AppConfig.AllAtOnce","ConfigurationProfileId":"`+prof.ID+`","ConfigurationVersion":"1"}`, "application/json")
	if d1.Code != http.StatusCreated {
		t.Fatalf("d1 failed: %d %s", d1.Code, d1.Body.String())
	}

	// StartConfigurationSession by names
	sr := call("appconfigdata", http.MethodPost, "/configurationsessions", "StartConfigurationSession",
		`{"ApplicationIdentifier":"my-app","EnvironmentIdentifier":"prod","ConfigurationProfileIdentifier":"flags"}`, "application/json")
	var sess struct{ InitialConfigurationToken string }
	_ = json.Unmarshal(sr.Body.Bytes(), &sess)
	if sess.InitialConfigurationToken == "" {
		t.Fatalf("missing InitialConfigurationToken: %s", sr.Body.String())
	}

	// First poll returns v1
	p1 := call("appconfigdata", http.MethodGet, "/configuration?configuration_token="+sess.InitialConfigurationToken, "GetLatestConfiguration", "", "")
	if p1.Body.String() != `{"darkMode":true}` || p1.Header().Get("Version-Label") != "1" {
		t.Fatalf("poll 1 unexpected: %q label=%q", p1.Body.String(), p1.Header().Get("Version-Label"))
	}
	tok2 := p1.Header().Get("Next-Poll-Configuration-Token")

	// Repeat poll returns empty body (unchanged)
	p2 := call("appconfigdata", http.MethodGet, "/configuration?configuration_token="+tok2, "GetLatestConfiguration", "", "")
	if p2.Body.Len() != 0 {
		t.Fatalf("expected empty poll when unchanged, got %q", p2.Body.String())
	}
	tok3 := p2.Header().Get("Next-Poll-Configuration-Token")

	// Deploy v2 -> next poll returns v2
	d2 := call("appconfig", http.MethodPost, "/applications/"+app.ID+"/environments/"+env.ID+"/deployments", "StartDeployment",
		`{"DeploymentStrategyId":"AppConfig.AllAtOnce","ConfigurationProfileId":"`+prof.ID+`","ConfigurationVersion":"2"}`, "application/json")
	var dep2 Deployment
	_ = json.Unmarshal(d2.Body.Bytes(), &dep2)

	p3 := call("appconfigdata", http.MethodGet, "/configuration?configuration_token="+tok3, "GetLatestConfiguration", "", "")
	if p3.Body.String() != `{"darkMode":false}` || p3.Header().Get("Version-Label") != "2" {
		t.Fatalf("poll 3 expected v2, got %q", p3.Body.String())
	}
	tok4 := p3.Header().Get("Next-Poll-Configuration-Token")

	// StopDeployment rolls back to v1
	call("appconfig", http.MethodDelete, "/applications/"+app.ID+"/environments/"+env.ID+"/deployments/2", "StopDeployment", "", "")
	p4 := call("appconfigdata", http.MethodGet, "/configuration?configuration_token="+tok4, "GetLatestConfiguration", "", "")
	if p4.Body.String() != `{"darkMode":true}` || p4.Header().Get("Version-Label") != "1" {
		t.Fatalf("poll 4 after rollback expected v1, got %q", p4.Body.String())
	}
}
