package gateway

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestM10SchedulerRoutesAndJSONResourceExtraction(t *testing.T) {
	sign := func(req *http.Request, svc string) *http.Request {
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=AKIA1234/20261219/us-east-1/"+svc+"/aws4_request, SignedHeaders=host, Signature=deadbeef")
		return req
	}
	arn := url.PathEscape("arn:aws:scheduler:us-east-1:111111111111:schedule/default/daily")
	cases := []struct {
		method string
		path   string
		wantOp string
	}{
		{http.MethodGet, "/schedules", "ListSchedules"},
		{http.MethodGet, "/schedules/", "ListSchedules"},
		{http.MethodPost, "/schedules/daily", "CreateSchedule"},
		{http.MethodGet, "/schedules/daily", "GetSchedule"},
		{http.MethodPut, "/schedules/daily", "UpdateSchedule"},
		{http.MethodDelete, "/schedules/daily", "DeleteSchedule"},
		{http.MethodGet, "/schedule-groups", "ListScheduleGroups"},
		{http.MethodPost, "/schedule-groups/ops", "CreateScheduleGroup"},
		{http.MethodGet, "/schedule-groups/ops", "GetScheduleGroup"},
		{http.MethodDelete, "/schedule-groups/ops", "DeleteScheduleGroup"},
		{http.MethodGet, "/tags/" + arn, "ListTagsForResource"},
		{http.MethodPost, "/tags/" + arn, "TagResource"},
		{http.MethodDelete, "/tags/" + arn, "UntagResource"},
	}
	for _, tc := range cases {
		req := sign(httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)), "scheduler")
		p, err := ClassifyRequest(req, []byte(`{}`))
		if err != nil || p.Operation != tc.wantOp || p.Protocol != "rest-json" {
			t.Fatalf("scheduler %s %s -> op=%q proto=%q err=%v; want %q rest-json", tc.method, tc.path, p.Operation, p.Protocol, err, tc.wantOp)
		}
	}

	// Verify tags route extracts unescaped ARN.
	tagReq := sign(httptest.NewRequest(http.MethodPost, "/tags/"+arn, strings.NewReader(`{}`)), "scheduler")
	tp, err := ClassifyRequest(tagReq, []byte(`{}`))
	if err != nil || len(tp.ResourceARNs) != 1 || tp.ResourceARNs[0] != "arn:aws:scheduler:us-east-1:111111111111:schedule/default/daily" {
		t.Fatalf("expected unescaped scheduler ARN, got %+v err=%v", tp.ResourceARNs, err)
	}

	// Verify Firehose DeliveryStreamName extraction.
	fhBody := []byte(`{"DeliveryStreamName":"logs-to-s3"}`)
	fhReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(fhBody))), "firehose")
	fhReq.Header.Set("X-Amz-Target", "Firehose_20150804.DescribeDeliveryStream")
	fhp, err := ClassifyRequest(fhReq, fhBody)
	if err != nil || len(fhp.ResourceARNs) != 1 || fhp.ResourceARNs[0] != "arn:aws:firehose:us-east-1:*:deliverystream/logs-to-s3" {
		t.Fatalf("expected firehose ARN, got %+v err=%v", fhp.ResourceARNs, err)
	}

	// Verify EventBridge EventBusName extraction.
	ebBody := []byte(`{"EventBusName":"orders-bus","Name":"r1"}`)
	ebReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(ebBody))), "events")
	ebReq.Header.Set("X-Amz-Target", "AWSEvents.PutRule")
	ebp, err := ClassifyRequest(ebReq, ebBody)
	if err != nil || len(ebp.ResourceARNs) != 1 || ebp.ResourceARNs[0] != "arn:aws:events:us-east-1:*:event-bus/orders-bus" {
		t.Fatalf("expected events bus ARN, got %+v err=%v", ebp.ResourceARNs, err)
	}

	// Verify Step Functions executionArn extraction.
	sfBody := []byte(`{"executionArn":"arn:aws:states:us-east-1:111111111111:execution:sm:e1"}`)
	sfReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(sfBody))), "states")
	sfReq.Header.Set("X-Amz-Target", "AWSStepFunctions.GetExecutionHistory")
	sfp, err := ClassifyRequest(sfReq, sfBody)
	if err != nil || len(sfp.ResourceARNs) != 1 || !strings.Contains(sfp.ResourceARNs[0], ":execution:sm:e1") {
		t.Fatalf("expected executionArn extracted, got %+v err=%v", sfp.ResourceARNs, err)
	}
}
