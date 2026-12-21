package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

func TestB2SNSBridgeLambdaHTTPAndFilterPolicy(t *testing.T) {
	var mu sync.Mutex
	var lambdaCalls [][]byte
	var httpBodies []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		httpBodies = append(httpBodies, string(b))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	mgr := NewManager(Config{
		HTTPClient: srv.Client(),
		LambdaPolicyChecker: func(_ context.Context, _, _, _, _, svcPrincipal, _, _ string) bool {
			return svcPrincipal == "sns.amazonaws.com"
		},
		LambdaInvoker: func(_ context.Context, _, _, _, _ string, payload []byte, async bool) error {
			mu.Lock()
			lambdaCalls = append(lambdaCalls, payload)
			mu.Unlock()
			return nil
		},
	})

	topicARN := "arn:aws:sns:us-east-1:111111111111:orders"
	fnARN := "arn:aws:lambda:us-east-1:111111111111:function:on-order"

	subForm := url.Values{
		"Action":                   {"Subscribe"},
		"TopicArn":                 {topicARN},
		"Protocol":                 {"lambda"},
		"Endpoint":                 {fnARN},
		"Attributes.entry.1.key":   {"FilterPolicy"},
		"Attributes.entry.1.value": {`{"env":["prod"]}`},
	}
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "sns", Operation: "Subscribe", Status: 200,
		ReqBody:  []byte(subForm.Encode()),
		RespBody: []byte(`<SubscribeResponse><SubscribeResult><SubscriptionArn>` + topicARN + `:sub-1</SubscriptionArn></SubscribeResult></SubscribeResponse>`),
	})

	httpSubForm := url.Values{
		"Action":                   {"Subscribe"},
		"TopicArn":                 {topicARN},
		"Protocol":                 {"http"},
		"Endpoint":                 {srv.URL},
		"Attributes.entry.1.key":   {"RawMessageDelivery"},
		"Attributes.entry.1.value": {"true"},
	}
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "sns", Operation: "Subscribe", Status: 200,
		ReqBody:  []byte(httpSubForm.Encode()),
		RespBody: []byte(`<SubscribeResponse><SubscribeResult><SubscriptionArn>` + topicARN + `:sub-2</SubscriptionArn></SubscribeResult></SubscribeResponse>`),
	})

	// Publish non-matching env=dev -> HTTP gets it (no filter), Lambda does NOT.
	pubDev := url.Values{
		"Action":                                     {"Publish"},
		"TopicArn":                                   {topicARN},
		"Message":                                    {`{"order":"1"}`},
		"MessageAttributes.entry.1.Name":             {"env"},
		"MessageAttributes.entry.1.Value.DataType":   {"String"},
		"MessageAttributes.entry.1.Value.StringValue": {"dev"},
	}
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "sns", Operation: "Publish", Status: 200,
		ReqBody:  []byte(pubDev.Encode()),
		RespBody: []byte(`<PublishResponse><PublishResult><MessageId>m1</MessageId></PublishResult></PublishResponse>`),
	})

	// Publish matching env=prod -> BOTH get it.
	pubProd := url.Values{
		"Action":                                     {"Publish"},
		"TopicArn":                                   {topicARN},
		"Message":                                    {`{"order":"2"}`},
		"MessageAttributes.entry.1.Name":             {"env"},
		"MessageAttributes.entry.1.Value.DataType":   {"String"},
		"MessageAttributes.entry.1.Value.StringValue": {"prod"},
	}
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "sns", Operation: "Publish", Status: 200,
		ReqBody:  []byte(pubProd.Encode()),
		RespBody: []byte(`<PublishResponse><PublishResult><MessageId>m2</MessageId></PublishResult></PublishResponse>`),
	})

	mu.Lock()
	defer mu.Unlock()
	if len(lambdaCalls) != 1 {
		t.Fatalf("expected 1 filtered Lambda call, got %d", len(lambdaCalls))
	}
	if !strings.Contains(string(lambdaCalls[0]), `"EventSource":"aws:sns"`) || !strings.Contains(string(lambdaCalls[0]), `order`) {
		t.Fatalf("unexpected SNS Lambda payload: %s", string(lambdaCalls[0]))
	}
	if len(httpBodies) != 2 || httpBodies[0] != `{"order":"1"}` {
		t.Fatalf("expected 2 raw HTTP deliveries, got %#v", httpBodies)
	}
}

func TestB2S3NotificationParsesQueueTopicAndEventBridge(t *testing.T) {
	xmlCfg := `
<NotificationConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <CloudFunctionConfiguration>
    <Id>l1</Id><CloudFunction>arn:aws:lambda:us-east-1:111111111111:function:fn</CloudFunction><Event>s3:ObjectCreated:*</Event>
  </CloudFunctionConfiguration>
  <QueueConfiguration>
    <Id>q1</Id><Queue>arn:aws:sqs:us-east-1:111111111111:jobs</Queue><Event>s3:ObjectCreated:Put</Event>
  </QueueConfiguration>
  <TopicConfiguration>
    <Id>t1</Id><Topic>arn:aws:sns:us-east-1:111111111111:uploads</Topic><Event>s3:ObjectRemoved:*</Event>
  </TopicConfiguration>
  <EventBridgeConfiguration/>
</NotificationConfiguration>`
	entry, err := parseS3NotificationEntryXML([]byte(xmlCfg))
	if err != nil {
		t.Fatalf("parseS3NotificationEntryXML: %v", err)
	}
	if len(entry.configs) != 1 || len(entry.queueConfigs) != 1 || len(entry.topicConfigs) != 1 || !entry.eventBridgeEnabled {
		t.Fatalf("unexpected parsed entry: %+v", entry)
	}
}

func TestB2EventBridgeInputTransformerAndTimezone(t *testing.T) {
	payload := []byte(`{"detail":{"bucket":{"name":"my-bkt"},"object":{"key":"a.json"}}}`)
	tgt := ebTarget{
		InputTransformer: &ebInputTransformer{
			InputPathsMap: map[string]string{
				"bucket": "$.detail.bucket.name",
				"key":    "$.detail.object.key",
			},
			InputTemplate: `{"b":"<bucket>","k":"<key>"}`,
		},
	}
	got := string(transformTargetPayload(tgt, payload))
	if got != `{"b":"my-bkt","k":"a.json"}` {
		t.Fatalf("unexpected transformed payload: %s", got)
	}

	// America/New_York is UTC-5 in January: 14:30 UTC == 09:30 EST.
	now := time.Date(2026, 1, 15, 14, 30, 0, 0, time.UTC)
	due, oneShot := shouldFireScheduleInTZ("cron(30 9 * * ? *)", "America/New_York", time.Time{}, false, now)
	if !due || oneShot {
		t.Fatalf("expected cron in America/New_York to be due at 14:30 UTC, got due=%v oneShot=%v", due, oneShot)
	}
	dueUTC, _ := shouldFireScheduleInTZ("cron(30 9 * * ? *)", "UTC", time.Time{}, false, now)
	if dueUTC {
		t.Fatalf("expected cron in UTC NOT to be due at 14:30 UTC")
	}
}

func TestB2SecretsManagerFourStepRotation(t *testing.T) {
	var mu sync.Mutex
	var steps []string
	mgr := NewManager(Config{
		LambdaPolicyChecker: func(_ context.Context, _, _, _, _, svcPrincipal, _, _ string) bool {
			return svcPrincipal == "secretsmanager.amazonaws.com"
		},
		LambdaInvokerSync: func(_ context.Context, _, _, _, _ string, payload []byte) ([]byte, error) {
			var m map[string]string
			_ = json.Unmarshal(payload, &m)
			mu.Lock()
			steps = append(steps, m["Step"])
			mu.Unlock()
			return []byte(`{"ok":true}`), nil
		},
	})
	reqBody, _ := json.Marshal(map[string]string{
		"SecretId":           "prod/db",
		"RotationLambdaARN":  "arn:aws:lambda:us-east-1:111111111111:function:rotator",
		"ClientRequestToken": "tok-123",
	})
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "secretsmanager", Operation: "RotateSecret", Status: 200,
		ReqBody: reqBody,
	})
	want := []string{"createSecret", "setSecret", "testSecret", "finishSecret"}
	mu.Lock()
	defer mu.Unlock()
	if len(steps) != len(want) {
		t.Fatalf("expected steps %v, got %v", want, steps)
	}
	for i := range want {
		if steps[i] != want[i] {
			t.Fatalf("step %d: expected %s, got %s", i, want[i], steps[i])
		}
	}
}

func TestB2SecretsManagerScheduledRotationAndCancel(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	mgr := NewManager(Config{
		LambdaPolicyChecker: func(_ context.Context, _, _, _, _, svcPrincipal, _, _ string) bool {
			return svcPrincipal == "secretsmanager.amazonaws.com"
		},
		LambdaInvokerSync: func(_ context.Context, _, _, _, _ string, _ []byte) ([]byte, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return []byte(`{"ok":true}`), nil
		},
	})
	reqBody, _ := json.Marshal(map[string]any{
		"SecretId":          "sched/db",
		"RotationLambdaARN": "arn:aws:lambda:us-east-1:111111111111:function:rotator",
		"RotationRules":     map[string]any{"AutomaticallyAfterDays": 1},
	})
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s-sched", AccountID: "111111111111", Region: "us-east-1",
		Service: "secretsmanager", Operation: "RotateSecret", Status: 200,
		ReqBody: reqBody,
	})
	// Advance past 1 day and trigger scheduled rotation.
	if n := mgr.TriggerDueRotations(context.Background(), time.Now().UTC().Add(25*time.Hour)); n != 1 {
		t.Fatalf("expected 1 due rotation, got %d", n)
	}
	mu.Lock()
	afterTrig := calls
	mu.Unlock()
	if afterTrig != 8 {
		t.Fatalf("expected 8 invocations (initial 4 + scheduled 4), got %d", afterTrig)
	}
	// CancelRotateSecret removes the schedule.
	cancelBody, _ := json.Marshal(map[string]string{"SecretId": "sched/db"})
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s-sched", AccountID: "111111111111", Region: "us-east-1",
		Service: "secretsmanager", Operation: "CancelRotateSecret", Status: 200,
		ReqBody: cancelBody,
	})
	if n := mgr.TriggerDueRotations(context.Background(), time.Now().UTC().Add(72*time.Hour)); n != 0 {
		t.Fatalf("expected 0 due rotations after cancel, got %d", n)
	}
}

func TestB2NativeEC2EventTriggersRule(t *testing.T) {
	var mu sync.Mutex
	var got []byte
	mgr := NewManager(Config{
		LambdaPolicyChecker: func(_ context.Context, _, _, _, _, svcPrincipal, _, _ string) bool {
			return svcPrincipal == "events.amazonaws.com"
		},
		LambdaInvoker: func(_ context.Context, _, _, _, _ string, payload []byte, _ bool) error {
			mu.Lock()
			got = payload
			mu.Unlock()
			return nil
		},
	})
	putRule, _ := json.Marshal(map[string]string{
		"Name":         "ec2-stop",
		"EventPattern": `{"source":["aws.ec2"],"detail-type":["EC2 Instance State-change Notification"],"detail":{"state":["stopped"]}}`,
	})
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "events", Operation: "PutRule", Status: 200, ReqBody: putRule,
	})
	putTgt, _ := json.Marshal(map[string]any{
		"Rule":    "ec2-stop",
		"Targets": []map[string]string{{"Id": "1", "Arn": "arn:aws:lambda:us-east-1:111111111111:function:alert"}},
	})
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "events", Operation: "PutTargets", Status: 200, ReqBody: putTgt,
	})
	mgr.HandlePostResponse(gateway.PostResponseEvent{
		SessionID: "s1", AccountID: "111111111111", Region: "us-east-1",
		Service: "ec2", Operation: "StopInstances", Status: 200,
		Request: httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(nil)),
	})
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(string(got), `"aws.ec2"`) || !strings.Contains(string(got), `"stopped"`) {
		t.Fatalf("expected native ec2 stopped event, got %s", string(got))
	}
}
