package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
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
			name: "firehose update destination s3",
			svc:  "firehose",
			op:   "UpdateDestination",
			body: `{"S3DestinationUpdate":{"RoleARN":"arn:aws:iam::111111111111:role/UpdFh"}}`,
			want: []string{"arn:aws:iam::111111111111:role/UpdFh"},
		},
		{
			name: "firehose opensearch service config",
			svc:  "firehose",
			op:   "CreateDeliveryStream",
			body: `{"AmazonopensearchserviceDestinationConfiguration":{"RoleARN":"arn:aws:iam::111111111111:role/OsFh"}}`,
			want: []string{"arn:aws:iam::111111111111:role/OsFh"},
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
			name: "config put configuration recorder",
			svc:  "config",
			op:   "PutConfigurationRecorder",
			body: `{"ConfigurationRecorder":{"name":"default","roleARN":"arn:aws:iam::111111111111:role/ConfigRole"}}`,
			want: []string{"arn:aws:iam::111111111111:role/ConfigRole"},
		},
		{
			name: "unrelated op returns nil",
			svc:  "dynamodb",
			op:   "PutItem",
			body: `{"TableName":"t"}`,
			want: nil,
		},
		{
			name: "glue create crawler bare role name",
			svc:  "glue",
			op:   "CreateCrawler",
			body: `{"Name":"c1","Role":"GlueCrawlerRole"}`,
			want: []string{"arn:aws:iam::111111111111:role/GlueCrawlerRole"},
		},
		{
			name: "glue create job full arn",
			svc:  "glue",
			op:   "CreateJob",
			body: `{"Name":"j1","Role":"arn:aws:iam::111111111111:role/GlueJobRole"}`,
			want: []string{"arn:aws:iam::111111111111:role/GlueJobRole"},
		},
		{
			name: "codebuild create project",
			svc:  "codebuild",
			op:   "CreateProject",
			body: `{"name":"p1","serviceRole":"arn:aws:iam::111111111111:role/BuildRole"}`,
			want: []string{"arn:aws:iam::111111111111:role/BuildRole"},
		},
		{
			name: "codepipeline create pipeline nested rolearn",
			svc:  "codepipeline",
			op:   "CreatePipeline",
			body: `{"pipeline":{"name":"cp1","roleArn":"arn:aws:iam::111111111111:role/PipeRole"}}`,
			want: []string{"arn:aws:iam::111111111111:role/PipeRole"},
		},
		{
			name: "backup start backup job",
			svc:  "backup",
			op:   "StartBackupJob",
			body: `{"BackupVaultName":"v1","IamRoleArn":"arn:aws:iam::111111111111:role/BkRole"}`,
			want: []string{"arn:aws:iam::111111111111:role/BkRole"},
		},
		{
			name: "cloudformation create stack query role",
			svc:  "cloudformation",
			op:   "CreateStack",
			body: "Action=CreateStack&StackName=s1&RoleARN=arn%3Aaws%3Aiam%3A%3A111111111111%3Arole%2FCfnRole",
			want: []string{"arn:aws:iam::111111111111:role/CfnRole"},
		},
		{
			name: "codebuild start build serviceRoleOverride",
			svc:  "codebuild",
			op:   "StartBuild",
			body: `{"projectName":"p1","serviceRoleOverride":"arn:aws:iam::111111111111:role/OverrideRole"}`,
			want: []string{"arn:aws:iam::111111111111:role/OverrideRole"},
		},
		{
			name: "glue create job ignores Tags.Role",
			svc:  "glue",
			op:   "CreateJob",
			body: `{"Name":"j1","Role":"arn:aws:iam::111111111111:role/RealRole","Tags":{"Role":"etl"}}`,
			want: []string{"arn:aws:iam::111111111111:role/RealRole"},
		},
		{
			name: "glue update job nested JobUpdate.Role",
			svc:  "glue",
			op:   "UpdateJob",
			body: `{"JobName":"j1","JobUpdate":{"Role":"UpdRole"}}`,
			want: []string{"arn:aws:iam::111111111111:role/UpdRole"},
		},
		{
			name: "codepipeline update pipeline",
			svc:  "codepipeline",
			op:   "UpdatePipeline",
			body: `{"pipeline":{"name":"cp1","roleArn":"arn:aws:iam::111111111111:role/PipeUpd"}}`,
			want: []string{"arn:aws:iam::111111111111:role/PipeUpd"},
		},
		{
			name: "backup create selection",
			svc:  "backup",
			op:   "CreateBackupSelection",
			body: `{"BackupSelection":{"SelectionName":"s1","IamRoleArn":"arn:aws:iam::111111111111:role/BkSel"}}`,
			want: []string{"arn:aws:iam::111111111111:role/BkSel"},
		},
		{
			name: "backup start restore job",
			svc:  "backup",
			op:   "StartRestoreJob",
			body: `{"IamRoleArn":"arn:aws:iam::111111111111:role/BkRes"}`,
			want: []string{"arn:aws:iam::111111111111:role/BkRes"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractExecutionRoleARNs(nil, &ParsedRequest{Service: tc.svc, Operation: tc.op}, "111111111111", []byte(tc.body))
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
	gw.syncExecutionRolesToEmulator(ctx, nil, inst, p, sid, acct, body)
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
	gw.syncExecutionRolesToEmulator(ctx, nil, inst, p, sid, acct, body)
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
	gw.syncExecutionRolesToEmulator(ctx, nil, inst, p, sid, acct, missingBody)
	mu.Lock()
	if len(actions) != 0 {
		t.Fatalf("missing role should not sync, got actions=%v", actions)
	}
	mu.Unlock()

	// Cross-account role ARN must NOT be synced into this account's emulator.
	crossBody := []byte(`{"Target":{"Arn":"arn:aws:sqs:us-east-1:` + acct + `:q","RoleArn":"arn:aws:iam::222222222222:role/Other"}}`)
	gw.syncExecutionRolesToEmulator(ctx, nil, inst, p, sid, acct, crossBody)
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
	gw.syncExecutionRolesToEmulator(ctx, nil, inst, p, sid, acct, emptyBody)
	mu.Lock()
	if len(actions) != 0 {
		t.Fatalf("empty trust policy role should not sync, got actions=%v", actions)
	}
	mu.Unlock()

	// Empty accountID must NOT make any HTTP calls.
	gw.syncExecutionRolesToEmulator(ctx, nil, inst, p, sid, "", body)
	mu.Lock()
	if len(actions) != 0 {
		t.Fatalf("empty accountID should not sync, got actions=%v", actions)
	}
	mu.Unlock()

	// Verify url encoding edge case: policy doc parses cleanly as JSON.
	if _, err := url.QueryUnescape(url.QueryEscape(seenDoc)); err != nil {
		t.Fatalf("QueryUnescape: %v", err)
	}
}

func TestPassRoleEnforcedOnExecutionRoleOps(t *testing.T) {
	ctx := context.Background()
	gw, _, sess, caller, iamStore, eval := setupTestGateway(t)

	// Target execution role trusting scheduler.amazonaws.com.
	targetRoleARN, err := iamStore.CreateRole(ctx, sess.ID, "111111111111", "SchedTarget", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "scheduler.amazonaws.com"},
			Action:    iam.StringOrSlice{"sts:AssumeRole"},
		}},
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}

	// Register a scheduler handler so we can verify whether the gateway lets the request through.
	reachedHandler := false
	gw.RegisterService("scheduler", bffTestHandler(func(w http.ResponseWriter, _ *http.Request, _ *ParsedRequest) bool {
		reachedHandler = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ScheduleArn":"arn:aws:scheduler:us-east-1:111111111111:schedule/default/s1"}`))
		return true
	}))

	// Policy grants ONLY scheduler:CreateSchedule (no iam:PassRole).
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "OnlySched", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:   "Allow",
			Action:   iam.StringOrSlice{"scheduler:CreateSchedule"},
			Resource: iam.StringOrSlice{"*"},
		}},
	})
	eval.Invalidate(sess.ID)

	send := func() *httptest.ResponseRecorder {
		payload := `{"ScheduleExpression":"rate(1 hour)","FlexibleTimeWindow":{"Mode":"OFF"},"Target":{"Arn":"arn:aws:sqs:us-east-1:111111111111:q","RoleArn":"` + targetRoleARN + `"}}`
		req := httptest.NewRequest(http.MethodPost, "/schedules/s1", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Arena-Session", sess.ID)
		SignRequestV4(req, []byte(payload), caller.AccessKeyID, caller.SecretAccessKey, "us-east-1", "scheduler", time.Now().UTC())
		rec := httptest.NewRecorder()
		gw.ServeHTTP(rec, req)
		return rec
	}

	rec := send()
	if rec.Code != http.StatusForbidden || reachedHandler || !strings.Contains(rec.Body.String(), "iam:PassRole") {
		t.Fatalf("expected 403 iam:PassRole denial, got code=%d reached=%v body=%s", rec.Code, reachedHandler, rec.Body.String())
	}

	// Grant iam:PassRole scoped to scheduler.amazonaws.com -> must succeed.
	_ = iamStore.PutInlinePolicy(ctx, sess.ID, caller.PrincipalARN, "AllowPassToSched", iam.PolicyDoc{
		Version: "2012-10-17",
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Action:    iam.StringOrSlice{"iam:PassRole"},
			Resource:  iam.StringOrSlice{targetRoleARN},
			Condition: map[string]map[string]any{"StringEquals": {"iam:PassedToService": "scheduler.amazonaws.com"}},
		}},
	})
	eval.Invalidate(sess.ID)

	rec2 := send()
	if rec2.Code != http.StatusOK || !reachedHandler {
		t.Fatalf("expected 200 after granting iam:PassRole, got code=%d reached=%v body=%s", rec2.Code, reachedHandler, rec2.Body.String())
	}
}

type bffTestHandler func(http.ResponseWriter, *http.Request, *ParsedRequest) bool

func (f bffTestHandler) HandleAWS(w http.ResponseWriter, r *http.Request, p *ParsedRequest, _ *sts.CallerIdentity) bool {
	return f(w, r, p)
}

func TestExtractBucketPolicySyncTargets(t *testing.T) {
	cases := []struct {
		name string
		svc  string
		op   string
		body string
		want []string
	}{
		{
			name: "cloudtrail create trail",
			svc:  "cloudtrail",
			op:   "CreateTrail",
			body: `{"Name":"t","S3BucketName":"audit-bkt"}`,
			want: []string{"audit-bkt"},
		},
		{
			name: "cloudtrail update trail",
			svc:  "cloudtrail",
			op:   "UpdateTrail",
			body: `{"Name":"t","S3BucketName":"audit-bkt2"}`,
			want: []string{"audit-bkt2"},
		},
		{
			name: "config put delivery channel",
			svc:  "config",
			op:   "PutDeliveryChannel",
			body: `{"DeliveryChannel":{"name":"default","s3BucketName":"cfg-bkt"}}`,
			want: []string{"cfg-bkt"},
		},
		{
			name: "reject path traversal",
			svc:  "cloudtrail",
			op:   "CreateTrail",
			body: `{"Name":"t","S3BucketName":"../evil"}`,
			want: nil,
		},
		{
			name: "reject slash",
			svc:  "cloudtrail",
			op:   "CreateTrail",
			body: `{"Name":"t","S3BucketName":"a/b"}`,
			want: nil,
		},
		{
			name: "reject query string",
			svc:  "config",
			op:   "PutDeliveryChannel",
			body: `{"DeliveryChannel":{"s3BucketName":"bkt?x=1"}}`,
			want: nil,
		},
		{
			name: "reject dot",
			svc:  "cloudtrail",
			op:   "CreateTrail",
			body: `{"S3BucketName":"."}`,
			want: nil,
		},
		{
			name: "reject dotdot",
			svc:  "cloudtrail",
			op:   "CreateTrail",
			body: `{"S3BucketName":".."}`,
			want: nil,
		},
		{
			name: "reject whitespace inside bucket name",
			svc:  "cloudtrail",
			op:   "CreateTrail",
			body: `{"S3BucketName":"a b"}`,
			want: nil,
		},
		{
			name: "unrelated s3 put object",
			svc:  "s3",
			op:   "PutObject",
			body: `{"S3BucketName":"audit-bkt"}`,
			want: nil,
		},
		{
			name: "unrelated cloudtrail start logging",
			svc:  "cloudtrail",
			op:   "StartLogging",
			body: `{"S3BucketName":"audit-bkt"}`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := extractBucketPolicySyncTargets(&ParsedRequest{Service: tc.svc, Operation: tc.op}, []byte(tc.body))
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

func TestSyncBucketPoliciesToEmulator(t *testing.T) {
	ctx := context.Background()
	st, err := db.Open(filepath.Join(t.TempDir(), "bkt_sync.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	iamStore := iam.NewStore(st)
	sid := "s-bkt-sync"
	acct := "111111111111"
	bucket := "audit-bkt"
	arn := "arn:aws:s3::" + acct + ":" + bucket
	doc := iam.PolicyDoc{
		Statement: []iam.Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "cloudtrail.amazonaws.com"},
			Action:    iam.StringOrSlice{"s3:PutObject"},
			Resource:  iam.StringOrSlice{"arn:aws:s3:::" + bucket + "/AWSLogs/" + acct + "/*"},
			Condition: map[string]map[string]any{
				"StringEquals": {"aws:SourceAccount": acct},
			},
		}},
	}
	if err := iamStore.SetResourcePolicy(ctx, sid, arn, doc); err != nil {
		t.Fatalf("SetResourcePolicy: %v", err)
	}

	type captured struct {
		method string
		path   string
		query  string
		body   string
		auth   string
	}
	var mu sync.Mutex
	var calls []captured
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, captured{
			method: r.Method,
			path:   r.URL.Path,
			query:  r.URL.RawQuery,
			body:   string(b),
			auth:   r.Header.Get("Authorization"),
		})
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	gw := &Gateway{iamStore: iamStore}
	inst := &emulator.Instance{BaseURL: srv.URL, AccessKeyID: "AK", SecretAccessKey: "SK", Region: "us-east-1"}

	// 1. Policy exists -> PUT /audit-bkt?policy with normalized account ID and SigV4 scope /s3/aws4_request.
	pCreate := &ParsedRequest{Service: "cloudtrail", Operation: "CreateTrail", Region: "us-east-1"}
	bodyCreate := []byte(`{"Name":"t","S3BucketName":"` + bucket + `"}`)
	gw.syncBucketPoliciesToEmulator(ctx, inst, pCreate, sid, acct, bodyCreate)

	mu.Lock()
	if len(calls) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 PUT call, got %d (%+v)", len(calls), calls)
	}
	c := calls[0]
	calls = nil
	mu.Unlock()
	if c.method != http.MethodPut || c.path != "/"+bucket || c.query != "policy" {
		t.Fatalf("unexpected request: %s %s?%s", c.method, c.path, c.query)
	}
	if !strings.Contains(c.body, acct) || strings.Contains(c.body, emulatorDefaultAccount) {
		t.Fatalf("expected real account ID %s preserved for Floci, got body=%s", acct, c.body)
	}
	if !strings.Contains(c.auth, "Credential="+acct+"/") || !strings.Contains(c.auth, "/s3/aws4_request") {
		t.Fatalf("expected SigV4 Credential=%s and s3 scope in Authorization header, got %q", acct, c.auth)
	}

	// 2. Policy deleted -> DELETE /audit-bkt?policy so stale policies do not linger.
	if err := iamStore.DeleteResourcePolicy(ctx, sid, arn); err != nil {
		t.Fatalf("DeleteResourcePolicy: %v", err)
	}
	pCfg := &ParsedRequest{Service: "config", Operation: "PutDeliveryChannel", Region: "us-east-1"}
	bodyCfg := []byte(`{"DeliveryChannel":{"name":"default","s3BucketName":"` + bucket + `"}}`)
	gw.syncBucketPoliciesToEmulator(ctx, inst, pCfg, sid, acct, bodyCfg)

	mu.Lock()
	if len(calls) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 DELETE call, got %d (%+v)", len(calls), calls)
	}
	c = calls[0]
	calls = nil
	mu.Unlock()
	if c.method != http.MethodDelete || c.path != "/"+bucket || c.query != "policy" {
		t.Fatalf("unexpected delete request: %s %s?%s", c.method, c.path, c.query)
	}
	if !strings.Contains(c.auth, "/s3/aws4_request") {
		t.Fatalf("expected SigV4 s3 scope on DELETE Authorization header, got %q", c.auth)
	}

	// 3. Empty-statement policy -> DELETE /audit-bkt?policy (do not PUT invalid empty policy).
	if err := iamStore.SetResourcePolicy(ctx, sid, arn, iam.PolicyDoc{}); err != nil {
		t.Fatalf("SetResourcePolicy empty: %v", err)
	}
	gw.syncBucketPoliciesToEmulator(ctx, inst, pCreate, sid, acct, bodyCreate)
	mu.Lock()
	if len(calls) != 1 || calls[0].method != http.MethodDelete {
		mu.Unlock()
		t.Fatalf("expected DELETE for empty-statement policy, got %+v", calls)
	}
	calls = nil
	mu.Unlock()

	// 4. Empty accountID -> 0 HTTP requests.
	gw.syncBucketPoliciesToEmulator(ctx, inst, pCreate, sid, "", bodyCreate)
	mu.Lock()
	gotLen := len(calls)
	mu.Unlock()
	if gotLen != 0 {
		t.Fatalf("expected 0 calls for empty accountID, got %d", gotLen)
	}
}

func TestExtractExecutionRoleARNsDuplicateKeys(t *testing.T) {
	body := []byte(`{"ConfigurationRecorder":{"roleARN":"arn:aws:iam::111111111111:role/Victim","RoleARN":"arn:aws:iam::111111111111:role/Allowed"}}`)
	got := extractExecutionRoleARNs(nil, &ParsedRequest{Service: "config", Operation: "PutConfigurationRecorder"}, "111111111111", body)
	if len(got) != 2 || got[0] != "arn:aws:iam::111111111111:role/Victim" || got[1] != "arn:aws:iam::111111111111:role/Allowed" {
		t.Fatalf("expected both duplicate-key role ARNs, got %v", got)
	}
	req := httptest.NewRequest(http.MethodPost, "/?RoleARN=arn%3Aaws%3Aiam%3A%3A111111111111%3Arole%2FQueryRole", nil)
	cfnBody := []byte("Action=CreateStack&RoleARN=arn%3Aaws%3Aiam%3A%3A111111111111%3Arole%2FFormA&RoleARN=arn%3Aaws%3Aiam%3A%3A111111111111%3Arole%2FFormB")
	gotCFN := extractExecutionRoleARNs(req, &ParsedRequest{Service: "cloudformation", Operation: "CreateStack"}, "111111111111", cfnBody)
	if len(gotCFN) != 3 {
		t.Fatalf("expected all 3 CFN RoleARNs (2 form + 1 query), got %v", gotCFN)
	}
}

func TestNormalizeAccountIDPreservesSlashPaths(t *testing.T) {
	jsonIn := []byte(`{"Key":"backups/111111111111/file.txt"}`)
	if got := string(NormalizeAccountID(jsonIn, "application/json", "111111111111", "000000000000")); got != string(jsonIn) {
		t.Fatalf("NormalizeAccountID corrupted JSON key path: %s", got)
	}
	xmlIn := []byte(`<Key>backups/000000000000/file.txt</Key>`)
	if got := string(NormalizeAccountID(xmlIn, "application/xml", "000000000000", "111111111111")); got != string(xmlIn) {
		t.Fatalf("NormalizeAccountID corrupted XML key path: %s", got)
	}
}
