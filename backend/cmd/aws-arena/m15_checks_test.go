package main

import (
	"context"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/arena"
)

func TestM15ChecksRemediation(t *testing.T) {
	ctx := context.Background()
	sess := &arena.Session{ID: "s-test", AccountID: "111111111111", Regions: []string{"us-east-1"}}

	// 1. Unknown actions on guardduty / scheduler / es must error (not fall through).
	for _, tc := range []arena.ActionStep{
		{Service: "guardduty", Action: "UnknownOp"},
		{Service: "scheduler", Action: "UnknownOp"},
		{Service: "es", Action: "UnknownOp"},
	} {
		if _, _, _, _, handled, err := buildM15ActionRequest(ctx, tc, "us-east-1"); !handled || err == nil {
			t.Fatalf("expected error for %s:%s, got handled=%v err=%v", tc.Service, tc.Action, handled, err)
		}
	}

	// 2. cfn_stack COMPLETE must reject ROLLBACK_COMPLETE & DELETE_COMPLETE.
	for _, st := range []string{"ROLLBACK_COMPLETE", "DELETE_COMPLETE"} {
		ok, _, handled := evaluateM15ResourceAssert(ctx, sess, "111111111111", arena.CheckSpec{
			Params: map[string]any{"kind": "cfn_stack", "name": "stk", "status": "COMPLETE"},
		}, nil, nil, func(context.Context, *arena.Session, string, string, string, string, map[string]string, []byte) (int, string, error) {
			return 200, `<DescribeStacksResponse><DescribeStacksResult><Stacks><member><StackName>stk</StackName><StackStatus>` + st + `</StackStatus></member></Stacks></DescribeStacksResult></DescribeStacksResponse>`, nil
		})
		if !handled || ok {
			t.Fatalf("expected cfn_stack to reject %s", st)
		}
	}

	// 3. s3_public_access_block must require all 4 booleans.
	ok, _, _ := evaluateM15ResourceAssert(ctx, sess, "111111111111", arena.CheckSpec{
		Params: map[string]any{"kind": "s3_public_access_block", "name": "bkt"},
	}, nil, nil, func(context.Context, *arena.Session, string, string, string, string, map[string]string, []byte) (int, string, error) {
		return 200, `<PublicAccessBlockConfiguration><BlockPublicAcls>true</BlockPublicAcls><IgnorePublicAcls>false</IgnorePublicAcls><BlockPublicPolicy>true</BlockPublicPolicy><RestrictPublicBuckets>true</RestrictPublicBuckets></PublicAccessBlockConfiguration>`, nil
	})
	if ok {
		t.Fatalf("expected s3_public_access_block to fail when IgnorePublicAcls=false")
	}

	// 4. Exact JSON equality on lambda_alias, schedule, opensearch_domain (no substring false positives).
	ok, _, _ = evaluateM15ResourceAssert(ctx, sess, "111111111111", arena.CheckSpec{
		Params: map[string]any{"kind": "lambda_alias", "function_name": "fn", "name": "prod"},
	}, nil, nil, func(context.Context, *arena.Session, string, string, string, string, map[string]string, []byte) (int, string, error) {
		return 200, `{"Name":"preprod","Description":"mentions prod"}`, nil
	})
	if ok {
		t.Fatalf("expected lambda_alias to reject substring match")
	}
	ok, _, _ = evaluateM15ResourceAssert(ctx, sess, "111111111111", arena.CheckSpec{
		Params: map[string]any{"kind": "schedule", "name": "daily"},
	}, nil, nil, func(context.Context, *arena.Session, string, string, string, string, map[string]string, []byte) (int, string, error) {
		return 200, `{"Name":"not-daily","Description":"daily job"}`, nil
	})
	if ok {
		t.Fatalf("expected schedule to reject substring match")
	}
	ok, _, _ = evaluateM15ResourceAssert(ctx, sess, "111111111111", arena.CheckSpec{
		Params: map[string]any{"kind": "opensearch_domain", "name": "logs"},
	}, nil, nil, func(context.Context, *arena.Session, string, string, string, string, map[string]string, []byte) (int, string, error) {
		return 200, `{"DomainStatus":{"DomainName":"logs-archive"}}`, nil
	})
	if ok {
		t.Fatalf("expected opensearch_domain to reject substring match")
	}

	// 5. route53_record normalizes trailing dot/case on CNAME values.
	ok, _, _ = evaluateM15ResourceAssert(ctx, sess, "111111111111", arena.CheckSpec{
		Params: map[string]any{"kind": "route53_record", "hosted_zone_id": "/hostedzone/Z123", "name": "_abc.example.com.", "record_type": "CNAME", "value": "val.acm-validations.aws."},
	}, nil, nil, func(context.Context, *arena.Session, string, string, string, string, map[string]string, []byte) (int, string, error) {
		return 200, `<ListResourceRecordSetsResponse><ResourceRecordSets><ResourceRecordSet><Name>_abc.example.com</Name><Type>CNAME</Type><ResourceRecords><ResourceRecord><Value>VAL.ACM-VALIDATIONS.AWS</Value></ResourceRecord></ResourceRecords></ResourceRecordSet></ResourceRecordSets></ListResourceRecordSetsResponse>`, nil
	})
	if !ok {
		t.Fatalf("expected route53_record CNAME normalization match")
	}
}
