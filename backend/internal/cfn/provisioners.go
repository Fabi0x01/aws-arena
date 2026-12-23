package cfn

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

// ProvisionerFunc creates or deletes a resource for unit testing or custom hooks.
type ProvisionerFunc func(ctx context.Context, caller *sts.CallerIdentity, reg, stackName, logicalID, resType string, props map[string]any) (physID string, attrs map[string]any, err error)

func (s *Service) callGW(ctx context.Context, caller *sts.CallerIdentity, reg, svc, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
	if s.gw == nil || caller == nil {
		return 0, nil, fmt.Errorf("gateway or caller not configured")
	}
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if strings.HasPrefix(caller.AccessKeyID, "ASIA") && caller.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", caller.SessionToken)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	s.gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func strProp(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

func jsonProp(m map[string]any, key string) string {
	if m == nil {
		return "{}"
	}
	v, ok := m[key]
	if !ok || v == nil {
		return "{}"
	}
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func zipInlineCode(runtime, code string) []byte {
	fname := "index.py"
	switch {
	case strings.HasPrefix(runtime, "nodejs"):
		fname = "index.js"
	case strings.HasPrefix(runtime, "ruby"):
		fname = "lambda_function.rb"
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if w, err := zw.Create(fname); err == nil {
		_, _ = w.Write([]byte(code))
	}
	_ = zw.Close()
	return buf.Bytes()
}

func (s *Service) createResource(ctx context.Context, caller *sts.CallerIdentity, reg, stackName, logicalID, resType string, props map[string]any) (string, map[string]any, error) {
	if s.customProvisioner != nil {
		return s.customProvisioner(ctx, caller, reg, stackName, logicalID, resType, props)
	}
	acct := caller.AccountID
	genName := func(prop string) string {
		if n := strProp(props, prop); n != "" {
			return n
		}
		return strings.ToLower(fmt.Sprintf("%s-%s-%s", stackName, logicalID, shortID()))
	}

	switch resType {
	case "AWS::S3::Bucket":
		name := genName("BucketName")
		code, body, err := s.callGW(ctx, caller, reg, "s3", http.MethodPut, "/"+url.PathEscape(name), nil, nil)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateBucket %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		return name, map[string]any{
			"Arn":                "arn:aws:s3:::" + name,
			"DomainName":         name + ".s3.amazonaws.com",
			"RegionalDomainName": fmt.Sprintf("%s.s3.%s.amazonaws.com", name, reg),
		}, nil

	case "AWS::DynamoDB::Table":
		payload := cloneMap(props)
		if strProp(payload, "TableName") == "" {
			payload["TableName"] = genName("TableName")
		}
		name := strProp(payload, "TableName")
		raw, _ := json.Marshal(payload)
		code, body, err := s.callGW(ctx, caller, reg, "dynamodb", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "DynamoDB_20120810.CreateTable",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateTable %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			TableDescription struct {
				TableArn        string `json:"TableArn"`
				LatestStreamArn string `json:"LatestStreamArn"`
			} `json:"TableDescription"`
		}
		_ = json.Unmarshal(body, &resp)
		arn := resp.TableDescription.TableArn
		if arn == "" {
			arn = fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", reg, acct, name)
		}
		return name, map[string]any{"Arn": arn, "StreamArn": resp.TableDescription.LatestStreamArn}, nil

	case "AWS::SQS::Queue":
		name := genName("QueueName")
		reqMap := map[string]any{"QueueName": name}
		attrs := map[string]string{}
		for _, k := range []string{"DelaySeconds", "VisibilityTimeout", "MessageRetentionPeriod", "FifoQueue", "ContentBasedDeduplication"} {
			if v, ok := props[k]; ok {
				attrs[k] = fmt.Sprint(v)
			}
		}
		if len(attrs) > 0 {
			reqMap["Attributes"] = attrs
		}
		raw, _ := json.Marshal(reqMap)
		code, body, err := s.callGW(ctx, caller, reg, "sqs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AmazonSQS.CreateQueue",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateQueue %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			QueueUrl string `json:"QueueUrl"`
		}
		_ = json.Unmarshal(body, &resp)
		arn := fmt.Sprintf("arn:aws:sqs:%s:%s:%s", reg, acct, name)
		return resp.QueueUrl, map[string]any{"Arn": arn, "QueueName": name, "QueueUrl": resp.QueueUrl}, nil

	case "AWS::SNS::Topic":
		name := genName("TopicName")
		form := url.Values{"Action": {"CreateTopic"}, "Name": {name}}
		code, body, err := s.callGW(ctx, caller, reg, "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateTopic %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			TopicArn string `xml:"CreateTopicResult>TopicArn"`
		}
		_ = xml.Unmarshal(body, &resp)
		arn := resp.TopicArn
		if arn == "" {
			arn = fmt.Sprintf("arn:aws:sns:%s:%s:%s", reg, acct, name)
		}
		return arn, map[string]any{"TopicArn": arn, "TopicName": name}, nil

	case "AWS::SNS::Subscription":
		form := url.Values{
			"Action":   {"Subscribe"},
			"TopicArn": {strProp(props, "TopicArn")},
			"Protocol": {strProp(props, "Protocol")},
			"Endpoint": {strProp(props, "Endpoint")},
		}
		code, body, err := s.callGW(ctx, caller, reg, "sns", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("Subscribe: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			SubArn string `xml:"SubscribeResult>SubscriptionArn"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.SubArn, map[string]any{"SubscriptionArn": resp.SubArn}, nil

	case "AWS::IAM::Role":
		name := genName("RoleName")
		trust := jsonProp(props, "AssumeRolePolicyDocument")
		form := url.Values{"Action": {"CreateRole"}, "RoleName": {name}, "AssumeRolePolicyDocument": {trust}}
		if p := strProp(props, "Path"); p != "" {
			form.Set("Path", p)
		}
		code, body, err := s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateRole %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			Arn    string `xml:"CreateRoleResult>Role>Arn"`
			RoleId string `xml:"CreateRoleResult>Role>RoleId"`
		}
		_ = xml.Unmarshal(body, &resp)
		arn := resp.Arn
		if arn == "" {
			arn = fmt.Sprintf("arn:aws:iam::%s:role/%s", acct, name)
		}
		// Attach ManagedPolicyArns & inline Policies
		if mps, ok := props["ManagedPolicyArns"].([]any); ok {
			for _, mp := range mps {
				af := url.Values{"Action": {"AttachRolePolicy"}, "RoleName": {name}, "PolicyArn": {fmt.Sprint(mp)}}
				_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(af.Encode()))
			}
		}
		if pols, ok := props["Policies"].([]any); ok {
			for _, p := range pols {
				pm, ok := p.(map[string]any)
				if !ok {
					continue
				}
				pf := url.Values{
					"Action":         {"PutRolePolicy"},
					"RoleName":       {name},
					"PolicyName":     {strProp(pm, "PolicyName")},
					"PolicyDocument": {jsonProp(pm, "PolicyDocument")},
				}
				_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(pf.Encode()))
			}
		}
		return name, map[string]any{"Arn": arn, "RoleId": resp.RoleId}, nil

	case "AWS::IAM::ManagedPolicy":
		name := genName("ManagedPolicyName")
		form := url.Values{"Action": {"CreatePolicy"}, "PolicyName": {name}, "PolicyDocument": {jsonProp(props, "PolicyDocument")}}
		code, body, err := s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-www-form-urlencoded",
		}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreatePolicy %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			Arn string `xml:"CreatePolicyResult>Policy>Arn"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.Arn, map[string]any{"Arn": resp.Arn}, nil

	case "AWS::IAM::Policy":
		pName := genName("PolicyName")
		doc := jsonProp(props, "PolicyDocument")
		if roles, ok := props["Roles"].([]any); ok {
			for _, r := range roles {
				f := url.Values{"Action": {"PutRolePolicy"}, "RoleName": {fmt.Sprint(r)}, "PolicyName": {pName}, "PolicyDocument": {doc}}
				_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
			}
		}
		return pName, map[string]any{}, nil

	case "AWS::IAM::InstanceProfile":
		name := genName("InstanceProfileName")
		f := url.Values{"Action": {"CreateInstanceProfile"}, "InstanceProfileName": {name}}
		code, body, err := s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateInstanceProfile %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			Arn string `xml:"CreateInstanceProfileResult>InstanceProfile>Arn"`
		}
		_ = xml.Unmarshal(body, &resp)
		if roles, ok := props["Roles"].([]any); ok && len(roles) > 0 {
			af := url.Values{"Action": {"AddRoleToInstanceProfile"}, "InstanceProfileName": {name}, "RoleName": {fmt.Sprint(roles[0])}}
			_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(af.Encode()))
		}
		return name, map[string]any{"Arn": resp.Arn}, nil

	case "AWS::Lambda::Function":
		name := genName("FunctionName")
		runtime := strProp(props, "Runtime")
		if runtime == "" {
			runtime = "python3.12"
		}
		handler := strProp(props, "Handler")
		if handler == "" {
			handler = "index.handler"
		}
		reqMap := map[string]any{
			"FunctionName": name,
			"Runtime":      runtime,
			"Handler":      handler,
			"Role":         strProp(props, "Role"),
		}
		if d := strProp(props, "Description"); d != "" {
			reqMap["Description"] = d
		}
		if t, ok := props["Timeout"]; ok {
			reqMap["Timeout"] = t
		}
		if m, ok := props["MemorySize"]; ok {
			reqMap["MemorySize"] = m
		}
		if env, ok := props["Environment"]; ok {
			reqMap["Environment"] = env
		}
		if vpc, ok := props["VpcConfig"]; ok {
			reqMap["VpcConfig"] = vpc
		}
		codeMap, _ := props["Code"].(map[string]any)
		if zf := strProp(codeMap, "ZipFile"); zf != "" {
			reqMap["Code"] = map[string]string{"ZipFile": base64.StdEncoding.EncodeToString(zipInlineCode(runtime, zf))}
		} else if codeMap != nil {
			reqMap["Code"] = codeMap
		} else {
			reqMap["Code"] = map[string]string{"ZipFile": base64.StdEncoding.EncodeToString(zipInlineCode(runtime, "def handler(e,c): return {'ok':True}"))}
		}
		raw, _ := json.Marshal(reqMap)
		code, body, err := s.callGW(ctx, caller, reg, "lambda", http.MethodPost, "/2015-03-31/functions", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateFunction %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			FunctionArn string `json:"FunctionArn"`
		}
		_ = json.Unmarshal(body, &resp)
		arn := resp.FunctionArn
		if arn == "" {
			arn = fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", reg, acct, name)
		}
		return name, map[string]any{"Arn": arn}, nil

	case "AWS::Lambda::Permission":
		fnName := strProp(props, "FunctionName")
		reqMap := map[string]any{
			"StatementId": "cfn-" + shortID(),
			"Action":      strProp(props, "Action"),
			"Principal":   strProp(props, "Principal"),
		}
		if sa := strProp(props, "SourceArn"); sa != "" {
			reqMap["SourceArn"] = sa
		}
		if sacct := strProp(props, "SourceAccount"); sacct != "" {
			reqMap["SourceAccount"] = sacct
		}
		raw, _ := json.Marshal(reqMap)
		code, body, err := s.callGW(ctx, caller, reg, "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(fnName)+"/policy", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("AddPermission %s: code=%d err=%v body=%s", fnName, code, err, string(body))
		}
		return fnName + "-" + logicalID, map[string]any{}, nil

	case "AWS::Lambda::EventSourceMapping":
		raw, _ := json.Marshal(props)
		code, body, err := s.callGW(ctx, caller, reg, "lambda", http.MethodPost, "/2015-03-31/event-source-mappings", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateEventSourceMapping: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			UUID string `json:"UUID"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.UUID, map[string]any{"Id": resp.UUID}, nil

	case "AWS::Events::Rule":
		name := genName("Name")
		reqMap := map[string]any{"Name": name}
		for _, k := range []string{"EventBusName", "ScheduleExpression", "State", "Description"} {
			if v, ok := props[k]; ok {
				reqMap[k] = v
			}
		}
		if ep, ok := props["EventPattern"]; ok {
			reqMap["EventPattern"] = jsonProp(props, "EventPattern")
			_ = ep
		}
		raw, _ := json.Marshal(reqMap)
		code, body, err := s.callGW(ctx, caller, reg, "events", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AWSEvents.PutRule",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("PutRule %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			RuleArn string `json:"RuleArn"`
		}
		_ = json.Unmarshal(body, &resp)
		arn := resp.RuleArn
		if arn == "" {
			arn = fmt.Sprintf("arn:aws:events:%s:%s:rule/%s", reg, acct, name)
		}
		if tgts, ok := props["Targets"].([]any); ok && len(tgts) > 0 {
			tReq := map[string]any{"Rule": name, "Targets": tgts}
			if eb := strProp(props, "EventBusName"); eb != "" {
				tReq["EventBusName"] = eb
			}
			tRaw, _ := json.Marshal(tReq)
			_, _, _ = s.callGW(ctx, caller, reg, "events", http.MethodPost, "/", map[string]string{
				"Content-Type": "application/x-amz-json-1.1",
				"X-Amz-Target": "AWSEvents.PutTargets",
			}, tRaw)
		}
		return name, map[string]any{"Arn": arn}, nil

	case "AWS::StepFunctions::StateMachine":
		name := genName("StateMachineName")
		defStr := strProp(props, "DefinitionString")
		if defStr == "" && props["Definition"] != nil {
			defStr = jsonProp(props, "Definition")
		}
		smType := strProp(props, "StateMachineType")
		if smType == "" {
			smType = "STANDARD"
		}
		raw, _ := json.Marshal(map[string]any{
			"name":       name,
			"definition": defStr,
			"roleArn":    strProp(props, "RoleArn"),
			"type":       smType,
		})
		code, body, err := s.callGW(ctx, caller, reg, "states", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.0",
			"X-Amz-Target": "AWSStepFunctions.CreateStateMachine",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateStateMachine %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			StateMachineArn string `json:"stateMachineArn"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.StateMachineArn, map[string]any{"Arn": resp.StateMachineArn, "Name": name}, nil

	case "AWS::ApiGateway::RestApi":
		name := genName("Name")
		raw, _ := json.Marshal(map[string]string{"name": name, "description": strProp(props, "Description")})
		code, body, err := s.callGW(ctx, caller, reg, "apigateway", http.MethodPost, "/restapis", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateRestApi %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			ID             string `json:"id"`
			RootResourceId string `json:"rootResourceId"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.ID, map[string]any{"RootResourceId": resp.RootResourceId}, nil

	case "AWS::ApiGateway::Resource":
		apiID := strProp(props, "RestApiId")
		parentID := strProp(props, "ParentId")
		raw, _ := json.Marshal(map[string]string{"pathPart": strProp(props, "PathPart")})
		code, body, err := s.callGW(ctx, caller, reg, "apigateway", http.MethodPost, "/restapis/"+apiID+"/resources/"+parentID, map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateResource: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.ID, map[string]any{}, nil

	case "AWS::ApiGateway::Method":
		apiID := strProp(props, "RestApiId")
		resID := strProp(props, "ResourceId")
		meth := strings.ToUpper(strProp(props, "HttpMethod"))
		auth := strProp(props, "AuthorizationType")
		if auth == "" {
			auth = "NONE"
		}
		raw, _ := json.Marshal(map[string]string{"authorizationType": auth})
		code, body, err := s.callGW(ctx, caller, reg, "apigateway", http.MethodPut, "/restapis/"+apiID+"/resources/"+resID+"/methods/"+meth, map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("PutMethod: code=%d err=%v body=%s", code, err, string(body))
		}
		if integ, ok := props["Integration"].(map[string]any); ok {
			iRaw, _ := json.Marshal(integ)
			_, _, _ = s.callGW(ctx, caller, reg, "apigateway", http.MethodPut, "/restapis/"+apiID+"/resources/"+resID+"/methods/"+meth+"/integration", map[string]string{"Content-Type": "application/json"}, iRaw)
		}
		return apiID + "-" + resID + "-" + meth, map[string]any{}, nil

	case "AWS::ApiGateway::Deployment":
		apiID := strProp(props, "RestApiId")
		raw, _ := json.Marshal(map[string]string{"description": strProp(props, "Description"), "stageName": strProp(props, "StageName")})
		code, body, err := s.callGW(ctx, caller, reg, "apigateway", http.MethodPost, "/restapis/"+apiID+"/deployments", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateDeployment: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.ID, map[string]any{}, nil

	case "AWS::ApiGateway::Stage":
		apiID := strProp(props, "RestApiId")
		stName := strProp(props, "StageName")
		raw, _ := json.Marshal(map[string]string{"stageName": stName, "deploymentId": strProp(props, "DeploymentId")})
		code, body, err := s.callGW(ctx, caller, reg, "apigateway", http.MethodPost, "/restapis/"+apiID+"/stages", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateStage: code=%d err=%v body=%s", code, err, string(body))
		}
		return stName, map[string]any{}, nil

	case "AWS::ApiGatewayV2::Api":
		name := genName("Name")
		proto := strProp(props, "ProtocolType")
		if proto == "" {
			proto = "HTTP"
		}
		raw, _ := json.Marshal(map[string]string{"name": name, "protocolType": proto})
		code, body, err := s.callGW(ctx, caller, reg, "apigatewayv2", http.MethodPost, "/v2/apis", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateApi: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ApiId       string `json:"apiId"`
			ApiEndpoint string `json:"apiEndpoint"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.ApiId, map[string]any{"ApiEndpoint": resp.ApiEndpoint}, nil

	case "AWS::ApiGatewayV2::Integration":
		apiID := strProp(props, "ApiId")
		raw, _ := json.Marshal(props)
		code, body, err := s.callGW(ctx, caller, reg, "apigatewayv2", http.MethodPost, "/v2/apis/"+apiID+"/integrations", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateIntegration: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			IntegrationId string `json:"integrationId"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.IntegrationId, map[string]any{}, nil

	case "AWS::ApiGatewayV2::Route":
		apiID := strProp(props, "ApiId")
		raw, _ := json.Marshal(props)
		code, body, err := s.callGW(ctx, caller, reg, "apigatewayv2", http.MethodPost, "/v2/apis/"+apiID+"/routes", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateRoute: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			RouteId string `json:"routeId"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.RouteId, map[string]any{}, nil

	case "AWS::ApiGatewayV2::Stage":
		apiID := strProp(props, "ApiId")
		raw, _ := json.Marshal(props)
		code, body, err := s.callGW(ctx, caller, reg, "apigatewayv2", http.MethodPost, "/v2/apis/"+apiID+"/stages", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateStageV2: code=%d err=%v body=%s", code, err, string(body))
		}
		return strProp(props, "StageName"), map[string]any{}, nil

	case "AWS::EC2::VPC":
		cidr := strProp(props, "CidrBlock")
		form := url.Values{"Action": {"CreateVpc"}, "Version": {"2016-11-15"}, "CidrBlock": {cidr}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateVpc: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			VpcId string `xml:"vpc>vpcId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.VpcId, map[string]any{"CidrBlock": cidr}, nil

	case "AWS::EC2::Subnet":
		form := url.Values{"Action": {"CreateSubnet"}, "Version": {"2016-11-15"}, "VpcId": {strProp(props, "VpcId")}, "CidrBlock": {strProp(props, "CidrBlock")}}
		if az := strProp(props, "AvailabilityZone"); az != "" {
			form.Set("AvailabilityZone", az)
		}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateSubnet: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			SubnetId string `xml:"subnet>subnetId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.SubnetId, map[string]any{}, nil

	case "AWS::EC2::InternetGateway":
		form := url.Values{"Action": {"CreateInternetGateway"}, "Version": {"2016-11-15"}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateInternetGateway: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `xml:"internetGateway>internetGatewayId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ID, map[string]any{}, nil

	case "AWS::EC2::VPCGatewayAttachment":
		vpcID := strProp(props, "VpcId")
		igwID := strProp(props, "InternetGatewayId")
		form := url.Values{"Action": {"AttachInternetGateway"}, "Version": {"2016-11-15"}, "VpcId": {vpcID}, "InternetGatewayId": {igwID}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("AttachInternetGateway: code=%d err=%v body=%s", code, err, string(body))
		}
		return vpcID + "|" + igwID, map[string]any{}, nil

	case "AWS::EC2::RouteTable":
		form := url.Values{"Action": {"CreateRouteTable"}, "Version": {"2016-11-15"}, "VpcId": {strProp(props, "VpcId")}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateRouteTable: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `xml:"routeTable>routeTableId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ID, map[string]any{}, nil

	case "AWS::EC2::Route":
		rtID := strProp(props, "RouteTableId")
		dest := strProp(props, "DestinationCidrBlock")
		form := url.Values{"Action": {"CreateRoute"}, "Version": {"2016-11-15"}, "RouteTableId": {rtID}, "DestinationCidrBlock": {dest}}
		if g := strProp(props, "GatewayId"); g != "" {
			form.Set("GatewayId", g)
		}
		if n := strProp(props, "NatGatewayId"); n != "" {
			form.Set("NatGatewayId", n)
		}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateRoute: code=%d err=%v body=%s", code, err, string(body))
		}
		return rtID + "|" + dest, map[string]any{}, nil

	case "AWS::EC2::SubnetRouteTableAssociation":
		form := url.Values{"Action": {"AssociateRouteTable"}, "Version": {"2016-11-15"}, "RouteTableId": {strProp(props, "RouteTableId")}, "SubnetId": {strProp(props, "SubnetId")}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("AssociateRouteTable: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `xml:"associationId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ID, map[string]any{}, nil

	case "AWS::EC2::SecurityGroup":
		name := genName("GroupName")
		desc := strProp(props, "GroupDescription")
		if desc == "" {
			desc = name
		}
		form := url.Values{"Action": {"CreateSecurityGroup"}, "Version": {"2016-11-15"}, "GroupName": {name}, "GroupDescription": {desc}}
		if v := strProp(props, "VpcId"); v != "" {
			form.Set("VpcId", v)
		}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateSecurityGroup: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			GroupId string `xml:"groupId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.GroupId, map[string]any{"GroupId": resp.GroupId}, nil

	case "AWS::EC2::Instance":
		form := url.Values{"Action": {"RunInstances"}, "Version": {"2016-11-15"}, "MinCount": {"1"}, "MaxCount": {"1"}}
		for _, k := range []string{"ImageId", "InstanceType", "SubnetId", "KeyName", "UserData"} {
			if v := strProp(props, k); v != "" {
				form.Set(k, v)
			}
		}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("RunInstances: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			InstanceId string `xml:"instancesSet>item>instanceId"`
			PrivateIp  string `xml:"instancesSet>item>privateIpAddress"`
			PublicIp   string `xml:"instancesSet>item>ipAddress"`
			AZ         string `xml:"instancesSet>item>placement>availabilityZone"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.InstanceId, map[string]any{"PrivateIp": resp.PrivateIp, "PublicIp": resp.PublicIp, "AvailabilityZone": resp.AZ}, nil

	case "AWS::EC2::Volume":
		form := url.Values{"Action": {"CreateVolume"}, "Version": {"2016-11-15"}, "AvailabilityZone": {strProp(props, "AvailabilityZone")}}
		if sz := strProp(props, "Size"); sz != "" {
			form.Set("Size", sz)
		}
		if vt := strProp(props, "VolumeType"); vt != "" {
			form.Set("VolumeType", vt)
		}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateVolume: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `xml:"volumeId"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ID, map[string]any{}, nil

	case "AWS::Logs::LogGroup":
		name := genName("LogGroupName")
		raw, _ := json.Marshal(map[string]string{"logGroupName": name})
		code, body, err := s.callGW(ctx, caller, reg, "logs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "Logs_20140328.CreateLogGroup",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateLogGroup %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		arn := fmt.Sprintf("arn:aws:logs:%s:%s:log-group:%s:*", reg, acct, name)
		return name, map[string]any{"Arn": arn}, nil

	case "AWS::CloudWatch::Alarm":
		name := genName("AlarmName")
		payload := cloneMap(props)
		payload["AlarmName"] = name
		raw, _ := json.Marshal(payload)
		code, body, err := s.callGW(ctx, caller, reg, "monitoring", http.MethodPost, "/", map[string]string{
			"Content-Type":      "application/x-amz-json-1.0",
			"X-Amz-Target":      "GraniteServiceVersion20100801.PutMetricAlarm",
			"X-Amzn-Query-Mode": "true",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("PutMetricAlarm %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		return name, map[string]any{"Arn": fmt.Sprintf("arn:aws:cloudwatch:%s:%s:alarm:%s", reg, acct, name)}, nil

	case "AWS::KMS::Key":
		raw, _ := json.Marshal(map[string]any{"Description": strProp(props, "Description"), "Policy": jsonProp(props, "KeyPolicy")})
		code, body, err := s.callGW(ctx, caller, reg, "kms", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "TrentService.CreateKey",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateKey: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			KeyMetadata struct {
				KeyId string `json:"KeyId"`
				Arn   string `json:"Arn"`
			} `json:"KeyMetadata"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.KeyMetadata.KeyId, map[string]any{"Arn": resp.KeyMetadata.Arn, "KeyId": resp.KeyMetadata.KeyId}, nil

	case "AWS::SecretsManager::Secret":
		name := genName("Name")
		reqMap := map[string]any{"Name": name}
		if d := strProp(props, "Description"); d != "" {
			reqMap["Description"] = d
		}
		if ss := strProp(props, "SecretString"); ss != "" {
			reqMap["SecretString"] = ss
		}
		raw, _ := json.Marshal(reqMap)
		code, body, err := s.callGW(ctx, caller, reg, "secretsmanager", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "secretsmanager.CreateSecret",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateSecret %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			ARN string `json:"ARN"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.ARN, map[string]any{"Arn": resp.ARN}, nil

	case "AWS::SSM::Parameter":
		name := genName("Name")
		ptype := strProp(props, "Type")
		if ptype == "" {
			ptype = "String"
		}
		raw, _ := json.Marshal(map[string]any{
			"Name":      name,
			"Value":     strProp(props, "Value"),
			"Type":      ptype,
			"Overwrite": true,
		})
		code, body, err := s.callGW(ctx, caller, reg, "ssm", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonSSM.PutParameter",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("PutParameter %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		return name, map[string]any{"Type": ptype, "Value": strProp(props, "Value")}, nil

	case "AWS::ECR::Repository":
		name := genName("RepositoryName")
		raw, _ := json.Marshal(map[string]string{"repositoryName": name})
		code, body, err := s.callGW(ctx, caller, reg, "ecr", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonEC2ContainerRegistry_V20150921.CreateRepository",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateRepository %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			Repository struct {
				RepositoryArn string `json:"repositoryArn"`
				RepositoryUri string `json:"repositoryUri"`
			} `json:"repository"`
		}
		_ = json.Unmarshal(body, &resp)
		return name, map[string]any{"Arn": resp.Repository.RepositoryArn, "RepositoryUri": resp.Repository.RepositoryUri}, nil

	case "AWS::ECS::Cluster":
		name := genName("ClusterName")
		raw, _ := json.Marshal(map[string]string{"clusterName": name})
		code, body, err := s.callGW(ctx, caller, reg, "ecs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.CreateCluster",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateCluster %s: code=%d err=%v body=%s", name, code, err, string(body))
		}
		var resp struct {
			Cluster struct {
				ClusterArn string `json:"clusterArn"`
			} `json:"cluster"`
		}
		_ = json.Unmarshal(body, &resp)
		return name, map[string]any{"Arn": resp.Cluster.ClusterArn}, nil

	case "AWS::ECS::TaskDefinition":
		raw, _ := json.Marshal(props)
		code, body, err := s.callGW(ctx, caller, reg, "ecs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.RegisterTaskDefinition",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("RegisterTaskDefinition: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			TaskDefinition struct {
				TaskDefinitionArn string `json:"taskDefinitionArn"`
			} `json:"taskDefinition"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.TaskDefinition.TaskDefinitionArn, map[string]any{}, nil

	case "AWS::ECS::Service":
		raw, _ := json.Marshal(props)
		code, body, err := s.callGW(ctx, caller, reg, "ecs", http.MethodPost, "/", map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AmazonEC2ContainerServiceV20141113.CreateService",
		}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateService: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			Service struct {
				ServiceArn  string `json:"serviceArn"`
				ServiceName string `json:"serviceName"`
			} `json:"service"`
		}
		_ = json.Unmarshal(body, &resp)
		return resp.Service.ServiceArn, map[string]any{"Name": resp.Service.ServiceName}, nil

	case "AWS::ElasticLoadBalancingV2::LoadBalancer":
		name := genName("Name")
		form := url.Values{"Action": {"CreateLoadBalancer"}, "Version": {"2015-12-01"}, "Name": {name}}
		if t := strProp(props, "Type"); t != "" {
			form.Set("Type", t)
		}
		if s := strProp(props, "Scheme"); s != "" {
			form.Set("Scheme", s)
		}
		if subs, ok := props["Subnets"].([]any); ok {
			for i, sn := range subs {
				form.Set(fmt.Sprintf("Subnets.member.%d", i+1), fmt.Sprint(sn))
			}
		}
		code, body, err := s.callGW(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateLoadBalancer: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ARN string `xml:"CreateLoadBalancerResult>LoadBalancers>member>LoadBalancerArn"`
			DNS string `xml:"CreateLoadBalancerResult>LoadBalancers>member>DNSName"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ARN, map[string]any{"DNSName": resp.DNS, "LoadBalancerArn": resp.ARN, "LoadBalancerFullName": name}, nil

	case "AWS::ElasticLoadBalancingV2::TargetGroup":
		name := genName("Name")
		form := url.Values{"Action": {"CreateTargetGroup"}, "Version": {"2015-12-01"}, "Name": {name}}
		for _, k := range []string{"Protocol", "Port", "VpcId", "TargetType"} {
			if v := strProp(props, k); v != "" {
				form.Set(k, v)
			}
		}
		code, body, err := s.callGW(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateTargetGroup: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ARN string `xml:"CreateTargetGroupResult>TargetGroups>member>TargetGroupArn"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ARN, map[string]any{"TargetGroupArn": resp.ARN}, nil

	case "AWS::ElasticLoadBalancingV2::Listener":
		form := url.Values{"Action": {"CreateListener"}, "Version": {"2015-12-01"}}
		for _, k := range []string{"LoadBalancerArn", "Protocol", "Port"} {
			if v := strProp(props, k); v != "" {
				form.Set(k, v)
			}
		}
		if acts, ok := props["DefaultActions"].([]any); ok {
			for i, a := range acts {
				if am, ok := a.(map[string]any); ok {
					form.Set(fmt.Sprintf("DefaultActions.member.%d.Type", i+1), strProp(am, "Type"))
					if tg := strProp(am, "TargetGroupArn"); tg != "" {
						form.Set(fmt.Sprintf("DefaultActions.member.%d.TargetGroupArn", i+1), tg)
					}
				}
			}
		}
		code, body, err := s.callGW(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateListener: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ARN string `xml:"CreateListenerResult>Listeners>member>ListenerArn"`
		}
		_ = xml.Unmarshal(body, &resp)
		return resp.ARN, map[string]any{}, nil

	case "AWS::Route53::HostedZone":
		name := strProp(props, "Name")
		xmlBody := fmt.Sprintf(`<CreateHostedZoneRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><Name>%s</Name><CallerReference>cfn-%s</CallerReference></CreateHostedZoneRequest>`, name, shortID())
		code, body, err := s.callGW(ctx, caller, "us-east-1", "route53", http.MethodPost, "/2013-04-01/hostedzone", map[string]string{"Content-Type": "application/xml"}, []byte(xmlBody))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateHostedZone: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			ID string `xml:"HostedZone>Id"`
		}
		_ = xml.Unmarshal(body, &resp)
		return strings.TrimPrefix(resp.ID, "/hostedzone/"), map[string]any{}, nil

	case "AWS::Route53::RecordSet":
		hzID := strings.TrimPrefix(strProp(props, "HostedZoneId"), "/hostedzone/")
		rName := strProp(props, "Name")
		rType := strProp(props, "Type")
		ttl := strProp(props, "TTL")
		if ttl == "" {
			ttl = "300"
		}
		var rrs strings.Builder
		if recs, ok := props["ResourceRecords"].([]any); ok {
			for _, r := range recs {
				rrs.WriteString("<ResourceRecord><Value>" + fmt.Sprint(r) + "</Value></ResourceRecord>")
			}
		}
		xmlBody := fmt.Sprintf(`<ChangeResourceRecordSetsRequest xmlns="https://route53.amazonaws.com/doc/2013-04-01/"><ChangeBatch><Changes><Change><Action>UPSERT</Action><ResourceRecordSet><Name>%s</Name><Type>%s</Type><TTL>%s</TTL><ResourceRecords>%s</ResourceRecords></ResourceRecordSet></Change></Changes></ChangeBatch></ChangeResourceRecordSetsRequest>`, rName, rType, ttl, rrs.String())
		code, body, err := s.callGW(ctx, caller, "us-east-1", "route53", http.MethodPost, "/2013-04-01/hostedzone/"+hzID+"/rrset", map[string]string{"Content-Type": "application/xml"}, []byte(xmlBody))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("ChangeResourceRecordSets: code=%d err=%v body=%s", code, err, string(body))
		}
		return rName, map[string]any{}, nil
	case "AWS::S3::BucketPolicy":
		bucket := strProp(props, "Bucket")
		polDoc := jsonProp(props, "PolicyDocument")
		code, body, err := s.callGW(ctx, caller, reg, "s3", http.MethodPut, "/"+url.PathEscape(bucket)+"?policy", map[string]string{"Content-Type": "application/json"}, []byte(polDoc))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("PutBucketPolicy: code=%d err=%v body=%s", code, err, string(body))
		}
		return bucket + "-policy", map[string]any{"Bucket": bucket}, nil

	case "AWS::RDS::DBInstance":
		dbID := genName("DBInstanceIdentifier")
		f := url.Values{
			"Action":               {"CreateDBInstance"},
			"Version":              {"2014-10-31"},
			"DBInstanceIdentifier": {dbID},
			"Engine":               {firstNonEmpty(strProp(props, "Engine"), "postgres")},
			"DBInstanceClass":      {firstNonEmpty(strProp(props, "DBInstanceClass"), "db.t3.micro")},
			"MasterUsername":       {firstNonEmpty(strProp(props, "MasterUsername"), "admin")},
			"MasterUserPassword":   {firstNonEmpty(strProp(props, "MasterUserPassword"), "ArenaPass123!")},
		}
		if dn := strProp(props, "DBName"); dn != "" {
			f.Set("DBName", dn)
		}
		code, body, err := s.callGW(ctx, caller, reg, "rds", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateDBInstance: code=%d err=%v body=%s", code, err, string(body))
		}
		return dbID, map[string]any{"Arn": fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, dbID), "Endpoint.Address": dbID + ".rds.local"}, nil

	case "AWS::RDS::DBCluster":
		clID := genName("DBClusterIdentifier")
		f := url.Values{
			"Action":              {"CreateDBCluster"},
			"Version":             {"2014-10-31"},
			"DBClusterIdentifier": {clID},
			"Engine":              {firstNonEmpty(strProp(props, "Engine"), "aurora-postgresql")},
			"MasterUsername":      {firstNonEmpty(strProp(props, "MasterUsername"), "admin")},
			"MasterUserPassword":  {firstNonEmpty(strProp(props, "MasterUserPassword"), "ArenaPass123!")},
		}
		code, body, err := s.callGW(ctx, caller, reg, "rds", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateDBCluster: code=%d err=%v body=%s", code, err, string(body))
		}
		return clID, map[string]any{"Arn": fmt.Sprintf("arn:aws:rds:%s:%s:cluster:%s", reg, acct, clID)}, nil

	case "AWS::ElastiCache::CacheCluster":
		cid := genName("ClusterId")
		f := url.Values{
			"Action":          {"CreateCacheCluster"},
			"Version":         {"2015-02-02"},
			"CacheClusterId":  {cid},
			"Engine":          {firstNonEmpty(strProp(props, "Engine"), "redis")},
			"CacheNodeType":   {firstNonEmpty(strProp(props, "CacheNodeType"), "cache.t3.micro")},
			"NumCacheNodes":   {firstNonEmpty(strProp(props, "NumCacheNodes"), "1")},
		}
		code, body, err := s.callGW(ctx, caller, reg, "elasticache", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateCacheCluster: code=%d err=%v body=%s", code, err, string(body))
		}
		return cid, map[string]any{"Arn": fmt.Sprintf("arn:aws:elasticache:%s:%s:cluster:%s", reg, acct, cid)}, nil

	case "AWS::AutoScaling::AutoScalingGroup":
		name := genName("AutoScalingGroupName")
		f := url.Values{
			"Action":               {"CreateAutoScalingGroup"},
			"Version":              {"2011-01-01"},
			"AutoScalingGroupName": {name},
			"MinSize":              {firstNonEmpty(strProp(props, "MinSize"), "1")},
			"MaxSize":              {firstNonEmpty(strProp(props, "MaxSize"), "1")},
			"DesiredCapacity":      {firstNonEmpty(strProp(props, "DesiredCapacity"), strProp(props, "MinSize"), "1")},
		}
		if lt, ok := props["LaunchTemplate"].(map[string]any); ok {
			if id := strProp(lt, "LaunchTemplateId"); id != "" {
				f.Set("LaunchTemplate.LaunchTemplateId", id)
			}
			if v := strProp(lt, "Version"); v != "" {
				f.Set("LaunchTemplate.Version", v)
			}
		}
		if subs, ok := props["VPCZoneIdentifier"].(string); ok && subs != "" {
			f.Set("VPCZoneIdentifier", subs)
		}
		code, body, err := s.callGW(ctx, caller, reg, "autoscaling", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateAutoScalingGroup: code=%d err=%v body=%s", code, err, string(body))
		}
		return name, map[string]any{"Arn": fmt.Sprintf("arn:aws:autoscaling:%s:%s:autoScalingGroup::autoScalingGroupName/%s", reg, acct, name)}, nil

	case "AWS::EKS::Cluster":
		name := genName("Name")
		payload := map[string]any{
			"name":    name,
			"roleArn": strProp(props, "RoleArn"),
			"version": firstNonEmpty(strProp(props, "Version"), "1.30"),
		}
		if vpcCfg, ok := props["ResourcesVpcConfig"]; ok {
			payload["resourcesVpcConfig"] = vpcCfg
		}
		raw, _ := json.Marshal(payload)
		code, body, err := s.callGW(ctx, caller, reg, "eks", http.MethodPost, "/clusters", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateCluster: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			Cluster struct {
				Arn      string `json:"arn"`
				Endpoint string `json:"endpoint"`
			} `json:"cluster"`
		}
		_ = json.Unmarshal(body, &resp)
		if resp.Cluster.Arn == "" {
			resp.Cluster.Arn = fmt.Sprintf("arn:aws:eks:%s:%s:cluster/%s", reg, acct, name)
		}
		return name, map[string]any{"Arn": resp.Cluster.Arn, "Endpoint": resp.Cluster.Endpoint}, nil

	case "AWS::WAFv2::WebACL":
		name := genName("Name")
		scope := firstNonEmpty(strProp(props, "Scope"), "REGIONAL")
		payload := map[string]any{
			"Name":             name,
			"Scope":            scope,
			"DefaultAction":    props["DefaultAction"],
			"Rules":            props["Rules"],
			"VisibilityConfig": props["VisibilityConfig"],
		}
		if payload["DefaultAction"] == nil {
			payload["DefaultAction"] = map[string]any{"Allow": map[string]any{}}
		}
		raw, _ := json.Marshal(payload)
		code, body, err := s.callGW(ctx, caller, reg, "wafv2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AWSWAF_20190729.CreateWebACL"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("CreateWebACL: code=%d err=%v body=%s", code, err, string(body))
		}
		var resp struct {
			Summary struct {
				ARN string `json:"ARN"`
				ID  string `json:"Id"`
			} `json:"Summary"`
		}
		_ = json.Unmarshal(body, &resp)
		if resp.Summary.ARN == "" {
			resp.Summary.ARN = fmt.Sprintf("arn:aws:wafv2:%s:%s:regional/webacl/%s/%s", reg, acct, name, shortID())
		}
		return resp.Summary.ARN, map[string]any{"Arn": resp.Summary.ARN, "Id": resp.Summary.ID}, nil
	}

	// Custom::* resources invoke ServiceToken Lambda.
	if strings.HasPrefix(resType, "Custom::") {
		tok := strProp(props, "ServiceToken")
		if strings.HasPrefix(tok, "arn:aws:lambda:") {
			parts := strings.Split(tok, ":")
			if len(parts) >= 7 {
				evBody, _ := json.Marshal(map[string]any{
					"RequestType":        "Create",
					"StackId":            stackName,
					"LogicalResourceId":  logicalID,
					"ResourceType":       resType,
					"ResourceProperties": props,
				})
				code, body, err := s.callGW(ctx, caller, parts[3], "lambda", http.MethodPost, "/2015-03-31/functions/"+url.PathEscape(parts[6])+"/invocations", map[string]string{"Content-Type": "application/json"}, evBody)
				if err != nil || code >= 400 {
					return "", nil, fmt.Errorf("Custom resource %s failed: code=%d err=%v body=%s", resType, code, err, string(body))
				}
				var resp struct {
					PhysicalResourceId string         `json:"PhysicalResourceId"`
					Data               map[string]any `json:"Data"`
				}
				_ = json.Unmarshal(body, &resp)
				if resp.PhysicalResourceId == "" {
					resp.PhysicalResourceId = logicalID + "-" + shortID()
				}
				return resp.PhysicalResourceId, resp.Data, nil
			}
		}
	}

	return "", nil, fmt.Errorf("unsupported resource type %s", resType)
}

func (s *Service) deleteResource(ctx context.Context, caller *sts.CallerIdentity, reg string, res *StackResource) {
	if s.deleteHook != nil {
		s.deleteHook(ctx, caller, reg, res)
		return
	}
	phys := res.PhysicalResourceId
	if phys == "" {
		return
	}
	switch res.ResourceType {
	case "AWS::S3::Bucket":
		_, _, _ = s.callGW(ctx, caller, reg, "s3", http.MethodDelete, "/"+url.PathEscape(phys), nil, nil)
	case "AWS::DynamoDB::Table":
		raw, _ := json.Marshal(map[string]string{"TableName": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "dynamodb", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "DynamoDB_20120810.DeleteTable"}, raw)
	case "AWS::SQS::Queue":
		raw, _ := json.Marshal(map[string]string{"QueueUrl": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "sqs", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "AmazonSQS.DeleteQueue"}, raw)
	case "AWS::SNS::Topic":
		f := url.Values{"Action": {"DeleteTopic"}, "TopicArn": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "sns", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::IAM::Role":
		f := url.Values{"Action": {"DeleteRole"}, "RoleName": {phys}}
		_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::IAM::ManagedPolicy":
		f := url.Values{"Action": {"DeletePolicy"}, "PolicyArn": {phys}}
		_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::IAM::Policy":
		if role := strProp(res.Props, "Roles"); role != "" {
			f := url.Values{"Action": {"DeleteRolePolicy"}, "RoleName": {role}, "PolicyName": {phys}}
			_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		}
	case "AWS::IAM::InstanceProfile":
		f := url.Values{"Action": {"DeleteInstanceProfile"}, "InstanceProfileName": {phys}}
		_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::SNS::Subscription":
		f := url.Values{"Action": {"Unsubscribe"}, "SubscriptionArn": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "sns", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::Lambda::Function":
		_, _, _ = s.callGW(ctx, caller, reg, "lambda", http.MethodDelete, "/2015-03-31/functions/"+url.PathEscape(phys), nil, nil)
	case "AWS::Lambda::Permission":
		if fn := strProp(res.Props, "FunctionName"); fn != "" {
			_, _, _ = s.callGW(ctx, caller, reg, "lambda", http.MethodDelete, "/2015-03-31/functions/"+url.PathEscape(fn)+"/policy/"+url.PathEscape(phys), nil, nil)
		}
	case "AWS::Lambda::EventSourceMapping":
		_, _, _ = s.callGW(ctx, caller, reg, "lambda", http.MethodDelete, "/2015-03-31/event-source-mappings/"+url.PathEscape(phys), nil, nil)
	case "AWS::ApiGateway::RestApi":
		_, _, _ = s.callGW(ctx, caller, reg, "apigateway", http.MethodDelete, "/restapis/"+url.PathEscape(phys), nil, nil)
	case "AWS::ApiGateway::Stage":
		if apiID := strProp(res.Props, "RestApiId"); apiID != "" {
			_, _, _ = s.callGW(ctx, caller, reg, "apigateway", http.MethodDelete, "/restapis/"+url.PathEscape(apiID)+"/stages/"+url.PathEscape(phys), nil, nil)
		}
	case "AWS::ApiGatewayV2::Api":
		_, _, _ = s.callGW(ctx, caller, reg, "apigateway", http.MethodDelete, "/v2/apis/"+url.PathEscape(phys), nil, nil)
	case "AWS::ApiGatewayV2::Stage":
		if apiID := strProp(res.Props, "ApiId"); apiID != "" {
			_, _, _ = s.callGW(ctx, caller, reg, "apigateway", http.MethodDelete, "/v2/apis/"+url.PathEscape(apiID)+"/stages/"+url.PathEscape(phys), nil, nil)
		}
	case "AWS::Events::Rule":
		raw, _ := json.Marshal(map[string]any{"Name": phys, "Force": true})
		_, _, _ = s.callGW(ctx, caller, reg, "events", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AWSEvents.DeleteRule"}, raw)
	case "AWS::StepFunctions::StateMachine":
		raw, _ := json.Marshal(map[string]string{"stateMachineArn": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "states", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "AWSStepFunctions.DeleteStateMachine"}, raw)
	case "AWS::Logs::LogGroup":
		raw, _ := json.Marshal(map[string]string{"logGroupName": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "logs", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "Logs_20140328.DeleteLogGroup"}, raw)
	case "AWS::SSM::Parameter":
		raw, _ := json.Marshal(map[string]string{"Name": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "ssm", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonSSM.DeleteParameter"}, raw)
	case "AWS::SecretsManager::Secret":
		raw, _ := json.Marshal(map[string]any{"SecretId": phys, "ForceDeleteWithoutRecovery": true})
		_, _, _ = s.callGW(ctx, caller, reg, "secretsmanager", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "secretsmanager.DeleteSecret"}, raw)
	case "AWS::KMS::Key":
		raw, _ := json.Marshal(map[string]any{"KeyId": phys, "PendingWindowInDays": 7})
		_, _, _ = s.callGW(ctx, caller, reg, "kms", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "TrentService.ScheduleKeyDeletion"}, raw)
	case "AWS::CloudWatch::Alarm":
		raw, _ := json.Marshal(map[string]any{"AlarmNames": []string{phys}})
		_, _, _ = s.callGW(ctx, caller, reg, "monitoring", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "GraniteServiceVersion20100801.DeleteAlarms", "X-Amzn-Query-Mode": "true"}, raw)
	case "AWS::EC2::VPC":
		f := url.Values{"Action": {"DeleteVpc"}, "Version": {"2016-11-15"}, "VpcId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::Subnet":
		f := url.Values{"Action": {"DeleteSubnet"}, "Version": {"2016-11-15"}, "SubnetId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::InternetGateway":
		f := url.Values{"Action": {"DeleteInternetGateway"}, "Version": {"2016-11-15"}, "InternetGatewayId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::VPCGatewayAttachment":
		vpcID := strProp(res.Props, "VpcId")
		igwID := strProp(res.Props, "InternetGatewayId")
		if vpcID != "" && igwID != "" {
			f := url.Values{"Action": {"DetachInternetGateway"}, "Version": {"2016-11-15"}, "VpcId": {vpcID}, "InternetGatewayId": {igwID}}
			_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		}
	case "AWS::EC2::RouteTable":
		f := url.Values{"Action": {"DeleteRouteTable"}, "Version": {"2016-11-15"}, "RouteTableId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::Route":
		rtbID := strProp(res.Props, "RouteTableId")
		dst := strProp(res.Props, "DestinationCidrBlock")
		if rtbID != "" && dst != "" {
			f := url.Values{"Action": {"DeleteRoute"}, "Version": {"2016-11-15"}, "RouteTableId": {rtbID}, "DestinationCidrBlock": {dst}}
			_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		}
	case "AWS::EC2::SubnetRouteTableAssociation":
		f := url.Values{"Action": {"DisassociateRouteTable"}, "Version": {"2016-11-15"}, "AssociationId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::SecurityGroup":
		f := url.Values{"Action": {"DeleteSecurityGroup"}, "Version": {"2016-11-15"}, "GroupId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::Volume":
		f := url.Values{"Action": {"DeleteVolume"}, "Version": {"2016-11-15"}, "VolumeId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EC2::Instance":
		f := url.Values{"Action": {"TerminateInstances"}, "Version": {"2016-11-15"}, "InstanceId.1": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::ECR::Repository":
		raw, _ := json.Marshal(map[string]any{"repositoryName": phys, "force": true})
		_, _, _ = s.callGW(ctx, caller, reg, "ecr", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonEC2ContainerRegistry_V20150921.DeleteRepository"}, raw)
	case "AWS::ECS::Cluster":
		raw, _ := json.Marshal(map[string]string{"cluster": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "ecs", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonEC2ContainerServiceV20141113.DeleteCluster"}, raw)
	case "AWS::ECS::TaskDefinition":
		raw, _ := json.Marshal(map[string]string{"taskDefinition": phys})
		_, _, _ = s.callGW(ctx, caller, reg, "ecs", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonEC2ContainerServiceV20141113.DeregisterTaskDefinition"}, raw)
	case "AWS::ECS::Service":
		cluster := firstNonEmpty(strProp(res.Props, "Cluster"), "default")
		raw, _ := json.Marshal(map[string]any{"cluster": cluster, "service": phys, "force": true})
		_, _, _ = s.callGW(ctx, caller, reg, "ecs", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonEC2ContainerServiceV20141113.DeleteService"}, raw)
	case "AWS::ElasticLoadBalancingV2::LoadBalancer":
		f := url.Values{"Action": {"DeleteLoadBalancer"}, "Version": {"2015-12-01"}, "LoadBalancerArn": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::ElasticLoadBalancingV2::TargetGroup":
		f := url.Values{"Action": {"DeleteTargetGroup"}, "Version": {"2015-12-01"}, "TargetGroupArn": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::ElasticLoadBalancingV2::Listener":
		f := url.Values{"Action": {"DeleteListener"}, "Version": {"2015-12-01"}, "ListenerArn": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "elasticloadbalancing", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::Route53::HostedZone":
		_, _, _ = s.callGW(ctx, caller, "us-east-1", "route53", http.MethodDelete, "/2013-04-01/hostedzone/"+url.PathEscape(phys), nil, nil)
	case "AWS::S3::BucketPolicy":
		if bucket := strProp(res.Props, "Bucket"); bucket != "" {
			_, _, _ = s.callGW(ctx, caller, reg, "s3", http.MethodDelete, "/"+url.PathEscape(bucket)+"?policy", nil, nil)
		}
	case "AWS::RDS::DBInstance":
		f := url.Values{"Action": {"DeleteDBInstance"}, "Version": {"2014-10-31"}, "DBInstanceIdentifier": {phys}, "SkipFinalSnapshot": {"true"}}
		_, _, _ = s.callGW(ctx, caller, reg, "rds", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::RDS::DBCluster":
		f := url.Values{"Action": {"DeleteDBCluster"}, "Version": {"2014-10-31"}, "DBClusterIdentifier": {phys}, "SkipFinalSnapshot": {"true"}}
		_, _, _ = s.callGW(ctx, caller, reg, "rds", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::ElastiCache::CacheCluster":
		f := url.Values{"Action": {"DeleteCacheCluster"}, "Version": {"2015-02-02"}, "CacheClusterId": {phys}}
		_, _, _ = s.callGW(ctx, caller, reg, "elasticache", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::AutoScaling::AutoScalingGroup":
		f := url.Values{"Action": {"DeleteAutoScalingGroup"}, "Version": {"2011-01-01"}, "AutoScalingGroupName": {phys}, "ForceDelete": {"true"}}
		_, _, _ = s.callGW(ctx, caller, reg, "autoscaling", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
	case "AWS::EKS::Cluster":
		_, _, _ = s.callGW(ctx, caller, reg, "eks", http.MethodDelete, "/clusters/"+url.PathEscape(phys), nil, nil)
	case "AWS::WAFv2::WebACL":
		name := strProp(res.Props, "Name")
		scope := firstNonEmpty(strProp(res.Props, "Scope"), "REGIONAL")
		id := ""
		if res.Attrs != nil {
			id = strProp(res.Attrs, "Id")
		}
		if name != "" && id != "" {
			raw, _ := json.Marshal(map[string]string{"Name": name, "Scope": scope, "Id": id, "LockToken": "cfn-delete"})
			_, _, _ = s.callGW(ctx, caller, reg, "wafv2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AWSWAF_20190729.DeleteWebACL"}, raw)
		}
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func (s *Service) updateResource(ctx context.Context, caller *sts.CallerIdentity, reg, stackName, logicalID string, existing *StackResource, resType string, props map[string]any) (string, map[string]any, error) {
	if s.customProvisioner != nil {
		return s.customProvisioner(ctx, caller, reg, stackName, logicalID, resType, props)
	}
	phys := existing.PhysicalResourceId
	switch resType {
	case "AWS::SSM::Parameter":
		raw, _ := json.Marshal(map[string]any{
			"Name":      phys,
			"Value":     strProp(props, "Value"),
			"Type":      firstNonEmpty(strProp(props, "Type"), "String"),
			"Overwrite": true,
		})
		code, body, err := s.callGW(ctx, caller, reg, "ssm", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonSSM.PutParameter"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("PutParameter overwrite: code=%d err=%v body=%s", code, err, string(body))
		}
		return phys, existing.Attrs, nil
	case "AWS::S3::BucketPolicy":
		return s.createResource(ctx, caller, reg, stackName, logicalID, resType, props)
	case "AWS::IAM::Role":
		if desc := strProp(props, "Description"); desc != "" {
			f := url.Values{"Action": {"UpdateRoleDescription"}, "RoleName": {phys}, "Description": {desc}}
			_, _, _ = s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		}
		return phys, existing.Attrs, nil
	case "AWS::Lambda::Function":
		cfg := map[string]any{"FunctionName": phys}
		if mem := props["MemorySize"]; mem != nil {
			cfg["MemorySize"] = mem
		}
		if to := props["Timeout"]; to != nil {
			cfg["Timeout"] = to
		}
		if desc := strProp(props, "Description"); desc != "" {
			cfg["Description"] = desc
		}
		raw, _ := json.Marshal(cfg)
		code, body, err := s.callGW(ctx, caller, reg, "lambda", http.MethodPut, "/2015-03-31/functions/"+url.PathEscape(phys)+"/configuration", map[string]string{"Content-Type": "application/json"}, raw)
		if err != nil || code >= 400 {
			return "", nil, fmt.Errorf("UpdateFunctionConfiguration: code=%d err=%v body=%s", code, err, string(body))
		}
		return phys, existing.Attrs, nil
	default:
		s.deleteResource(ctx, caller, reg, existing)
		return s.createResource(ctx, caller, reg, stackName, logicalID, resType, props)
	}
}

// probeResourceDrift checks live service state via gateway for core CFN types.
// Returns ("", "") if probing is unavailable or unsupported for the type.
func (s *Service) probeResourceDrift(ctx context.Context, caller *sts.CallerIdentity, reg string, res *StackResource) (string, string) {
	if s.gw == nil || caller == nil || res == nil || res.PhysicalResourceId == "" {
		return "", ""
	}
	phys := res.PhysicalResourceId
	switch res.ResourceType {
	case "AWS::S3::Bucket":
		code, _, err := s.callGW(ctx, caller, reg, "s3", http.MethodHead, "/"+url.PathEscape(phys), nil, nil)
		if err == nil && code == http.StatusNotFound {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	case "AWS::DynamoDB::Table":
		raw, _ := json.Marshal(map[string]string{"TableName": phys})
		code, body, err := s.callGW(ctx, caller, reg, "dynamodb", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "DynamoDB_20120810.DescribeTable"}, raw)
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "ResourceNotFoundException")) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	case "AWS::SQS::Queue":
		raw, _ := json.Marshal(map[string]any{"QueueUrl": phys, "AttributeNames": []string{"All"}})
		code, body, err := s.callGW(ctx, caller, reg, "sqs", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.0", "X-Amz-Target": "AmazonSQS.GetQueueAttributes"}, raw)
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "NonExistentQueue")) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	case "AWS::IAM::Role":
		f := url.Values{"Action": {"GetRole"}, "RoleName": {phys}}
		code, body, err := s.callGW(ctx, caller, "us-east-1", "iam", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "NoSuchEntity")) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			if wantDesc := strProp(res.Props, "Description"); wantDesc != "" {
				var doc struct {
					Role struct {
						Description string `xml:"Description"`
					} `xml:"GetRoleResult>Role"`
				}
				if xml.Unmarshal(body, &doc) == nil && doc.Role.Description != wantDesc {
					rawAct, _ := json.Marshal(map[string]any{"Description": doc.Role.Description})
					return "MODIFIED", string(rawAct)
				}
			}
			return "IN_SYNC", ""
		}
	case "AWS::Lambda::Function":
		code, body, err := s.callGW(ctx, caller, reg, "lambda", http.MethodGet, "/2015-03-31/functions/"+url.PathEscape(phys), nil, nil)
		if err == nil && code == http.StatusNotFound {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			var resp struct {
				Configuration struct {
					Runtime    string `json:"Runtime"`
					MemorySize int    `json:"MemorySize"`
				} `json:"Configuration"`
			}
			if json.Unmarshal(body, &resp) == nil {
				wantRT := strProp(res.Props, "Runtime")
				if wantRT != "" && resp.Configuration.Runtime != "" && resp.Configuration.Runtime != wantRT {
					rawAct, _ := json.Marshal(map[string]any{"Runtime": resp.Configuration.Runtime, "MemorySize": resp.Configuration.MemorySize})
					return "MODIFIED", string(rawAct)
				}
			}
			return "IN_SYNC", ""
		}
	case "AWS::SSM::Parameter":
		raw, _ := json.Marshal(map[string]any{"Name": phys, "WithDecryption": true})
		code, body, err := s.callGW(ctx, caller, reg, "ssm", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "AmazonSSM.GetParameter"}, raw)
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "ParameterNotFound")) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			var resp struct {
				Parameter struct {
					Value string `json:"Value"`
				} `json:"Parameter"`
			}
			if json.Unmarshal(body, &resp) == nil {
				if wantVal := strProp(res.Props, "Value"); wantVal != "" && resp.Parameter.Value != wantVal {
					rawAct, _ := json.Marshal(map[string]any{"Name": phys, "Value": resp.Parameter.Value})
					return "MODIFIED", string(rawAct)
				}
			}
			return "IN_SYNC", ""
		}
	case "AWS::SecretsManager::Secret":
		raw, _ := json.Marshal(map[string]string{"SecretId": phys})
		code, body, err := s.callGW(ctx, caller, reg, "secretsmanager", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-amz-json-1.1", "X-Amz-Target": "secretsmanager.DescribeSecret"}, raw)
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "ResourceNotFoundException")) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	case "AWS::EC2::VPC":
		f := url.Values{"Action": {"DescribeVpcs"}, "Version": {"2016-11-15"}, "VpcId.1": {phys}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "InvalidVpcID.NotFound") || !strings.Contains(string(body), phys)) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	case "AWS::EC2::Subnet":
		f := url.Values{"Action": {"DescribeSubnets"}, "Version": {"2016-11-15"}, "SubnetId.1": {phys}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "InvalidSubnetID.NotFound") || !strings.Contains(string(body), phys)) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	case "AWS::EC2::SecurityGroup":
		f := url.Values{"Action": {"DescribeSecurityGroups"}, "Version": {"2016-11-15"}, "GroupId.1": {phys}}
		code, body, err := s.callGW(ctx, caller, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(f.Encode()))
		if err == nil && (code == http.StatusNotFound || strings.Contains(string(body), "InvalidGroup.NotFound") || !strings.Contains(string(body), phys)) {
			return "DELETED", "{}"
		}
		if err == nil && code < 400 {
			return "IN_SYNC", ""
		}
	}
	return "", ""
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
