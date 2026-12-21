package gateway

import (
	"bytes"
	"net/http/httptest"
	"testing"
	"time"
)

func TestClassifyM20RESTAndDualSES(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name     string
		svc      string
		method   string
		path     string
		headers  map[string]string
		body     string
		wantOp   string
		wantAct  string
		wantProt string
	}{
		{name: "appsync list apis", svc: "appsync", method: "GET", path: "/v1/apis", wantOp: "ListGraphqlApis", wantAct: "appsync:ListGraphqlApis", wantProt: "rest-json"},
		{name: "appsync create api", svc: "appsync", method: "POST", path: "/v1/apis", body: `{"name":"gql"}`, wantOp: "CreateGraphqlApi", wantAct: "appsync:CreateGraphqlApi", wantProt: "rest-json"},
		{name: "pipes list", svc: "pipes", method: "GET", path: "/v1/pipes", wantOp: "ListPipes", wantAct: "pipes:ListPipes", wantProt: "rest-json"},
		{name: "pipes create", svc: "pipes", method: "POST", path: "/v1/pipes/my-pipe", body: `{}`, wantOp: "CreatePipe", wantAct: "pipes:CreatePipe", wantProt: "rest-json"},
		{name: "ses v1 query", svc: "ses", method: "POST", path: "/", headers: map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, body: "Action=VerifyEmailIdentity&EmailAddress=a%40b.com", wantOp: "VerifyEmailIdentity", wantAct: "ses:VerifyEmailIdentity", wantProt: "query"},
		{name: "ses v2 create identity", svc: "ses", method: "POST", path: "/v2/email/identities", body: `{"EmailIdentity":"a@b.com"}`, wantOp: "CreateEmailIdentity", wantAct: "ses:CreateEmailIdentity", wantProt: "rest-json"},
		{name: "ses v2 list identities", svc: "ses", method: "GET", path: "/v2/email/identities", wantOp: "ListEmailIdentities", wantAct: "ses:ListEmailIdentities", wantProt: "rest-json"},
		{name: "ses v2 send email", svc: "ses", method: "POST", path: "/v2/email/outbound-emails", body: `{}`, wantOp: "SendEmail", wantAct: "ses:SendEmail", wantProt: "rest-json"},
		{name: "kafka list clusters v2", svc: "kafka", method: "GET", path: "/api/v2/clusters", wantOp: "ListClustersV2", wantAct: "kafka:ListClustersV2", wantProt: "rest-json"},
		{name: "kafka create config", svc: "kafka", method: "POST", path: "/v1/configurations", body: `{}`, wantOp: "CreateConfiguration", wantAct: "kafka:CreateConfiguration", wantProt: "rest-json"},
		{name: "mq list brokers", svc: "mq", method: "GET", path: "/v1/brokers", wantOp: "ListBrokers", wantAct: "mq:ListBrokers", wantProt: "rest-json"},
		{name: "mq create broker", svc: "mq", method: "POST", path: "/v1/brokers", body: `{}`, wantOp: "CreateBroker", wantAct: "mq:CreateBroker", wantProt: "rest-json"},
		{name: "batch submit job", svc: "batch", method: "POST", path: "/v1/submitjob", body: `{}`, wantOp: "SubmitJob", wantAct: "batch:SubmitJob", wantProt: "rest-json"},
		{name: "batch describe ce", svc: "batch", method: "POST", path: "/v1/describecomputeenvironments", body: `{}`, wantOp: "DescribeComputeEnvironments", wantAct: "batch:DescribeComputeEnvironments", wantProt: "rest-json"},
		{name: "appconfig list apps", svc: "appconfig", method: "GET", path: "/applications", wantOp: "ListApplications", wantAct: "appconfig:ListApplications", wantProt: "rest-json"},
		{name: "appconfig list strategies", svc: "appconfig", method: "GET", path: "/deploymentstrategies", wantOp: "ListDeploymentStrategies", wantAct: "appconfig:ListDeploymentStrategies", wantProt: "rest-json"},
		{name: "resource-groups list", svc: "resource-groups", method: "POST", path: "/groups-list", body: `{}`, wantOp: "ListGroups", wantAct: "resource-groups:ListGroups", wantProt: "rest-json"},
		{name: "resource-groups tags", svc: "resource-groups", method: "GET", path: "/resources/arn%3Aaws%3As3%3A%3A%3Ab/tags", wantOp: "GetTags", wantAct: "resource-groups:GetTags", wantProt: "rest-json"},
		{name: "ram create share", svc: "ram", method: "POST", path: "/createresourceshare", body: `{}`, wantOp: "CreateResourceShare", wantAct: "ram:CreateResourceShare", wantProt: "rest-json"},
		{name: "ram get shares", svc: "ram", method: "POST", path: "/getresourceshares", body: `{}`, wantOp: "GetResourceShares", wantAct: "ram:GetResourceShares", wantProt: "rest-json"},
		{name: "ram get invitations", svc: "ram", method: "POST", path: "/getresourceshareinvitations", body: `{}`, wantOp: "GetResourceShareInvitations", wantAct: "ram:GetResourceShareInvitations", wantProt: "rest-json"},
		{name: "securityhub describe hub", svc: "securityhub", method: "GET", path: "/accounts", wantOp: "DescribeHub", wantAct: "securityhub:DescribeHub", wantProt: "rest-json"},
		{name: "securityhub describe standards", svc: "securityhub", method: "GET", path: "/standards", wantOp: "DescribeStandards", wantAct: "securityhub:DescribeStandards", wantProt: "rest-json"},
		{name: "securityhub get subscriptions", svc: "securityhub", method: "GET", path: "/standards/subscriptions", wantOp: "GetEnabledStandards", wantAct: "securityhub:GetEnabledStandards", wantProt: "rest-json"},
		{name: "securityhub enable", svc: "securityhub", method: "POST", path: "/accounts", body: `{}`, wantOp: "EnableSecurityHub", wantAct: "securityhub:EnableSecurityHub", wantProt: "rest-json"},
		{name: "securityhub update control", svc: "securityhub", method: "PATCH", path: "/standards/control/arn%3Aaws%3Asecurityhub%3Aus-east-1%3A111111111111%3Acontrol%2Faws-foundational-security-best-practices%2Fv%2F1.0.0%2FEC2.19", body: `{}`, wantOp: "UpdateStandardsControl", wantAct: "securityhub:UpdateStandardsControl", wantProt: "rest-json"},
		{name: "tagging prefix", svc: "tagging", method: "POST", path: "/", headers: map[string]string{"X-Amz-Target": "ResourceGroupsTaggingAPI_20170126.GetResources"}, body: `{}`, wantOp: "GetResources", wantAct: "tag:GetResources", wantProt: "json-1.1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader([]byte(tc.body)))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			SignRequestV4(req, []byte(tc.body), "AKIAEXAMPLE", "SECRETEXAMPLE", "us-east-1", tc.svc, now)
			p, err := ClassifyRequest(req, []byte(tc.body))
			if err != nil {
				t.Fatalf("ClassifyRequest error: %v", err)
			}
			if p.Operation != tc.wantOp || p.Action != tc.wantAct || p.Protocol != tc.wantProt {
				t.Fatalf("got op=%q act=%q prot=%q, want op=%q act=%q prot=%q", p.Operation, p.Action, p.Protocol, tc.wantOp, tc.wantAct, tc.wantProt)
			}
		})
	}

	for _, g := range []string{"ce", "budgets", "billing", "freetier"} {
		if !isGlobalService(g) {
			t.Fatalf("expected isGlobalService(%q) == true", g)
		}
	}
}
