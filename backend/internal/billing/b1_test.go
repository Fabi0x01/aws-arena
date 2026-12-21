package billing

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/ec2cp"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

func TestBillingB1MemberIsolationAndNotificationAuthGuard(t *testing.T) {
	ctx := context.Background()
	d, err := db.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ec2s := ec2cp.NewStore(d)
	est := NewEstimator(d)
	svc := NewService(d, est)
	svc.SetManagementAccountFunc(func(_ context.Context, _ string) string { return "111111111111" })

	sid := "sess-bill-b1"
	_ = ec2s.Put(ctx, sid, "111111111111", "us-east-1", "instance", "i-mgmt", ec2cp.Instance{ID: "i-mgmt", AccountID: "111111111111", Region: "us-east-1", InstanceType: "m5.xlarge", State: "running"})
	_ = ec2s.Put(ctx, sid, "222222222222", "us-east-1", "instance", "i-mem", ec2cp.Instance{ID: "i-mem", AccountID: "222222222222", Region: "us-east-1", InstanceType: "t3.micro", State: "running"})

	mgmt := &sts.CallerIdentity{SessionID: sid, AccountID: "111111111111", IsRoot: false}
	mem := &sts.CallerIdentity{SessionID: sid, AccountID: "222222222222", IsRoot: false}
	call := func(c *sts.CallerIdentity, service, op, body string) (int, []byte) {
		rec := httptest.NewRecorder()
		pr := &gateway.ParsedRequest{Service: service, Operation: op, RawBody: []byte(body)}
		svc.HandleAWS(rec, nil, pr, c)
		return rec.Code, rec.Body.Bytes()
	}

	// Member account CE must NOT include management account spend.
	_, mRaw := call(mgmt, "ce", "GetCostAndUsage", `{"Metrics":["UnblendedCost"]}`)
	_, memRaw := call(mem, "ce", "GetCostAndUsage", `{"Metrics":["UnblendedCost"]}`)
	var mResp, memResp struct {
		ResultsByTime []struct {
			Total struct {
				UnblendedCost struct {
					Amount string `json:"Amount"`
				} `json:"UnblendedCost"`
			} `json:"Total"`
		} `json:"ResultsByTime"`
	}
	_ = json.Unmarshal(mRaw, &mResp)
	_ = json.Unmarshal(memRaw, &memResp)
	if mResp.ResultsByTime[0].Total.UnblendedCost.Amount == memResp.ResultsByTime[0].Total.UnblendedCost.Amount {
		t.Fatalf("expected member account CE spend to differ from org-wide mgmt spend: both=%s", mResp.ResultsByTime[0].Total.UnblendedCost.Amount)
	}

	// Cross-account Budget notification endpoints must return 403.
	for _, op := range []string{"CreateNotification", "DescribeNotificationsForBudget", "DeleteNotification"} {
		code, _ := call(mem, "budgets", op, `{"AccountId":"111111111111","BudgetName":"org-budget"}`)
		if code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-account %s, got %d", op, code)
		}
	}
}
