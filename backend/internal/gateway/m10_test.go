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

	// Verify EventBridge PutRule extracts rule ARN (including custom bus).
	ebBody := []byte(`{"EventBusName":"orders-bus","Name":"r1"}`)
	ebReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(ebBody))), "events")
	ebReq.Header.Set("X-Amz-Target", "AWSEvents.PutRule")
	ebp, err := ClassifyRequest(ebReq, ebBody)
	if err != nil || len(ebp.ResourceARNs) != 1 || ebp.ResourceARNs[0] != "arn:aws:events:us-east-1:*:rule/orders-bus/r1" {
		t.Fatalf("expected events rule ARN, got %+v err=%v", ebp.ResourceARNs, err)
	}

	// Verify EventBridge CreateEventBus uses Name -> event-bus ARN.
	cbBody := []byte(`{"Name":"orders-bus"}`)
	cbReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(cbBody))), "events")
	cbReq.Header.Set("X-Amz-Target", "AWSEvents.CreateEventBus")
	cbp, err := ClassifyRequest(cbReq, cbBody)
	if err != nil || len(cbp.ResourceARNs) != 1 || cbp.ResourceARNs[0] != "arn:aws:events:us-east-1:*:event-bus/orders-bus" {
		t.Fatalf("expected events bus ARN from CreateEventBus, got %+v err=%v", cbp.ResourceARNs, err)
	}

	// Verify EventBridge PutEvents extracts deduplicated event-bus ARNs from Entries.
	peBody := []byte(`{"Entries":[{"EventBusName":"orders-bus"},{"EventBusName":"orders-bus"},{"Source":"app"}]}`)
	peReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(peBody))), "events")
	peReq.Header.Set("X-Amz-Target", "AWSEvents.PutEvents")
	pep, err := ClassifyRequest(peReq, peBody)
	if err != nil || len(pep.ResourceARNs) != 2 || pep.ResourceARNs[0] != "arn:aws:events:us-east-1:*:event-bus/orders-bus" || pep.ResourceARNs[1] != "arn:aws:events:us-east-1:*:event-bus/default" {
		t.Fatalf("expected deduplicated PutEvents bus ARNs, got %+v err=%v", pep.ResourceARNs, err)
	}

	// Scheduler non-GET collection route must NOT become ListSchedules.
	badSchedReq := sign(httptest.NewRequest(http.MethodPost, "/schedules", strings.NewReader(`{}`)), "scheduler")
	bsp, err := ClassifyRequest(badSchedReq, []byte(`{}`))
	if err != nil || bsp.Operation == "ListSchedules" {
		t.Fatalf("POST /schedules must not classify as ListSchedules, got op=%q err=%v", bsp.Operation, err)
	}

	// Scheduler item routes populate schedule/group ARNs with groupName.
	delSchedReq := sign(httptest.NewRequest(http.MethodDelete, "/schedules/daily?groupName=ops", nil), "scheduler")
	dsp, err := ClassifyRequest(delSchedReq, nil)
	if err != nil || len(dsp.ResourceARNs) != 1 || dsp.ResourceARNs[0] != "arn:aws:scheduler:us-east-1:*:schedule/ops/daily" {
		t.Fatalf("expected schedule ARN with groupName=ops, got %+v err=%v", dsp.ResourceARNs, err)
	}
	delGrpReq := sign(httptest.NewRequest(http.MethodDelete, "/schedule-groups/ops", nil), "scheduler")
	dgp, err := ClassifyRequest(delGrpReq, nil)
	if err != nil || len(dgp.ResourceARNs) != 1 || dgp.ResourceARNs[0] != "arn:aws:scheduler:us-east-1:*:schedule-group/ops" {
		t.Fatalf("expected schedule-group ARN, got %+v err=%v", dgp.ResourceARNs, err)
	}

	// SNS query ResourceArn and SubscriptionArn extraction.
	snsTagBody := []byte("Action=TagResource&Version=2010-03-31&ResourceArn=arn%3Aaws%3Asns%3Aus-east-1%3A111111111111%3At1")
	snsTagReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(snsTagBody))), "sns")
	snsTagReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	stp, err := ClassifyRequest(snsTagReq, snsTagBody)
	if err != nil || len(stp.ResourceARNs) != 1 || stp.ResourceARNs[0] != "arn:aws:sns:us-east-1:111111111111:t1" {
		t.Fatalf("expected SNS ResourceArn, got %+v err=%v", stp.ResourceARNs, err)
	}
	snsUnsubBody := []byte("Action=Unsubscribe&Version=2010-03-31&SubscriptionArn=arn%3Aaws%3Asns%3Aus-east-1%3A111111111111%3At1%3Asub1")
	snsUnsubReq := sign(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(snsUnsubBody))), "sns")
	snsUnsubReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	sup, err := ClassifyRequest(snsUnsubReq, snsUnsubBody)
	if err != nil || len(sup.ResourceARNs) != 1 || sup.ResourceARNs[0] != "arn:aws:sns:us-east-1:111111111111:t1:sub1" {
		t.Fatalf("expected SNS SubscriptionArn, got %+v err=%v", sup.ResourceARNs, err)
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
