package globalaccelerator

import (
	"context"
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

func TestGlobalAcceleratorWeightedProxy(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "ga.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()

	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("backend-ok"))
	}))
	defer up.Close()

	svc := NewService(d)
	svc.SetActiveSessionFunc(func() string { return "s1" })
	caller := &sts.CallerIdentity{SessionID: "s1", AccountID: "111111111111"}
	call := func(op, reg string, body map[string]any) map[string]any {
		raw, _ := json.Marshal(body)
		rr := httptest.NewRecorder()
		svc.HandleAWS(rr, httptest.NewRequest(http.MethodPost, "/", nil), &gateway.ParsedRequest{Service: "globalaccelerator", Operation: op, Region: reg, RawBody: raw}, caller)
		var out map[string]any
		_ = json.Unmarshal(rr.Body.Bytes(), &out)
		return out
	}

	acc := call("CreateAccelerator", "us-west-2", map[string]any{"Name": "edge-ga", "Enabled": true})["Accelerator"].(map[string]any)
	// Same accelerator visible from us-east-1 (global normalization!)
	list := call("ListAccelerators", "us-east-1", map[string]any{})["Accelerators"].([]any)
	if len(list) != 1 {
		t.Fatalf("expected global accelerator visible in us-east-1, got %+v", list)
	}
	lis := call("CreateListener", "us-west-2", map[string]any{"AcceleratorArn": acc["AcceleratorArn"], "Protocol": "TCP", "PortRanges": []map[string]int{{"FromPort": 80, "ToPort": 80}}})["Listener"].(map[string]any)
	call("CreateEndpointGroup", "us-west-2", map[string]any{
		"ListenerArn":            lis["ListenerArn"],
		"EndpointGroupRegion":    "us-east-1",
		"TrafficDialPercentage":  100,
		"EndpointConfigurations": []map[string]any{{"EndpointId": up.URL, "Weight": 1}},
	})

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Host = acc["DnsName"].(string)
	rr := httptest.NewRecorder()
	svc.ServeGA(rr, req)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "backend-ok") {
		t.Fatalf("GA proxy failed: %d %s", rr.Code, rr.Body.String())
	}

	// ARN endpoint resolution via SetEndpointResolver
	svc.SetEndpointResolver(func(_ context.Context, _, _, endpointID string) (string, bool) {
		if strings.Contains(endpointID, ":loadbalancer/app/my-alb/") {
			return up.URL, true
		}
		return "", false
	})
	acc2 := call("CreateAccelerator", "us-west-2", map[string]any{"Name": "alb-ga", "Enabled": true})["Accelerator"].(map[string]any)
	lis2 := call("CreateListener", "us-west-2", map[string]any{"AcceleratorArn": acc2["AcceleratorArn"], "Protocol": "TCP", "PortRanges": []map[string]int{{"FromPort": 80, "ToPort": 80}}})["Listener"].(map[string]any)
	call("CreateEndpointGroup", "us-west-2", map[string]any{
		"ListenerArn":            lis2["ListenerArn"],
		"EndpointGroupRegion":    "us-east-1",
		"TrafficDialPercentage":  100,
		"EndpointConfigurations": []map[string]any{{"EndpointId": "arn:aws:elasticloadbalancing:us-east-1:111111111111:loadbalancer/app/my-alb/abc", "Weight": 1}},
	})
	req2 := httptest.NewRequest(http.MethodGet, "/alb", nil)
	req2.Host = acc2["DnsName"].(string)
	rr2 := httptest.NewRecorder()
	svc.ServeGA(rr2, req2)
	if rr2.Code != 200 || !strings.Contains(rr2.Body.String(), "backend-ok") {
		t.Fatalf("GA ALB ARN resolution failed: %d %s", rr2.Code, rr2.Body.String())
	}
}
