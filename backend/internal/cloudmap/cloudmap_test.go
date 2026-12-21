package cloudmap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestCloudMapEndToEndAndDNS(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(filepath.Join(t.TempDir(), "cm.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	svc := NewService(NewStore(d))
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "123456789012"}

	call := func(op string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		p := &gateway.ParsedRequest{Service: "servicediscovery", Operation: op, Region: "us-east-1", RawBody: raw}
		req := httptest.NewRequest(http.MethodPost, "/", nil)
		rr := httptest.NewRecorder()
		if !svc.HandleAWS(rr, req, p, caller) {
			t.Fatalf("op %s not handled", op)
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("op %s status %d: %s", op, rr.Code, rr.Body.String())
		}
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	opResp := call("CreatePrivateDnsNamespace", map[string]any{"Name": "local.internal", "Vpc": "vpc-1"})
	op := call("GetOperation", map[string]any{"OperationId": opResp["OperationId"]})
	nsID := op["Operation"].(map[string]any)["Targets"].(map[string]any)["NAMESPACE"].(string)

	svResp := call("CreateService", map[string]any{"Name": "api", "NamespaceId": nsID})
	svID := svResp["Service"].(map[string]any)["Id"].(string)

	call("RegisterInstance", map[string]any{
		"ServiceId":  svID,
		"InstanceId": "i-1",
		"Attributes": map[string]string{"AWS_INSTANCE_IPV4": "10.0.1.25", "AWS_INSTANCE_PORT": "8080"},
	})

	disc := call("DiscoverInstances", map[string]any{"NamespaceName": "local.internal", "ServiceName": "api"})
	insts := disc["Instances"].([]any)
	if len(insts) != 1 {
		t.Fatalf("expected 1 instance, got %d", len(insts))
	}

	recs := svc.DNSRecordsForVPC(ctx, "s1", "123456789012", "vpc-1")
	var hasA, hasSRV bool
	for _, r := range recs {
		if r.Name == "api.local.internal" && r.Type == "A" && len(r.Values) == 1 && r.Values[0] == "10.0.1.25" {
			hasA = true
		}
		if r.Name == "api.local.internal" && r.Type == "SRV" && len(r.Values) == 1 {
			hasSRV = true
		}
	}
	if !hasA || !hasSRV {
		t.Fatalf("expected A and SRV records, got %+v", recs)
	}

	call("DeregisterInstance", map[string]any{"ServiceId": svID, "InstanceId": "i-1"})
	call("DeleteService", map[string]any{"Id": svID})
	call("DeleteNamespace", map[string]any{"Id": nsID})
}
