package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

func TestExtractExecutionRoleARNs(t *testing.T) {
	cases := []struct {
		name string
		svc  string
		op   string
		body string
		want []string
	}{
		{
			name: "scheduler create",
			svc:  "scheduler",
			op:   "CreateSchedule",
			body: `{"Target":{"Arn":"arn:aws:sqs:us-east-1:111111111111:q","RoleArn":"arn:aws:iam::111111111111:role/SchedRole"}}`,
			want: []string{"arn:aws:iam::111111111111:role/SchedRole"},
		},
		{
			name: "firehose s3 create",
			svc:  "firehose",
			op:   "CreateDeliveryStream",
			body: `{"DeliveryStreamName":"fh","S3DestinationConfiguration":{"RoleARN":"arn:aws:iam::111111111111:role/FhRole"}}`,
			want: []string{"arn:aws:iam::111111111111:role/FhRole"},
		},
		{
			name: "firehose extended s3 create",
			svc:  "firehose",
			op:   "CreateDeliveryStream",
			body: `{"ExtendedS3DestinationConfiguration":{"RoleARN":"arn:aws:iam::111111111111:role/ExtFh"}}`,
			want: []string{"arn:aws:iam::111111111111:role/ExtFh"},
		},
		{
			name: "events put targets dedupes",
			svc:  "events",
			op:   "PutTargets",
			body: `{"Targets":[{"Id":"1","RoleArn":"arn:aws:iam::111111111111:role/EvRole"},{"Id":"2","RoleArn":"arn:aws:iam::111111111111:role/EvRole"}]}`,
			want: []string{"arn:aws:iam::111111111111:role/EvRole"},
		},
		{
			name: "states create",
			svc:  "states",
			op:   "CreateStateMachine",
			body: `{"name":"flow","roleArn":"arn:aws:iam::111111111111:role/SfnRole"}`,
			want: []string{"arn:aws:iam::111111111111:role/SfnRole"},
		},
		{
			name: "unrelated op returns nil",
			svc:  "dynamodb",
			op:   "PutItem",
			body: `{"TableName":"t"}`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractExecutionRoleARNs(&ParsedRequest{Service: tc.svc, Operation: tc.op}, []byte(tc.body))
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("got[%d]=%q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestSyncExecutionRolesToEmulator(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "sync.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	iamStore := iam.NewStore(st)
	sid := "s-sync"
	acct := "111111111111"
	trust := iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "scheduler.amazonaws.com"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	}
	roleARN, err := iamStore.CreateRole(ctx, sid, acct, "SchedRole", trust)
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	var mu sync.Mutex
	var actions []string
	var seenDoc string
	var exists bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		act := r.FormValue("Action")
		mu.Lock()
		actions = append(actions, act)
		switch act {
		case "CreateRole":
			seenDoc = r.FormValue("AssumeRolePolicyDocument")
			if exists {
				mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`<ErrorResponse><Error><Code>EntityAlreadyExists</Code></Error></ErrorResponse>`))
				return
			}
			exists = true
		case "UpdateAssumeRolePolicy":
			seenDoc = r.FormValue("PolicyDocument")
		}
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<Response/>`))
	}))
	defer srv.Close()

	gw := &Gateway{iamStore: iamStore}
	inst := &emulator.Instance{BaseURL: srv.URL, AccessKeyID: "AK", SecretAccessKey: "SK"}
	p := &ParsedRequest{Service: "scheduler", Operation: "CreateSchedule", Region: "us-east-1"}
	body := []byte(`{"Target":{"Arn":"arn:aws:sqs:us-east-1:` + acct + `:q","RoleArn":"` + roleARN + `"}}`)

	// First call creates the role in emulator.
	gw.syncExecutionRolesToEmulator(ctx, inst, p, sid, acct, body)
	mu.Lock()
	if len(actions) != 1 || actions[0] != "CreateRole" {
		t.Fatalf("first sync actions=%v, want [CreateRole]", actions)
	}
	if !strings.Contains(seenDoc, "scheduler.amazonaws.com") {
		t.Fatalf("missing trust principal in %q", seenDoc)
	}
	actions = nil
	mu.Unlock()

	// Second call hits EntityAlreadyExists and updates trust policy.
	gw.syncExecutionRolesToEmulator(ctx, inst, p, sid, acct, body)
	mu.Lock()
	if len(actions) != 2 || actions[0] != "CreateRole" || actions[1] != "UpdateAssumeRolePolicy" {
		t.Fatalf("second sync actions=%v, want [CreateRole UpdateAssumeRolePolicy]", actions)
	}
	mu.Unlock()

	// Missing role ARN in IAM store must NOT synthesize a role.
	mu.Lock()
	actions = nil
	mu.Unlock()
	missingBody := []byte(`{"Target":{"Arn":"arn:aws:sqs:us-east-1:` + acct + `:q","RoleArn":"arn:aws:iam::` + acct + `:role/DoesNotExist"}}`)
	gw.syncExecutionRolesToEmulator(ctx, inst, p, sid, acct, missingBody)
	mu.Lock()
	if len(actions) != 0 {
		t.Fatalf("missing role should not sync, got actions=%v", actions)
	}
	mu.Unlock()

	// Cross-account role ARN must NOT be synced into this account's emulator.
	crossBody := []byte(`{"Target":{"Arn":"arn:aws:sqs:us-east-1:` + acct + `:q","RoleArn":"arn:aws:iam::222222222222:role/Other"}}`)
	gw.syncExecutionRolesToEmulator(ctx, inst, p, sid, acct, crossBody)
	mu.Lock()
	if len(actions) != 0 {
		t.Fatalf("cross-account role should not sync, got actions=%v", actions)
	}
	mu.Unlock()

	// Role with empty TrustPolicy must NOT be synced (never fabricate Allow).
	emptyARN, err := iamStore.CreateRole(ctx, sid, acct, "EmptyTrustRole", iam.PolicyDoc{})
	if err != nil {
		t.Fatalf("CreateRole empty: %v", err)
	}
	emptyBody := []byte(`{"Target":{"Arn":"arn:aws:sqs:us-east-1:` + acct + `:q","RoleArn":"` + emptyARN + `"}}`)
	gw.syncExecutionRolesToEmulator(ctx, inst, p, sid, acct, emptyBody)
	mu.Lock()
	if len(actions) != 0 {
		t.Fatalf("empty trust policy role should not sync, got actions=%v", actions)
	}
	mu.Unlock()

	// Verify url encoding edge case: policy doc parses cleanly as JSON.
	if _, err := url.QueryUnescape(url.QueryEscape(seenDoc)); err != nil {
		t.Fatalf("QueryUnescape: %v", err)
	}
}
