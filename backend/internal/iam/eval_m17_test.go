package iam

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestM17NotPrincipalAllowAndDeny(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-notprin"

	adminRole := "arn:aws:iam::111111111111:role/Admin"
	adminAssumed := "arn:aws:sts::111111111111:assumed-role/Admin/sess1"
	devUser := "arn:aws:iam::111111111111:user/dev"
	bobUser := "arn:aws:iam::111111111111:user/bob"

	for _, name := range []string{"dev", "bob"} {
		_, _ = store.CreateUser(ctx, sid, "111111111111", name)
	}
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Admin", PolicyDoc{})
	allowAll := PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}}}
	_ = store.PutInlinePolicy(ctx, sid, adminRole, "All", allowAll)
	_ = store.PutInlinePolicy(ctx, sid, devUser, "All", allowAll)

	// Deny everyone EXCEPT role/Admin (should also spare assumed-role/Admin/sess1).
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::lockdown", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:       "Deny",
			NotPrincipal: map[string]any{"AWS": adminRole},
			Action:       StringOrSlice{"s3:DeleteObject"},
			Resource:     StringOrSlice{"arn:aws:s3:::lockdown/*"},
		}},
	})
	// Allow everyone EXCEPT user/bob.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::open-except-bob", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:       "Allow",
			NotPrincipal: map[string]any{"AWS": bobUser},
			Action:       StringOrSlice{"s3:GetObject"},
			Resource:     StringOrSlice{"arn:aws:s3:::open-except-bob/*"},
		}},
	})
	eval.Invalidate(sid)

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: adminRole, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::lockdown/a"}); !dec.Allowed {
		t.Fatalf("expected Admin role exempt from NotPrincipal Deny, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: adminAssumed, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::lockdown/a"}); !dec.Allowed {
		t.Fatalf("expected Admin assumed-role exempt from NotPrincipal Deny, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: devUser, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::lockdown/a"}); dec.Allowed || dec.MatchedSource != "explicit_deny" {
		t.Fatalf("expected dev user denied by NotPrincipal Deny, got %+v", dec)
	}

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: bobUser, Action: "s3:GetObject", Resource: "arn:aws:s3:::open-except-bob/x"}); dec.Allowed {
		t.Fatalf("expected bob excluded from NotPrincipal Allow, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: devUser, Action: "s3:GetObject", Resource: "arn:aws:s3:::open-except-bob/x"}); !dec.Allowed {
		t.Fatalf("expected dev allowed by NotPrincipal Allow, got %+v", dec)
	}

	// String Principal must normalize assumed-role ARN to role ARN.
	if !matchPrincipalMode(adminRole, adminAssumed, "111111111111", false, false) {
		t.Fatalf("expected string Principal role ARN to match assumed-role ARN")
	}

	// Service principal must NOT match bare account ID or :root or role ARN ending in .amazonaws.com.
	svcTrust := &PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"Service": "ec2.amazonaws.com"},
			Action:    StringOrSlice{"sts:AssumeRole"},
		}},
	}
	if !EvaluateTrustPolicy(svcTrust, "ec2.amazonaws.com", "sts:AssumeRole", nil) {
		t.Fatalf("expected Service trust to match ec2.amazonaws.com")
	}
	for _, bad := range []string{"111111111111", "arn:aws:iam::111111111111:root", "arn:aws:iam::111111111111:role/ec2.amazonaws.com"} {
		if EvaluateTrustPolicy(svcTrust, bad, "sts:AssumeRole", nil) {
			t.Fatalf("expected Service trust to reject %q", bad)
		}
	}
}

func TestM17RootDelegationSemantics(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-root-deleg"

	alice := "arn:aws:iam::111111111111:user/alice"
	bob := "arn:aws:iam::111111111111:user/bob"
	root := "arn:aws:iam::111111111111:root"
	crossUser := "arn:aws:iam::222222222222:user/carol"
	crossRoot := "arn:aws:iam::222222222222:root"
	_, _ = store.CreateUser(ctx, sid, "111111111111", "alice")
	_, _ = store.CreateUser(ctx, sid, "111111111111", "bob")
	_, _ = store.CreateUser(ctx, sid, "222222222222", "carol")

	// Give bob identity allow, leave alice without any identity policy.
	_ = store.PutInlinePolicy(ctx, sid, bob, "KMSAllow", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"kms:Decrypt"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.PutInlinePolicy(ctx, sid, crossUser, "KMSAllow", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"kms:Decrypt"}, Resource: StringOrSlice{"*"}}},
	})

	keyARN := "arn:aws:kms:us-east-1:111111111111:key/deleg"
	_ = store.SetResourcePolicy(ctx, sid, keyARN, PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{
			{
				Effect:    "Allow",
				Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"},
				Action:    StringOrSlice{"kms:Decrypt"},
				Resource:  StringOrSlice{"*"},
			},
			{
				Effect:    "Allow",
				Principal: map[string]any{"AWS": "222222222222"},
				Action:    StringOrSlice{"kms:Decrypt"},
				Resource:  StringOrSlice{"*"},
			},
		},
	})
	eval.Invalidate(sid)

	// Same-account user WITHOUT identity policy MUST be denied under :root delegation!
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: alice, Action: "kms:Decrypt", Resource: keyARN}); dec.Allowed {
		t.Fatalf("expected alice (no identity policy) denied by :root delegation, got %+v", dec)
	}
	// Same-account user WITH identity policy is allowed.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: bob, Action: "kms:Decrypt", Resource: keyARN}); !dec.Allowed {
		t.Fatalf("expected bob (with identity policy) allowed by :root delegation, got %+v", dec)
	}
	// Same-account root user gets root_allow.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: root, Action: "kms:Decrypt", Resource: keyARN}); !dec.Allowed || dec.MatchedSource != "root_allow" {
		t.Fatalf("expected root_allow for same-account root, got %+v", dec)
	}
	// Cross-account user WITH identity policy is allowed by bare account ID delegation.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: crossUser, Action: "kms:Decrypt", Resource: keyARN}); !dec.Allowed {
		t.Fatalf("expected cross-account carol with identity policy allowed, got %+v", dec)
	}
	// Cross-account root user allowed by bare account ID delegation.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: crossRoot, Action: "kms:Decrypt", Resource: keyARN}); !dec.Allowed {
		t.Fatalf("expected cross-account root allowed by bare account delegation, got %+v", dec)
	}

	// Explicit Deny with :root MUST still deny IAM users in that account!
	denyKey := "arn:aws:kms:us-east-1:111111111111:key/deny-acct"
	_ = store.SetResourcePolicy(ctx, sid, denyKey, PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Deny",
			Principal: map[string]any{"AWS": "arn:aws:iam::111111111111:root"},
			Action:    StringOrSlice{"kms:Decrypt"},
			Resource:  StringOrSlice{"*"},
		}},
	})
	eval.Invalidate(sid)
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: bob, Action: "kms:Decrypt", Resource: denyKey}); dec.Allowed || dec.MatchedSource != "explicit_deny" {
		t.Fatalf("expected :root explicit Deny to deny IAM user bob, got %+v", dec)
	}
}

func TestM17ConditionOperatorsAndABAC(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-cond"

	userARN := "arn:aws:iam::111111111111:user/Alice"
	_, _ = store.CreateUser(ctx, sid, "111111111111", "Alice")
	if err := store.TagPrincipal(ctx, sid, userARN, map[string]string{"Team": "Platform", "Env": "Prod"}); err != nil {
		t.Fatalf("TagPrincipal: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Second)
	past := now.Add(-time.Hour).Format(time.RFC3339)
	future := now.Add(time.Hour).Format(time.RFC3339)

	_ = store.PutInlinePolicy(ctx, sid, userARN, "Conds", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{
			{
				Effect:   "Allow",
				Action:   StringOrSlice{"s3:GetObject"},
				Resource: StringOrSlice{"arn:aws:s3:::team-bucket/*"},
				Condition: map[string]map[string]any{
					"StringEqualsIgnoreCase":    {"s3:prefix": "DOCS"},
					"StringNotLike":             {"aws:username": "guest*"},
					"ArnEquals":                 {"aws:PrincipalArn": "arn:aws:iam::111111111111:user/Alice"},
					"ArnNotEquals":              {"aws:PrincipalArn": "arn:aws:iam::111111111111:user/Mallory"},
					"ArnNotLike":                {"aws:PrincipalArn": "arn:aws:iam::999999999999:*"},
					"NotIpAddress":              {"aws:SourceIp": "198.51.100.0/24"},
					"NumericLessThanEquals":     {"s3:max-keys": "100"},
					"DateGreaterThan":           {"aws:CurrentTime": past},
					"DateLessThan":              {"aws:CurrentTime": future},
					"StringEqualsIfExists":      {"aws:MissingKey": "anything"},
					"ForAllValues:StringEquals": {"aws:TagKeys": []string{"Env", "Owner"}},
					"ForAnyValue:StringEquals":  {"aws:RequestedRegion": []string{"eu-west-1", "us-east-1"}},
				},
			},
			// ABAC with case-insensitive ${aws:PrincipalTag/Team} vs ${aws:ResourceTag/Team} and ${aws:Username}.
			{
				Effect:   "Allow",
				Action:   StringOrSlice{"ec2:StartInstances"},
				Resource: StringOrSlice{"*"},
				Condition: map[string]map[string]any{
					"StringEquals": {
						"aws:ResourceTag/Team": "${aws:PrincipalTag/Team}",
						"aws:UserId":           "Alice",
						"aws:PrincipalType":    "User",
					},
				},
			},
			// Unknown condition operator on Allow -> false; on Deny -> false (do NOT blindly deny).
			{
				Effect:    "Allow",
				Action:    StringOrSlice{"logs:DescribeLogGroups"},
				Resource:  StringOrSlice{"*"},
				Condition: map[string]map[string]any{"TotallyBogusOperator": {"aws:Username": "Alice"}},
			},
			{
				Effect:   "Allow",
				Action:   StringOrSlice{"sns:Publish"},
				Resource: StringOrSlice{"*"},
			},
			{
				Effect:    "Deny",
				Action:    StringOrSlice{"sns:Publish"},
				Resource:  StringOrSlice{"*"},
				Condition: map[string]map[string]any{"TotallyBogusOperator": {"aws:Username": "Alice"}},
			},
		},
	})
	eval.Invalidate(sid)

	// Full condition set passes.
	okDec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: userARN, Action: "s3:GetObject",
		Resource: "arn:aws:s3:::team-bucket/a",
		Context: map[string]string{
			"s3:prefix":           "docs",
			"aws:SourceIp":        "10.0.0.5",
			"s3:max-keys":         "50",
			"aws:CurrentTime":     now.Format(time.RFC3339),
			"aws:TagKeys":         "Env,Owner",
			"aws:RequestedRegion": "us-east-1,ap-southeast-1",
		},
	})
	if !okDec.Allowed {
		t.Fatalf("expected all condition operators to allow, got %+v", okDec)
	}

	// Unix epoch seconds supported for Date*.
	epochDec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: userARN, Action: "s3:GetObject",
		Resource: "arn:aws:s3:::team-bucket/a",
		Context: map[string]string{
			"s3:prefix":           "docs",
			"aws:SourceIp":        "10.0.0.5",
			"s3:max-keys":         "100",
			"aws:CurrentTime":     fmt.Sprintf("%d", now.Unix()),
			"aws:TagKeys":         "", // empty set passes ForAllValues
			"aws:RequestedRegion": "us-east-1",
		},
	})
	if !epochDec.Allowed {
		t.Fatalf("expected epoch Date* and empty ForAllValues to allow, got %+v", epochDec)
	}

	// Empty set fails ForAnyValue.
	emptyAny := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: userARN, Action: "s3:GetObject",
		Resource: "arn:aws:s3:::team-bucket/a",
		Context: map[string]string{
			"s3:prefix":           "docs",
			"aws:SourceIp":        "10.0.0.5",
			"s3:max-keys":         "50",
			"aws:CurrentTime":     now.Format(time.RFC3339),
			"aws:TagKeys":         "Env",
			"aws:RequestedRegion": "",
		},
	})
	if emptyAny.Allowed {
		t.Fatalf("expected empty set to fail ForAnyValue, got %+v", emptyAny)
	}

	// Blocked IP fails NotIpAddress.
	badIP := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: userARN, Action: "s3:GetObject",
		Resource: "arn:aws:s3:::team-bucket/a",
		Context: map[string]string{
			"s3:prefix":           "docs",
			"aws:SourceIp":        "198.51.100.42",
			"s3:max-keys":         "50",
			"aws:CurrentTime":     now.Format(time.RFC3339),
			"aws:TagKeys":         "Env",
			"aws:RequestedRegion": "us-east-1",
		},
	})
	if badIP.Allowed {
		t.Fatalf("expected blocked IP to fail NotIpAddress, got %+v", badIP)
	}

	// ABAC matches matching tag, rejects mismatch.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: userARN, Action: "ec2:StartInstances", Resource: "*",
		Context: map[string]string{"aws:ResourceTag/Team": "Platform"},
	}); !dec.Allowed {
		t.Fatalf("expected ABAC tag match allowed, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: userARN, Action: "ec2:StartInstances", Resource: "*",
		Context: map[string]string{"aws:ResourceTag/Team": "Security"},
	}); dec.Allowed {
		t.Fatalf("expected ABAC tag mismatch denied, got %+v", dec)
	}

	// Unknown operator returns false for both Allow and Deny.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: userARN, Action: "logs:DescribeLogGroups", Resource: "*"}); dec.Allowed {
		t.Fatalf("expected unknown op on Allow to return false, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: userARN, Action: "sns:Publish", Resource: "*"}); !dec.Allowed {
		t.Fatalf("expected unknown op on Deny to return false (not blindly deny), got %+v", dec)
	}
}

func TestM17VPCEPolicySkippedWhenNotViaVPCE(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-vpce-skip"
	roleARN := "arn:aws:iam::111111111111:role/W"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "W", PolicyDoc{})
	_ = store.PutInlinePolicy(ctx, sid, roleARN, "All", PolicyDoc{
		Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}},
	})
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:ec2:us-east-1:111111111111:vpc-endpoint/vpce-deny", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Deny", Principal: "*", Action: StringOrSlice{"s3:*"}, Resource: StringOrSlice{"*"}}},
	})
	eval.Invalidate(sid)

	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: roleARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k",
		SourceVpce: "vpce-deny", ViaVPCE: false,
	}); !dec.Allowed {
		t.Fatalf("expected VPCE explicit deny skipped when ViaVPCE=false, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{
		AccountID: "111111111111", PrincipalARN: roleARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k",
		SourceVpce: "vpce-deny", ViaVPCE: true,
	}); dec.Allowed {
		t.Fatalf("expected VPCE explicit deny enforced when ViaVPCE=true, got %+v", dec)
	}
}

func TestM17ReviewFixes(t *testing.T) {
	store, eval := newTestIAM(t)
	ctx := context.Background()
	sid := "s-rev-fixes"

	root := "arn:aws:iam::111111111111:root"
	adminRole := "arn:aws:iam::111111111111:role/Admin"
	adminAssumed := "arn:aws:sts::111111111111:assumed-role/Admin/sess1"
	devUser := "arn:aws:iam::111111111111:user/dev"
	aliceUser := "arn:aws:iam::111111111111:user/alice"
	_, _ = store.CreateRole(ctx, sid, "111111111111", "Admin", PolicyDoc{})
	_, _ = store.CreateUser(ctx, sid, "111111111111", "dev")
	_, _ = store.CreateUser(ctx, sid, "111111111111", "alice")
	allowAll := PolicyDoc{Version: "2012-10-17", Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"*"}, Resource: StringOrSlice{"*"}}}}
	_ = store.PutInlinePolicy(ctx, sid, adminRole, "All", allowAll)
	_ = store.PutInlinePolicy(ctx, sid, devUser, "All", allowAll)

	// 1. NotPrincipal with :root spares ONLY root (and explicitly listed role/Admin), NOT user/dev.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::root-lock", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:       "Deny",
			NotPrincipal: map[string]any{"AWS": []string{root, adminRole}},
			Action:       StringOrSlice{"s3:DeleteObject"},
			Resource:     StringOrSlice{"arn:aws:s3:::root-lock/*"},
		}},
	})
	// 2. Statement with BOTH Principal and NotPrincipal MUST be skipped.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::both-prin", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:       "Deny",
			Principal:    "*",
			NotPrincipal: map[string]any{"AWS": aliceUser},
			Action:       StringOrSlice{"s3:GetObject"},
			Resource:     StringOrSlice{"arn:aws:s3:::both-prin/*"},
		}},
	})
	// 3. Same-account direct allow for user/alice with zero identity policies.
	_ = store.SetResourcePolicy(ctx, sid, "arn:aws:s3:::direct-alice", PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:    "Allow",
			Principal: map[string]any{"AWS": aliceUser},
			Action:    StringOrSlice{"s3:GetObject"},
			Resource:  StringOrSlice{"arn:aws:s3:::direct-alice/*"},
		}},
	})
	eval.Invalidate(sid)

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: root, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::root-lock/a"}); !dec.Allowed {
		t.Fatalf("expected :root spared by NotPrincipal :root, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: adminRole, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::root-lock/a"}); !dec.Allowed {
		t.Fatalf("expected Admin role spared by NotPrincipal, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: adminAssumed, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::root-lock/a"}); !dec.Allowed {
		t.Fatalf("expected assumed Admin role spared by NotPrincipal, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: devUser, Action: "s3:DeleteObject", Resource: "arn:aws:s3:::root-lock/a"}); dec.Allowed || dec.MatchedSource != "explicit_deny" {
		t.Fatalf("expected dev user DENIED by NotPrincipal [:root, role/Admin], got %+v", dec)
	}

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: devUser, Action: "s3:GetObject", Resource: "arn:aws:s3:::both-prin/a"}); !dec.Allowed {
		t.Fatalf("expected statement with both Principal and NotPrincipal skipped, got %+v", dec)
	}

	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: "111111111111", PrincipalARN: aliceUser, Action: "s3:GetObject", Resource: "arn:aws:s3:::direct-alice/a"}); !dec.Allowed || dec.MatchedSource != "resource_policy" {
		t.Fatalf("expected direct same-account allow for alice with zero identity policy, got %+v", dec)
	}

	// 4. federatedOnly NotPrincipal without "Federated" key must skip statement.
	fedNonFedTrust := &PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:       "Allow",
			NotPrincipal: map[string]any{"AWS": "arn:aws:iam::111111111111:user/dev"},
			Action:       StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
		}},
	}
	if EvaluateFederatedTrustPolicy(fedNonFedTrust, "arn:aws:iam::111111111111:oidc-provider/example.com", "sts:AssumeRoleWithWebIdentity", nil) {
		t.Fatalf("expected federatedOnly NotPrincipal without Federated key skipped")
	}
	fedStrTrust := &PolicyDoc{
		Version: "2012-10-17",
		Statement: []Statement{{
			Effect:       "Allow",
			NotPrincipal: "arn:aws:iam::111111111111:user/dev",
			Action:       StringOrSlice{"sts:AssumeRoleWithWebIdentity"},
		}},
	}
	if EvaluateFederatedTrustPolicy(fedStrTrust, "arn:aws:iam::111111111111:oidc-provider/example.com", "sts:AssumeRoleWithWebIdentity", nil) {
		t.Fatalf("expected federatedOnly string NotPrincipal skipped")
	}

	// 5. ForAllValues:BogusOp must return false even on empty/missing input.
	if evalConditionOp("ForAllValues:BogusOp", "", false, []string{"a"}, map[string]string{}) {
		t.Fatalf("expected ForAllValues:BogusOp to return false for missing input")
	}
	if evalConditionOp("ForAllValues:BogusOp", "", true, []string{"a"}, map[string]string{}) {
		t.Fatalf("expected ForAllValues:BogusOp to return false for empty input")
	}

	// 6. IpAddress / NotIpAddress bare IPs.
	if !evalConditionOp("IpAddress", "203.0.113.10", true, "203.0.113.10", map[string]string{}) {
		t.Fatalf("expected IpAddress to match bare IP")
	}
	if evalConditionOp("NotIpAddress", "203.0.113.10", true, "203.0.113.10", map[string]string{}) {
		t.Fatalf("expected NotIpAddress to reject matching bare IP")
	}
	if !evalConditionOp("NotIpAddress", "203.0.113.11", true, "203.0.113.10", map[string]string{}) {
		t.Fatalf("expected NotIpAddress to allow non-matching bare IP")
	}

	// 7. Numeric* and Date* reject NaN/Inf.
	for _, bad := range []string{"NaN", "Inf", "+Inf", "-Inf"} {
		if evalConditionOp("NumericNotEquals", bad, true, "1", map[string]string{}) {
			t.Fatalf("expected NumericNotEquals to reject %q", bad)
		}
		if evalConditionOp("NumericEquals", bad, true, bad, map[string]string{}) {
			t.Fatalf("expected NumericEquals to reject %q", bad)
		}
		if evalConditionOp("DateNotEquals", bad, true, "1700000000", map[string]string{}) {
			t.Fatalf("expected DateNotEquals to reject %q", bad)
		}
		if evalConditionOp("DateGreaterThan", "1700000000", true, bad, map[string]string{}) {
			t.Fatalf("expected DateGreaterThan to reject %q", bad)
		}
	}
}
