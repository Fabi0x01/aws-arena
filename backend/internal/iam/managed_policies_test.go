package iam

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestM17AWSManagedPoliciesAndMissingOps(t *testing.T) {
	store, eval := newTestIAM(t)
	svc := NewService(store, eval)
	ctx := context.Background()
	sid := "s-mp"
	acct := "111111111111"

	call := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Arena-Session", sid)
		rec := httptest.NewRecorder()
		if !svc.ServeQuery(rec, req, acct, "arn:aws:iam::"+acct+":root") {
			t.Fatalf("action %s not handled", form.Get("Action"))
		}
		return rec
	}

	// Verify expected curated policies exist and cover ~30+ entries.
	mustExist := []string{
		"arn:aws:iam::aws:policy/AdministratorAccess",
		"arn:aws:iam::aws:policy/ReadOnlyAccess",
		"arn:aws:iam::aws:policy/PowerUserAccess",
		"arn:aws:iam::aws:policy/IAMReadOnlyAccess",
		"arn:aws:iam::aws:policy/IAMFullAccess",
		"arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonS3FullAccess",
		"arn:aws:iam::aws:policy/AmazonEC2ReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonEC2FullAccess",
		"arn:aws:iam::aws:policy/AmazonVPCReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonVPCFullAccess",
		"arn:aws:iam::aws:policy/AmazonDynamoDBReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonDynamoDBFullAccess",
		"arn:aws:iam::aws:policy/AmazonSQSReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonSQSFullAccess",
		"arn:aws:iam::aws:policy/AmazonSNSReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonSNSFullAccess",
		"arn:aws:iam::aws:policy/AWSLambda_FullAccess",
		"arn:aws:iam::aws:policy/AWSLambda_ReadOnlyAccess",
		"arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole",
		"arn:aws:iam::aws:policy/service-role/AWSLambdaVPCAccessExecutionRole",
		"arn:aws:iam::aws:policy/AmazonRDSReadOnlyAccess",
		"arn:aws:iam::aws:policy/AmazonRDSFullAccess",
		"arn:aws:iam::aws:policy/AmazonEKSClusterPolicy",
		"arn:aws:iam::aws:policy/AmazonEKSWorkerNodePolicy",
		"arn:aws:iam::aws:policy/AmazonEKS_CNI_Policy",
		"arn:aws:iam::aws:policy/AmazonEC2ContainerRegistryReadOnly",
		"arn:aws:iam::aws:policy/AmazonEC2ContainerRegistryPowerUser",
		"arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy",
		"arn:aws:iam::aws:policy/AmazonSSMManagedInstanceCore",
		"arn:aws:iam::aws:policy/CloudWatchReadOnlyAccess",
		"arn:aws:iam::aws:policy/CloudWatchFullAccess",
		"arn:aws:iam::aws:policy/SecretsManagerReadWrite",
	}

	// Create local customer-managed policy and principals.
	localPolARN, err := store.CreatePolicy(ctx, sid, acct, "MyLocalPolicy", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Action: StringOrSlice{"ssm:GetParameter"}, Resource: StringOrSlice{"*"}}},
	})
	if err != nil {
		t.Fatalf("CreatePolicy: %v", err)
	}
	userARN, _ := store.CreateUser(ctx, sid, acct, "alice")
	groupARN, _ := store.CreateGroup(ctx, sid, acct, "readers")
	roleARN, _ := store.CreateRole(ctx, sid, acct, "lambda-exec", PolicyDoc{
		Version:   "2012-10-17",
		Statement: []Statement{{Effect: "Allow", Principal: map[string]any{"Service": "lambda.amazonaws.com"}, Action: StringOrSlice{"sts:AssumeRole"}}},
	})
	_ = store.AddUserToGroup(ctx, sid, userARN, groupARN)

	// 1. GetPolicy + GetPolicyVersion for AWS-managed policy (including /service-role/ path).
	for _, pARN := range mustExist {
		rec := call(url.Values{"Action": {"GetPolicy"}, "PolicyArn": {pARN}})
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), pARN) {
			t.Fatalf("GetPolicy(%s) failed: %d %s", pARN, rec.Code, rec.Body.String())
		}
	}
	lambdaExecARN := "arn:aws:iam::aws:policy/service-role/AWSLambdaBasicExecutionRole"
	if rec := call(url.Values{"Action": {"GetPolicy"}, "PolicyArn": {lambdaExecARN}}); !strings.Contains(rec.Body.String(), "<Path>/service-role/</Path>") {
		t.Fatalf("expected /service-role/ path for AWSLambdaBasicExecutionRole, got %s", rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"GetPolicyVersion"}, "PolicyArn": {lambdaExecARN}, "VersionId": {"v1"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "logs%3ACreateLogGroup") {
		t.Fatalf("GetPolicyVersion failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. ListPolicies Scope=AWS / Scope=Local / Scope=All.
	awsList := call(url.Values{"Action": {"ListPolicies"}, "Scope": {"AWS"}})
	if awsList.Code != 200 || !strings.Contains(awsList.Body.String(), "AdministratorAccess") || strings.Contains(awsList.Body.String(), "MyLocalPolicy") {
		t.Fatalf("ListPolicies Scope=AWS mismatch: %d %s", awsList.Code, awsList.Body.String())
	}
	localList := call(url.Values{"Action": {"ListPolicies"}, "Scope": {"Local"}})
	if localList.Code != 200 || !strings.Contains(localList.Body.String(), "MyLocalPolicy") || strings.Contains(localList.Body.String(), "AdministratorAccess") {
		t.Fatalf("ListPolicies Scope=Local mismatch: %d %s", localList.Code, localList.Body.String())
	}
	allList := call(url.Values{"Action": {"ListPolicies"}, "Scope": {"All"}})
	if allList.Code != 200 || !strings.Contains(allList.Body.String(), "MyLocalPolicy") || !strings.Contains(allList.Body.String(), "AdministratorAccess") {
		t.Fatalf("ListPolicies Scope=All mismatch: %d %s", allList.Code, allList.Body.String())
	}

	// 3. Attach AWS-managed policy to user, group, role; verify ListAttached*, ListEntitiesForPolicy, and Evaluator.
	s3RO := "arn:aws:iam::aws:policy/AmazonS3ReadOnlyAccess"
	if rec := call(url.Values{"Action": {"AttachUserPolicy"}, "UserName": {"alice"}, "PolicyArn": {s3RO}}); rec.Code != 200 {
		t.Fatalf("AttachUserPolicy AWS-managed failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"AttachGroupPolicy"}, "GroupName": {"readers"}, "PolicyArn": {"arn:aws:iam::aws:policy/AmazonSQSReadOnlyAccess"}}); rec.Code != 200 {
		t.Fatalf("AttachGroupPolicy AWS-managed failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"AttachRolePolicy"}, "RoleName": {"lambda-exec"}, "PolicyArn": {lambdaExecARN}}); rec.Code != 200 {
		t.Fatalf("AttachRolePolicy AWS-managed failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"ListAttachedUserPolicies"}, "UserName": {"alice"}}); !strings.Contains(rec.Body.String(), s3RO) {
		t.Fatalf("ListAttachedUserPolicies missing %s: %s", s3RO, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"ListEntitiesForPolicy"}, "PolicyArn": {s3RO}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "<UserName>alice</UserName>") {
		t.Fatalf("ListEntitiesForPolicy AWS-managed failed: %d %s", rec.Code, rec.Body.String())
	}

	// Evaluator grants s3:GetObject (direct user policy) and sqs:ReceiveMessage (group policy), denies s3:PutObject.
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: userARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k"}); !dec.Allowed {
		t.Fatalf("expected AmazonS3ReadOnlyAccess to allow s3:GetObject, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: userARN, Action: "s3:PutObject", Resource: "arn:aws:s3:::b/k"}); dec.Allowed {
		t.Fatalf("expected AmazonS3ReadOnlyAccess to deny s3:PutObject, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: userARN, Action: "sqs:ReceiveMessage", Resource: "arn:aws:sqs:us-east-1:" + acct + ":q"}); !dec.Allowed {
		t.Fatalf("expected group AmazonSQSReadOnlyAccess to allow sqs:ReceiveMessage, got %+v", dec)
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: roleARN, Action: "logs:PutLogEvents", Resource: "*"}); !dec.Allowed {
		t.Fatalf("expected AWSLambdaBasicExecutionRole to allow logs:PutLogEvents, got %+v", dec)
	}

	// Detach works cleanly.
	if rec := call(url.Values{"Action": {"DetachUserPolicy"}, "UserName": {"alice"}, "PolicyArn": {s3RO}}); rec.Code != 200 {
		t.Fatalf("DetachUserPolicy AWS-managed failed: %d %s", rec.Code, rec.Body.String())
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: userARN, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k"}); dec.Allowed {
		t.Fatalf("expected detached AmazonS3ReadOnlyAccess to deny s3:GetObject")
	}

	// 4. Reject mutations on AWS-managed policies with 403 AccessDenied.
	docJSON := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}`
	for _, form := range []url.Values{
		{"Action": {"CreatePolicyVersion"}, "PolicyArn": {s3RO}, "PolicyDocument": {docJSON}, "SetAsDefault": {"true"}},
		{"Action": {"SetDefaultPolicyVersion"}, "PolicyArn": {s3RO}, "VersionId": {"v1"}},
		{"Action": {"DeletePolicyVersion"}, "PolicyArn": {s3RO}, "VersionId": {"v1"}},
		{"Action": {"DeletePolicy"}, "PolicyArn": {s3RO}},
	} {
		rec := call(form)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "AccessDenied") {
			t.Fatalf("%s on AWS-managed policy expected 403 AccessDenied, got %d: %s", form.Get("Action"), rec.Code, rec.Body.String())
		}
	}
	_ = localPolARN

	// 5. Missing IAM ops: GetUserPolicy.
	_ = call(url.Values{"Action": {"PutUserPolicy"}, "UserName": {"alice"}, "PolicyName": {"inline-u"}, "PolicyDocument": {docJSON}})
	if rec := call(url.Values{"Action": {"GetUserPolicy"}, "UserName": {"alice"}, "PolicyName": {"inline-u"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "<UserName>alice</UserName>") || !strings.Contains(rec.Body.String(), "<PolicyName>inline-u</PolicyName>") {
		t.Fatalf("GetUserPolicy failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call(url.Values{"Action": {"GetUserPolicy"}, "UserName": {"alice"}, "PolicyName": {"missing"}}); rec.Code != 404 {
		t.Fatalf("GetUserPolicy missing expected 404, got %d", rec.Code)
	}

	// 6. Missing IAM ops: CreateServiceLinkedRole.
	slrRec := call(url.Values{"Action": {"CreateServiceLinkedRole"}, "AWSServiceName": {"elasticloadbalancing.amazonaws.com"}})
	wantSLRARN := "arn:aws:iam::" + acct + ":role/aws-service-role/elasticloadbalancing.amazonaws.com/AWSServiceRoleForElasticLoadBalancing"
	if slrRec.Code != 200 || !strings.Contains(slrRec.Body.String(), wantSLRARN) {
		t.Fatalf("CreateServiceLinkedRole failed: %d %s", slrRec.Code, slrRec.Body.String())
	}
	// Duplicate without CustomSuffix returns 400 InvalidInput.
	dupRec := call(url.Values{"Action": {"CreateServiceLinkedRole"}, "AWSServiceName": {"elasticloadbalancing.amazonaws.com"}})
	if dupRec.Code != http.StatusBadRequest || !strings.Contains(dupRec.Body.String(), "InvalidInput") {
		t.Fatalf("duplicate CreateServiceLinkedRole expected 400 InvalidInput, got %d %s", dupRec.Code, dupRec.Body.String())
	}

	// 7. Review fixes: invalid ListPolicies Scope, SLR path traversal, ReadOnlyAccess secret/STS denials, isServicePrincipal.
	if rec := call(url.Values{"Action": {"ListPolicies"}, "Scope": {"Invalid"}}); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "ValidationError") {
		t.Fatalf("invalid ListPolicies Scope expected 400 ValidationError, got %d %s", rec.Code, rec.Body.String())
	}
	for _, tc := range []url.Values{
		{"Action": {"CreateServiceLinkedRole"}, "AWSServiceName": {"../evil.amazonaws.com"}},
		{"Action": {"CreateServiceLinkedRole"}, "AWSServiceName": {"ec2/foo.amazonaws.com"}},
		{"Action": {"CreateServiceLinkedRole"}, "AWSServiceName": {"autoscaling.amazonaws.com"}, "CustomSuffix": {"../bad"}},
		{"Action": {"CreateServiceLinkedRole"}, "AWSServiceName": {"autoscaling.amazonaws.com"}, "CustomSuffix": {"a/b"}},
	} {
		if rec := call(tc); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "InvalidInput") {
			t.Fatalf("CreateServiceLinkedRole traversal %v expected 400 InvalidInput, got %d %s", tc, rec.Code, rec.Body.String())
		}
	}

	roUser, _ := store.CreateUser(ctx, sid, acct, "ro-user")
	_ = store.AttachManagedPolicy(ctx, sid, roUser, "arn:aws:iam::aws:policy/ReadOnlyAccess")
	eval.Invalidate(sid)
	for _, deniedAct := range []string{
		"secretsmanager:GetSecretValue",
		"ssm:GetParameter",
		"ssm:GetParameters",
		"ssm:GetParametersByPath",
		"kms:GetParametersForImport",
		"sts:GetFederationToken",
		"sts:GetSessionToken",
	} {
		if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: roUser, Action: deniedAct, Resource: "*"}); dec.Allowed {
			t.Fatalf("expected ReadOnlyAccess to deny %s, got %+v", deniedAct, dec)
		}
	}
	if dec := eval.Evaluate(ctx, sid, EvalRequest{AccountID: acct, PrincipalARN: roUser, Action: "s3:GetObject", Resource: "arn:aws:s3:::b/k"}); !dec.Allowed {
		t.Fatalf("expected ReadOnlyAccess to allow s3:GetObject, got %+v", dec)
	}
	if isServicePrincipal(".amazonaws.com") || isServicePrincipal(".amazonaws.com.cn") || isServicePrincipal("..amazonaws.com") {
		t.Fatalf("expected bare/malformed .amazonaws.com rejected by isServicePrincipal")
	}
	if !isServicePrincipal("s3.amazonaws.com") {
		t.Fatalf("expected s3.amazonaws.com accepted by isServicePrincipal")
	}
}
