package iam

import (
	"context"
	"testing"
)

func TestM18EvaluateAnonymousResourceStrict(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-anon-m18"

	cases := []struct {
		name      string
		bucket    string
		statement Statement
		wantAllow bool
	}{
		{
			name:   "wildcard_string_allow",
			bucket: "pub-str",
			statement: Statement{
				Effect:    "Allow",
				Principal: "*",
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::pub-str/*"},
			},
			wantAllow: true,
		},
		{
			name:   "aws_wildcard_map_allow",
			bucket: "pub-aws",
			statement: Statement{
				Effect:    "Allow",
				Principal: map[string]any{"AWS": "*"},
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::pub-aws/*"},
			},
			wantAllow: true,
		},
		{
			name:   "aws_slice_with_wildcard_allow",
			bucket: "pub-slice",
			statement: Statement{
				Effect:    "Allow",
				Principal: map[string]any{"AWS": []string{"arn:aws:iam::111111111111:root", "*"}},
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::pub-slice/*"},
			},
			wantAllow: true,
		},
		{
			name:   "missing_principal_rejected",
			bucket: "no-prin",
			statement: Statement{
				Effect:   "Allow",
				Action:   StringOrSlice{"s3:GetObject"},
				Resource: StringOrSlice{"arn:aws:s3:::no-prin/*"},
			},
			wantAllow: false,
		},
		{
			name:   "not_principal_rejected",
			bucket: "not-prin",
			statement: Statement{
				Effect:       "Allow",
				NotPrincipal: map[string]any{"AWS": "arn:aws:iam::999999999999:root"},
				Action:       StringOrSlice{"s3:GetObject"},
				Resource:     StringOrSlice{"arn:aws:s3:::not-prin/*"},
			},
			wantAllow: false,
		},
		{
			name:   "service_principal_rejected",
			bucket: "svc-prin",
			statement: Statement{
				Effect:    "Allow",
				Principal: map[string]any{"Service": "*"},
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::svc-prin/*"},
			},
			wantAllow: false,
		},
		{
			name:   "literal_anonymous_rejected",
			bucket: "lit-anon",
			statement: Statement{
				Effect:    "Allow",
				Principal: "anonymous",
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::lit-anon/*"},
			},
			wantAllow: false,
		},
		{
			name:   "aws_literal_anonymous_rejected",
			bucket: "aws-anon",
			statement: Statement{
				Effect:    "Allow",
				Principal: map[string]any{"AWS": "anonymous"},
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::aws-anon/*"},
			},
			wantAllow: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::"+tc.bucket, PolicyDoc{
				Version:   "2012-10-17",
				Statement: []Statement{tc.statement},
			}); err != nil {
				t.Fatalf("SetResourcePolicy: %v", err)
			}
			eval.Invalidate(sid)
			dec := eval.EvaluateAnonymousResource(ctx, sid, EvalRequest{
				AccountID: "111111111111",
				Action:    "s3:GetObject",
				Resource:  "arn:aws:s3:::" + tc.bucket + "/obj",
			})
			if dec.Allowed != tc.wantAllow {
				t.Fatalf("got allowed=%v (%+v), want %v", dec.Allowed, dec, tc.wantAllow)
			}
		})
	}

	// Explicit Deny still overrides public Allow.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::pub-deny", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{
			{
				Effect:    "Allow",
				Principal: "*",
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::pub-deny/*"},
			},
			{
				Effect:    "Deny",
				Principal: "*",
				Action:    StringOrSlice{"s3:GetObject"},
				Resource:  StringOrSlice{"arn:aws:s3:::pub-deny/*"},
			},
		},
	})
	eval.Invalidate(sid)
	dec := eval.EvaluateAnonymousResource(ctx, sid, EvalRequest{
		AccountID: "111111111111",
		Action:    "s3:GetObject",
		Resource:  "arn:aws:s3:::pub-deny/obj",
	})
	if dec.Allowed || dec.MatchedSource != "explicit_deny" {
		t.Fatalf("expected explicit_deny overriding public allow, got %+v", dec)
	}
}
