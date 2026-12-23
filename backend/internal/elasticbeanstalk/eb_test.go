package elasticbeanstalk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/dockerctl"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestElasticBeanstalkLifecycleAndIngress(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "eb.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	fake := dockerctl.NewFakeClient()
	svc := NewService(d, fake)
	svc.SetActiveSessionFunc(func() string { return "s1" })
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, vals url.Values) string {
		vals.Set("Action", op)
		vals.Set("Version", "2010-12-01")
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		p := &gateway.ParsedRequest{Service: "elasticbeanstalk", Operation: op, Region: "us-east-1", RawBody: []byte(vals.Encode())}
		if !svc.HandleAWS(rr, req, p, caller) {
			t.Fatalf("%s not handled", op)
		}
		if rr.Code >= 400 {
			t.Fatalf("%s returned %d: %s", op, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}

	call("CreateApplication", url.Values{"ApplicationName": {"web-app"}, "Description": {"Demo"}})
	call("CreateApplicationVersion", url.Values{"ApplicationName": {"web-app"}, "VersionLabel": {"v2"}})
	xmlEnv := call("CreateEnvironment", url.Values{
		"ApplicationName":   {"web-app"},
		"EnvironmentName":   {"web-prod"},
		"VersionLabel":      {"v2"},
		"SolutionStackName": {"64bit Amazon Linux 2023 v4.3.0 running Nginx"},
	})
	if !strings.Contains(xmlEnv, "web-prod.eb.ingress.localhost") {
		t.Fatalf("expected eb ingress CNAME, got %s", xmlEnv)
	}
	if len(fake.Containers) != 1 {
		t.Fatalf("expected 1 running Docker container, got %d", len(fake.Containers))
	}

	evs := call("DescribeEvents", url.Values{"EnvironmentName": {"web-prod"}})
	if !strings.Contains(evs, "Successfully launched environment: web-prod") {
		t.Fatalf("expected launch event, got %s", evs)
	}

	call("RestartAppServer", url.Values{"EnvironmentName": {"web-prod"}})

	// Ingress lookup hits missing port safely with 502 since FakeClient doesn't bind a real socket
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Host = "web-prod.eb.ingress.localhost:8080"
	svc.ServeEB(rr, req)
	if rr.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 from fake backend port, got %d: %s", rr.Code, rr.Body.String())
	}

	call("TerminateEnvironment", url.Values{"EnvironmentName": {"web-prod"}})
	if len(fake.Containers) != 0 {
		t.Fatalf("expected container removed on terminate, got %d", len(fake.Containers))
	}
	_ = svc.StopSession(context.Background(), "s1")
}

func TestElasticBeanstalkSwapCNAMEAndStackImages(t *testing.T) {
	if img := resolveContainerImage("64bit Amazon Linux 2023 running Node.js 20", nil); img != "node:20-alpine" {
		t.Fatalf("expected node:20-alpine, got %s", img)
	}
	if img := resolveContainerImage("64bit Amazon Linux 2023 running Python 3.12", nil); img != "python:3.12-alpine" {
		t.Fatalf("expected python:3.12-alpine, got %s", img)
	}
	if img := resolveContainerImage("64bit Amazon Linux 2023 running Go 1", nil); img != "golang:1.22-alpine" {
		t.Fatalf("expected golang:1.22-alpine, got %s", img)
	}

	d, err := db.Open(filepath.Join(t.TempDir(), "eb-swap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fake := dockerctl.NewFakeClient()
	svc := NewService(d, fake)
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(op string, vals url.Values) string {
		vals.Set("Action", op)
		vals.Set("Version", "2010-12-01")
		rr := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(vals.Encode()))
		p := &gateway.ParsedRequest{Service: "elasticbeanstalk", Operation: op, Region: "us-east-1", RawBody: []byte(vals.Encode())}
		svc.HandleAWS(rr, req, p, caller)
		return rr.Body.String()
	}
	call("CreateEnvironment", url.Values{"ApplicationName": {"app"}, "EnvironmentName": {"blue"}, "OptionSettings.member.1.Namespace": {"aws:elasticbeanstalk:application:environment"}, "OptionSettings.member.1.OptionName": {"MY_FLAG"}, "OptionSettings.member.1.Value": {"on"}})
	call("CreateEnvironment", url.Values{"ApplicationName": {"app"}, "EnvironmentName": {"green"}})
	call("SwapEnvironmentCNAMEs", url.Values{"SourceEnvironmentName": {"blue"}, "DestinationEnvironmentName": {"green"}})
	descBlue := call("DescribeEnvironments", url.Values{"EnvironmentNames.member.1": {"blue"}})
	if !strings.Contains(descBlue, "green.eb.ingress.localhost") {
		t.Fatalf("expected blue to own green CNAME after swap, got %s", descBlue)
	}
	foundEnv := false
	for _, c := range fake.Containers {
		for _, e := range c.Env {
			if e == "MY_FLAG=on" {
				foundEnv = true
			}
		}
	}
	if !foundEnv {
		t.Fatal("expected aws:elasticbeanstalk:application:environment var MY_FLAG=on injected into container")
	}
}
