package servicecatalog

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestServiceCatalogCloudFormationBridge(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "sc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(d)
	var createdStack, deletedStack string
	fakeGW := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		vals, _ := url.ParseQuery(string(raw))
		switch vals.Get("Action") {
		case "CreateStack":
			createdStack = vals.Get("StackName")
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<CreateStackResponse><CreateStackResult><StackId>arn:aws:cloudformation:us-east-1:111111111111:stack/` + createdStack + `/1</StackId></CreateStackResult></CreateStackResponse>`))
		case "DescribeStacks":
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<DescribeStacksResponse><DescribeStacksResult><Stacks><member><Outputs><member><OutputKey>BucketName</OutputKey><OutputValue>my-app-bucket</OutputValue><Description>Created bucket</Description></member></Outputs></member></Stacks></DescribeStacksResult></DescribeStacksResponse>`))
		case "DeleteStack":
			deletedStack = vals.Get("StackName")
			w.WriteHeader(200)
		}
	})
	svc.SetGateway(fakeGW, func(sid string) *sts.CallerIdentity {
		return &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", AccessKeyID: "AKIA", SecretAccessKey: "SEC"}
	})
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}

	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "servicecatalog", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), p, caller) {
			t.Fatalf("%s not handled", op)
		}
		if rr.Code >= 400 {
			t.Fatalf("%s returned %d: %s", op, rr.Code, rr.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	pf := call("CreatePortfolio", map[string]any{"DisplayName": "Core Infra", "ProviderName": "Platform"})
	pfID := pf["PortfolioDetail"].(map[string]any)["Id"].(string)

	pr := call("CreateProduct", map[string]any{
		"Name":  "App Bucket",
		"Owner": "Platform",
		"ProvisioningArtifactParameters": map[string]any{
			"Name": "v1",
			"Info": map[string]string{"TemplateBody": `{"AWSTemplateFormatVersion":"2010-09-09"}`},
		},
	})
	prodID := pr["ProductViewDetail"].(map[string]any)["ProductViewSummary"].(map[string]any)["ProductId"].(string)
	call("AssociateProductWithPortfolio", map[string]any{"PortfolioId": pfID, "ProductId": prodID})

	prov := call("ProvisionProduct", map[string]any{
		"ProductId":              prodID,
		"ProvisionedProductName": "team-bucket",
	})
	ppID := prov["RecordDetail"].(map[string]any)["ProvisionedProductId"].(string)
	if createdStack == "" {
		t.Fatal("expected CloudFormation CreateStack to be called")
	}

	outs := call("GetProvisionedProductOutputs", map[string]any{"ProvisionedProductId": ppID})
	list := outs["Outputs"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["OutputValue"] != "my-app-bucket" {
		t.Fatalf("expected live CFN output, got %+v", outs)
	}

	call("TerminateProvisionedProduct", map[string]any{"ProvisionedProductId": ppID})
	if deletedStack != createdStack {
		t.Fatalf("expected CFN DeleteStack(%s), got %q", createdStack, deletedStack)
	}
}
