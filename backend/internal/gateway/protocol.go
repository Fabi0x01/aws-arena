package gateway

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
)

type classifyError struct {
	protocol string
	status   int
	code     string
	message  string
}

func (e *classifyError) Error() string { return e.message }

// ParsedRequest captures the normalized AWS API intent extracted from any wire protocol.
type ParsedRequest struct {
	Service         string
	Action          string // IAM-style "svc:Action", e.g. "s3:PutObject"
	Operation       string // Bare action name, e.g. "PutObject"
	TargetPrefix    string // Smithy RPC v2 CBOR or X-Amz-Target prefix
	Region          string
	ResourceARNs    []string
	Context         map[string]string
	AccessKeyID     string
	IsPresigned     bool
	IsVirtualHosted bool
	Protocol        string // query, json-1.1, rest-xml, rest-json, smithy-rpc-v2-cbor
	RawBody         []byte
	Bucket          string
	ObjectKey       string
}

func iamActionPrefix(svc string) string {
	switch svc {
	case "monitoring":
		return "cloudwatch"
	case "tagging":
		return "tag"
	case "dynamodbstreams":
		return "dynamodb"
	default:
		return svc
	}
}

func ClassifyRequest(r *http.Request, body []byte) (*ParsedRequest, error) {
	ak, region, svc, _, presigned, err := ParseSigV4(r)
	if err != nil {
		return nil, err
	}
	svc = strings.ToLower(svc)
	p := &ParsedRequest{
		Service:     svc,
		Region:      region,
		AccessKeyID: ak,
		IsPresigned: presigned,
		Context:     map[string]string{"aws:RequestedRegion": region},
		RawBody:     body,
	}

	// Smithy RPC v2 CBOR (e.g., CloudWatch GraniteServiceVersion20100801).
	if isSmithyRPCV2CBOR(r) {
		tp, op, ok := parseSmithyRPCV2Path(r.URL.EscapedPath())
		if !ok {
			return nil, errors.New("malformed Smithy RPC v2 CBOR path")
		}
		mappedSvc := targetPrefixToService(tp, svc)
		p.Protocol = smithyRPCV2CBORProtocol
		p.TargetPrefix = tp
		p.Service = mappedSvc
		p.Operation = op
		p.Action = iamActionPrefix(mappedSvc) + ":" + op
		if payload, err := decodeCBORPayload(body); err == nil {
			extractJSONPayloadARNs(p, mappedSvc, region, payload)
		}
		if len(p.ResourceARNs) == 0 {
			p.ResourceARNs = []string{"*"}
		}
		return p, nil
	}

	// JSON 1.0 / 1.1 (e.g., KMS TrentService.Decrypt, DynamoDB, SQS, Organizations).
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		p.Protocol = "json-1.1"
		idx := strings.LastIndexByte(target, '.')
		if idx <= 0 || idx+1 >= len(target) {
			return nil, errors.New("malformed X-Amz-Target header")
		}
		op := target[idx+1:]
		if strings.ContainsAny(op, " \t\r\n") {
			return nil, errors.New("malformed X-Amz-Target operation")
		}
		p.TargetPrefix = target[:idx]
		p.Operation = op
		p.Action = iamActionPrefix(svc) + ":" + op
		var payload map[string]any
		if json.Unmarshal(body, &payload) == nil {
			extractJSONPayloadARNs(p, svc, region, payload)
		}
		if len(p.ResourceARNs) == 0 {
			p.ResourceARNs = []string{"*"}
		}
		return p, nil
	}

	// S3 REST-XML (path-style: /<bucket> or /<bucket>/<key>).
	if svc == "s3" {
		p.Protocol = "rest-xml"
		if err := classifyS3(r, p); err != nil {
			return nil, err
		}
		return p, nil
	}

	// Query/XML (IAM, STS, EC2, Elastic Beanstalk).
	if strings.Contains(r.Header.Get("Content-Type"), "x-www-form-urlencoded") || r.URL.Query().Get("Action") != "" || r.URL.Query().Get("Operation") != "" {
		p.Protocol = "query"
		op := r.URL.Query().Get("Action")
		if op == "" {
			op = r.URL.Query().Get("Operation")
		}
		if vals, err := url.ParseQuery(string(body)); err == nil {
			if op == "" {
				op = vals.Get("Action")
			}
			if op == "" {
				op = vals.Get("Operation")
			}
			if rArn := vals.Get("RoleArn"); rArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, rArn)
			}
			if pArn := vals.Get("PolicySourceArn"); pArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, pArn)
			}
			if tArn := vals.Get("TopicArn"); tArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, tArn)
			}
			if resArn := vals.Get("ResourceArn"); resArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, resArn)
			}
			if subArn := vals.Get("SubscriptionArn"); subArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, subArn)
			}
			if svc == "autoscaling" {
				if gn := vals.Get("AutoScalingGroupName"); gn != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:autoscaling:"+region+":*:autoScalingGroup:*:autoScalingGroupName/"+gn)
				}
			}
			if svc == "cloudformation" {
				addCFN := func(vals url.Values) {
					for k, vs := range vals {
						if strings.EqualFold(k, "StackName") {
							for _, sn := range vs {
								if sn == "" {
									continue
								}
								if strings.HasPrefix(sn, "arn:") {
									p.ResourceARNs = append(p.ResourceARNs, sn)
								} else {
									p.ResourceARNs = append(p.ResourceARNs, "arn:aws:cloudformation:"+region+":*:stack/"+sn+"/*")
								}
							}
						}
					}
				}
				addCFN(vals)
				addCFN(r.URL.Query())
				if len(p.ResourceARNs) == 0 {
					if cs := vals.Get("ChangeSetName"); cs != "" && strings.HasPrefix(cs, "arn:") {
						p.ResourceARNs = append(p.ResourceARNs, cs)
					} else if cs := r.URL.Query().Get("ChangeSetName"); cs != "" && strings.HasPrefix(cs, "arn:") {
						p.ResourceARNs = append(p.ResourceARNs, cs)
					}
				}
			}
		}
		if len(p.ResourceARNs) == 0 {
			for _, k := range []string{"RoleArn", "PolicySourceArn", "TopicArn", "ResourceArn", "SubscriptionArn"} {
				if v := r.URL.Query().Get(k); v != "" {
					p.ResourceARNs = append(p.ResourceARNs, v)
				}
			}
		}
		p.Operation = op
		p.Action = iamActionPrefix(svc) + ":" + op
		if len(p.ResourceARNs) == 0 {
			p.ResourceARNs = []string{"*"}
		}
		return p, nil
	}

	if svc == "controltower" {
		p.Protocol = "rest-json"
		switch r.URL.Path {
		case "/create-landing-zone":
			p.Operation = "CreateLandingZone"
		case "/get-landing-zone":
			p.Operation = "GetLandingZone"
		case "/list-landing-zones":
			p.Operation = "ListLandingZones"
		case "/delete-landing-zone":
			p.Operation = "DeleteLandingZone"
		case "/update-landing-zone":
			p.Operation = "UpdateLandingZone"
		case "/reset-landing-zone":
			p.Operation = "ResetLandingZone"
		case "/enable-control":
			p.Operation = "EnableControl"
		case "/update-enabled-control":
			p.Operation = "UpdateEnabledControl"
		case "/disable-control":
			p.Operation = "DisableControl"
		case "/list-enabled-controls":
			p.Operation = "ListEnabledControls"
		case "/get-enabled-control":
			p.Operation = "GetEnabledControl"
		case "/provision-account":
			p.Operation = "ProvisionAccount"
		case "/list-compliance-findings":
			p.Operation = "ListComplianceFindings"
		case "/list-baselines":
			p.Operation = "ListBaselines"
		case "/enable-baseline":
			p.Operation = "EnableBaseline"
		case "/disable-baseline":
			p.Operation = "DisableBaseline"
		case "/list-enabled-baselines":
			p.Operation = "ListEnabledBaselines"
		case "/get-enabled-baseline":
			p.Operation = "GetEnabledBaseline"
		case "/update-enabled-baseline":
			p.Operation = "UpdateEnabledBaseline"
		case "/reset-enabled-baseline":
			p.Operation = "ResetEnabledBaseline"
		case "/get-control-operation":
			p.Operation = "GetControlOperation"
		default:
			p.Operation = r.Method
		}
		p.Action = svc + ":" + p.Operation
		p.ResourceARNs = []string{"*"}
		return p, nil
	}

	if svc == "lambda" {
		p.Protocol = "rest-json"
		classifyLambda(r, p)
		return p, nil
	}
	if svc == "apigateway" {
		p.Protocol = "rest-json"
		if strings.HasPrefix(r.URL.Path, "/v2/") {
			classifyAPIGatewayV2(r, p)
		} else {
			classifyAPIGateway(r, p)
		}
		return p, nil
	}
	if svc == "apigatewayv2" {
		p.Protocol = "rest-json"
		classifyAPIGatewayV2(r, p)
		return p, nil
	}
	if svc == "cloudfront" {
		p.Protocol = "rest-xml"
		classifyCloudFront(r, p)
		return p, nil
	}
	if svc == "eks" {
		p.Protocol = "rest-json"
		classifyEKS(r, p)
		return p, nil
	}
	if svc == "scheduler" {
		p.Protocol = "rest-json"
		classifyScheduler(r, p)
		return p, nil
	}
	if svc == "guardduty" {
		p.Protocol = "rest-json"
		classifyGuardDuty(r, p)
		return p, nil
	}
	if svc == "xray" {
		p.Protocol = "rest-json"
		classifyXRay(r, p)
		return p, nil
	}
	if svc == "route53" {
		p.Protocol = "rest-xml"
		if err := classifyRoute53(r, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	if svc == "es" {
		p.Protocol = "rest-json"
		if err := classifyOpenSearch(r, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	if svc == "backup" {
		p.Protocol = "rest-json"
		if err := classifyBackup(r, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	if svc == "elasticfilesystem" {
		p.Protocol = "rest-json"
		if err := classifyEFS(r, p); err != nil {
			return nil, err
		}
		return p, nil
	}
	if classifyM20REST(svc, r, p) {
		return p, nil
	}
	if classifyFlociPackREST(svc, r, p) {
		return p, nil
	}

	p.Protocol = "rest-json"
	p.Operation = r.Method
	p.Action = iamActionPrefix(svc) + ":" + r.Method
	p.ResourceARNs = []string{"*"}
	return p, nil
}

func classifyLambda(r *http.Request, p *ParsedRequest) {
	path := strings.TrimSuffix(r.URL.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	m := r.Method
	switch {
	case strings.HasPrefix(path, "/2015-03-31/event-source-mappings"):
		rest := strings.TrimPrefix(path, "/2015-03-31/event-source-mappings")
		rest = strings.TrimPrefix(rest, "/")
		switch m {
		case http.MethodPost:
			p.Operation = "CreateEventSourceMapping"
		case http.MethodGet:
			if rest == "" {
				p.Operation = "ListEventSourceMappings"
			} else {
				p.Operation = "GetEventSourceMapping"
			}
		case http.MethodPut:
			p.Operation = "UpdateEventSourceMapping"
		case http.MethodDelete:
			p.Operation = "DeleteEventSourceMapping"
		default:
			p.Operation = m
		}
		p.Action = "lambda:" + p.Operation
		p.ResourceARNs = []string{"*"}
		return

	case path == "/2015-03-31/functions" || path == "/2015-03-31/functions/":
		if m == http.MethodPost {
			p.Operation = "CreateFunction"
			var payload struct {
				FunctionName string `json:"FunctionName"`
			}
			if json.Unmarshal(p.RawBody, &payload) == nil && payload.FunctionName != "" {
				p.ResourceARNs = []string{payload.FunctionName}
			}
		} else {
			p.Operation = "ListFunctions"
		}
	case strings.HasPrefix(path, "/2015-03-31/functions/"):
		rest := strings.TrimPrefix(path, "/2015-03-31/functions/")
		segs := strings.Split(rest, "/")
		fnName := segs[0]
		if unesc, err := url.PathUnescape(fnName); err == nil {
			fnName = unesc
		}
		if fnName != "" {
			p.ResourceARNs = []string{fnName}
		}
		sub := ""
		if len(segs) >= 2 {
			sub = segs[1]
		}
		switch {
		case sub == "invocations" && m == http.MethodPost:
			p.Operation = "Invoke"
			p.Action = "lambda:InvokeFunction"
			return
		case sub == "code" && m == http.MethodPut:
			p.Operation = "UpdateFunctionCode"
		case sub == "configuration" && m == http.MethodPut:
			p.Operation = "UpdateFunctionConfiguration"
		case sub == "configuration" && m == http.MethodGet:
			p.Operation = "GetFunctionConfiguration"
		case sub == "policy" && m == http.MethodPost:
			p.Operation = "AddPermission"
		case sub == "policy" && m == http.MethodGet:
			p.Operation = "GetPolicy"
		case sub == "policy" && m == http.MethodDelete:
			p.Operation = "RemovePermission"
		case sub == "versions" && m == http.MethodPost:
			p.Operation = "PublishVersion"
		case sub == "versions" && m == http.MethodGet:
			p.Operation = "ListVersionsByFunction"
		case sub == "aliases" && len(segs) == 2:
			switch m {
			case http.MethodPost:
				p.Operation = "CreateAlias"
			case http.MethodGet:
				p.Operation = "ListAliases"
			default:
				p.Operation = m
			}
		case sub == "aliases" && len(segs) >= 3:
			switch m {
			case http.MethodGet:
				p.Operation = "GetAlias"
			case http.MethodPut:
				p.Operation = "UpdateAlias"
			case http.MethodDelete:
				p.Operation = "DeleteAlias"
			default:
				p.Operation = m
			}
		case sub == "url":
			switch m {
			case http.MethodPost:
				p.Operation = "CreateFunctionUrlConfig"
			case http.MethodGet:
				p.Operation = "GetFunctionUrlConfig"
			case http.MethodPut:
				p.Operation = "UpdateFunctionUrlConfig"
			case http.MethodDelete:
				p.Operation = "DeleteFunctionUrlConfig"
			default:
				p.Operation = m
			}
		case sub == "urls" && m == http.MethodGet:
			p.Operation = "ListFunctionUrlConfigs"
		case sub == "concurrency":
			switch m {
			case http.MethodPut:
				p.Operation = "PutFunctionConcurrency"
			case http.MethodGet:
				p.Operation = "GetFunctionConcurrency"
			case http.MethodDelete:
				p.Operation = "DeleteFunctionConcurrency"
			default:
				p.Operation = m
			}
		case m == http.MethodGet:
			p.Operation = "GetFunction"
		case m == http.MethodDelete:
			p.Operation = "DeleteFunction"
		default:
			p.Operation = m
		}
	case strings.HasPrefix(path, "/2021-10-31/functions/"):
		rest := strings.TrimPrefix(path, "/2021-10-31/functions/")
		segs := strings.Split(rest, "/")
		fnName := segs[0]
		if unesc, err := url.PathUnescape(fnName); err == nil {
			fnName = unesc
		}
		if fnName != "" {
			p.ResourceARNs = []string{fnName}
		}
		sub := ""
		if len(segs) >= 2 {
			sub = segs[1]
		}
		switch {
		case sub == "url":
			switch m {
			case http.MethodPost:
				p.Operation = "CreateFunctionUrlConfig"
			case http.MethodGet:
				p.Operation = "GetFunctionUrlConfig"
			case http.MethodPut:
				p.Operation = "UpdateFunctionUrlConfig"
			case http.MethodDelete:
				p.Operation = "DeleteFunctionUrlConfig"
			default:
				p.Operation = m
			}
		case sub == "urls" && m == http.MethodGet:
			p.Operation = "ListFunctionUrlConfigs"
		default:
			p.Operation = m
		}
	case strings.HasPrefix(path, "/2019-09-25/functions/"):
		rest := strings.TrimPrefix(path, "/2019-09-25/functions/")
		segs := strings.Split(rest, "/")
		fnName := segs[0]
		if unesc, err := url.PathUnescape(fnName); err == nil {
			fnName = unesc
		}
		if fnName != "" {
			p.ResourceARNs = []string{fnName}
		}
		if len(segs) == 2 && segs[1] == "event-invoke-config" {
			switch m {
			case http.MethodPut:
				p.Operation = "PutFunctionEventInvokeConfig"
			case http.MethodPost:
				p.Operation = "UpdateFunctionEventInvokeConfig"
			case http.MethodGet:
				p.Operation = "GetFunctionEventInvokeConfig"
			case http.MethodDelete:
				p.Operation = "DeleteFunctionEventInvokeConfig"
			default:
				p.Operation = m
			}
		} else if len(segs) == 3 && segs[1] == "event-invoke-config" && segs[2] == "list" && m == http.MethodGet {
			p.Operation = "ListFunctionEventInvokeConfigs"
		} else {
			p.Operation = m
		}
	case strings.HasPrefix(path, "/2017-10-31/functions/"):
		rest := strings.TrimPrefix(path, "/2017-10-31/functions/")
		segs := strings.Split(rest, "/")
		fnName := segs[0]
		if unesc, err := url.PathUnescape(fnName); err == nil {
			fnName = unesc
		}
		if fnName != "" {
			p.ResourceARNs = []string{fnName}
		}
		if len(segs) >= 2 && segs[1] == "concurrency" {
			switch m {
			case http.MethodPut:
				p.Operation = "PutFunctionConcurrency"
			case http.MethodGet:
				p.Operation = "GetFunctionConcurrency"
			case http.MethodDelete:
				p.Operation = "DeleteFunctionConcurrency"
			default:
				p.Operation = m
			}
		} else {
			p.Operation = m
		}
	case path == "/2018-10-31/layers" || path == "/2018-10-31/layers/":
		p.Operation = "ListLayers"
		p.ResourceARNs = []string{"*"}
	case strings.HasPrefix(path, "/2018-10-31/layers/"):
		rest := strings.TrimPrefix(path, "/2018-10-31/layers/")
		segs := strings.Split(rest, "/")
		switch {
		case len(segs) == 2 && segs[1] == "versions":
			if m == http.MethodPost {
				p.Operation = "PublishLayerVersion"
			} else {
				p.Operation = "ListLayerVersions"
			}
		case len(segs) >= 3 && segs[1] == "versions":
			if m == http.MethodDelete {
				p.Operation = "DeleteLayerVersion"
			} else {
				p.Operation = "GetLayerVersion"
			}
		default:
			p.Operation = m
		}
		p.ResourceARNs = []string{"*"}
	case strings.HasPrefix(r.URL.EscapedPath(), "/2017-03-31/tags/"):
		rawARN := strings.TrimPrefix(r.URL.EscapedPath(), "/2017-03-31/tags/")
		if unesc, err := url.PathUnescape(rawARN); err == nil {
			rawARN = unesc
		}
		if rawARN != "" {
			p.ResourceARNs = []string{rawARN}
		}
		switch m {
		case http.MethodPost:
			p.Operation = "TagResource"
		case http.MethodDelete:
			p.Operation = "UntagResource"
		case http.MethodGet:
			p.Operation = "ListTags"
		default:
			p.Operation = m
		}
	default:
		p.Operation = m
	}
	p.Action = "lambda:" + p.Operation
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
}

func classifyAPIGateway(r *http.Request, p *ParsedRequest) {
	path := r.URL.Path
	m := r.Method
	segs := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/restapis":
		if m == http.MethodPost {
			p.Operation = "CreateRestApi"
		} else {
			p.Operation = "GetRestApis"
		}
	case path == "/apikeys" || path == "/apikeys/":
		if m == http.MethodPost {
			p.Operation = "CreateApiKey"
		} else {
			p.Operation = "GetApiKeys"
		}
	case strings.HasPrefix(path, "/apikeys/"):
		switch m {
		case http.MethodDelete:
			p.Operation = "DeleteApiKey"
		case http.MethodPatch:
			p.Operation = "UpdateApiKey"
		default:
			p.Operation = "GetApiKey"
		}
	case path == "/usageplans" || path == "/usageplans/":
		if m == http.MethodPost {
			p.Operation = "CreateUsagePlan"
		} else {
			p.Operation = "GetUsagePlans"
		}
	case strings.HasPrefix(path, "/usageplans/"):
		switch {
		case strings.Contains(path, "/keys") && m == http.MethodPost:
			p.Operation = "CreateUsagePlanKey"
		case strings.Contains(path, "/keys") && m == http.MethodDelete:
			p.Operation = "DeleteUsagePlanKey"
		case strings.Contains(path, "/keys"):
			p.Operation = "GetUsagePlanKeys"
		case m == http.MethodDelete:
			p.Operation = "DeleteUsagePlan"
		case m == http.MethodPatch:
			p.Operation = "UpdateUsagePlan"
		default:
			p.Operation = "GetUsagePlan"
		}
	case len(segs) == 2 && segs[0] == "restapis":
		if m == http.MethodDelete {
			p.Operation = "DeleteRestApi"
		} else if m == http.MethodPatch {
			p.Operation = "UpdateRestApi"
		} else {
			p.Operation = "GetRestApi"
		}
	case len(segs) >= 3 && segs[0] == "restapis" && segs[2] == "stages":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateStage"
		case http.MethodDelete:
			p.Operation = "DeleteStage"
		case http.MethodPatch:
			p.Operation = "UpdateStage"
		default:
			if len(segs) >= 4 {
				p.Operation = "GetStage"
			} else {
				p.Operation = "GetStages"
			}
		}
	case len(segs) >= 3 && segs[0] == "restapis" && segs[2] == "authorizers":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateAuthorizer"
		case http.MethodDelete:
			p.Operation = "DeleteAuthorizer"
		case http.MethodPatch:
			p.Operation = "UpdateAuthorizer"
		default:
			if len(segs) >= 4 {
				p.Operation = "GetAuthorizer"
			} else {
				p.Operation = "GetAuthorizers"
			}
		}
	case len(segs) >= 3 && segs[0] == "restapis" && segs[2] == "deployments":
		if m == http.MethodPost {
			p.Operation = "CreateDeployment"
		} else if m == http.MethodDelete {
			p.Operation = "DeleteDeployment"
		} else if len(segs) >= 4 {
			p.Operation = "GetDeployment"
		} else {
			p.Operation = "GetDeployments"
		}
	case len(segs) >= 8 && segs[0] == "restapis" && segs[2] == "resources" && segs[4] == "methods" && segs[6] == "integration" && segs[7] == "responses":
		switch m {
		case http.MethodPut:
			p.Operation = "PutIntegrationResponse"
		case http.MethodDelete:
			p.Operation = "DeleteIntegrationResponse"
		default:
			p.Operation = "GetIntegrationResponse"
		}
	case len(segs) >= 7 && segs[0] == "restapis" && segs[2] == "resources" && segs[4] == "methods" && segs[6] == "integration":
		switch m {
		case http.MethodPut:
			p.Operation = "PutIntegration"
		case http.MethodDelete:
			p.Operation = "DeleteIntegration"
		default:
			p.Operation = "GetIntegration"
		}
	case len(segs) >= 8 && segs[0] == "restapis" && segs[2] == "resources" && segs[4] == "methods" && segs[6] == "responses":
		switch m {
		case http.MethodPut:
			p.Operation = "PutMethodResponse"
		case http.MethodDelete:
			p.Operation = "DeleteMethodResponse"
		default:
			p.Operation = "GetMethodResponse"
		}
	case len(segs) == 6 && segs[0] == "restapis" && segs[2] == "resources" && segs[4] == "methods":
		switch m {
		case http.MethodPut:
			p.Operation = "PutMethod"
		case http.MethodPost:
			p.Operation = "TestInvokeMethod"
		case http.MethodDelete:
			p.Operation = "DeleteMethod"
		default:
			p.Operation = "GetMethod"
		}
	case len(segs) >= 3 && segs[0] == "restapis" && segs[2] == "resources":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateResource"
		case http.MethodDelete:
			p.Operation = "DeleteResource"
		default:
			p.Operation = "GetResources"
		}
	default:
		p.Operation = m
	}
	p.Action = "apigateway:" + p.Operation
	p.ResourceARNs = []string{"*"}
}

func classifyAPIGatewayV2(r *http.Request, p *ParsedRequest) {
	path := strings.TrimSuffix(r.URL.Path, "/")
	segs := strings.Split(strings.Trim(path, "/"), "/")
	m := r.Method
	switch {
	case path == "/v2/apis":
		if m == http.MethodPost {
			p.Operation = "CreateApi"
		} else {
			p.Operation = "GetApis"
		}
	case len(segs) == 3 && segs[0] == "v2" && segs[1] == "apis":
		switch m {
		case http.MethodDelete:
			p.Operation = "DeleteApi"
		case http.MethodPatch:
			p.Operation = "UpdateApi"
		default:
			p.Operation = "GetApi"
		}
	case len(segs) >= 4 && segs[0] == "v2" && segs[1] == "apis" && segs[3] == "routes":
		if len(segs) >= 6 && segs[5] == "routeresponses" {
			p.Operation = m
			break
		}
		switch m {
		case http.MethodPost:
			p.Operation = "CreateRoute"
		case http.MethodPatch:
			p.Operation = "UpdateRoute"
		case http.MethodDelete:
			p.Operation = "DeleteRoute"
		default:
			if len(segs) >= 5 {
				p.Operation = "GetRoute"
			} else {
				p.Operation = "GetRoutes"
			}
		}
	case len(segs) >= 4 && segs[0] == "v2" && segs[1] == "apis" && segs[3] == "integrations":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateIntegration"
		case http.MethodPatch:
			p.Operation = "UpdateIntegration"
		case http.MethodDelete:
			p.Operation = "DeleteIntegration"
		default:
			if len(segs) >= 5 {
				p.Operation = "GetIntegration"
			} else {
				p.Operation = "GetIntegrations"
			}
		}
	case len(segs) >= 4 && segs[0] == "v2" && segs[1] == "apis" && segs[3] == "stages":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateStage"
		case http.MethodPatch:
			p.Operation = "UpdateStage"
		case http.MethodDelete:
			p.Operation = "DeleteStage"
		default:
			if len(segs) >= 5 {
				p.Operation = "GetStage"
			} else {
				p.Operation = "GetStages"
			}
		}
	case len(segs) >= 4 && segs[0] == "v2" && segs[1] == "apis" && segs[3] == "authorizers":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateAuthorizer"
		case http.MethodPatch:
			p.Operation = "UpdateAuthorizer"
		case http.MethodDelete:
			p.Operation = "DeleteAuthorizer"
		default:
			if len(segs) >= 5 {
				p.Operation = "GetAuthorizer"
			} else {
				p.Operation = "GetAuthorizers"
			}
		}
	case len(segs) >= 4 && segs[0] == "v2" && segs[1] == "apis" && segs[3] == "deployments":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateDeployment"
		case http.MethodDelete:
			p.Operation = "DeleteDeployment"
		default:
			if len(segs) >= 5 {
				p.Operation = "GetDeployment"
			} else {
				p.Operation = "GetDeployments"
			}
		}
	default:
		p.Operation = m
	}
	p.Action = "apigateway:" + p.Operation
	p.ResourceARNs = []string{"*"}
}

func classifyCloudFront(r *http.Request, p *ParsedRequest) {
	path := r.URL.Path
	m := r.Method
	switch {
	case path == "/2020-05-31/origin-access-control" || path == "/2020-05-31/origin-access-control/":
		if m == http.MethodPost {
			p.Operation = "CreateOriginAccessControl"
		} else {
			p.Operation = "ListOriginAccessControls"
		}
	case strings.HasPrefix(path, "/2020-05-31/origin-access-control/"):
		switch m {
		case http.MethodDelete:
			p.Operation = "DeleteOriginAccessControl"
		case http.MethodPut:
			p.Operation = "UpdateOriginAccessControl"
		default:
			p.Operation = "GetOriginAccessControl"
		}
	case path == "/2020-05-31/distribution":
		if m == http.MethodPost {
			p.Operation = "CreateDistribution"
		} else {
			p.Operation = "ListDistributions"
		}
	case strings.HasPrefix(path, "/2020-05-31/distribution/"):
		switch {
		case strings.HasSuffix(path, "/config"):
			if m == http.MethodPut {
				p.Operation = "UpdateDistribution"
			} else {
				p.Operation = "GetDistributionConfig"
			}
		case strings.Contains(path, "/invalidation"):
			if m == http.MethodPost {
				p.Operation = "CreateInvalidation"
			} else if strings.HasSuffix(path, "/invalidation") || strings.HasSuffix(path, "/invalidation/") {
				p.Operation = "ListInvalidations"
			} else {
				p.Operation = "GetInvalidation"
			}
		case m == http.MethodDelete:
			p.Operation = "DeleteDistribution"
		default:
			p.Operation = "GetDistribution"
		}
	default:
		p.Operation = m
	}
	p.Action = "cloudfront:" + p.Operation
	p.ResourceARNs = []string{"*"}
}

func classifyEKS(r *http.Request, p *ParsedRequest) {
	// Split on EscapedPath BEFORE unescaping segments so %2F inside IAM/EKS policy ARNs
	// stays intact as a single path segment.
	escaped := strings.Trim(r.URL.EscapedPath(), "/")
	var segs []string
	if escaped != "" {
		rawSegs := strings.Split(escaped, "/")
		segs = make([]string, len(rawSegs))
		for i, s := range rawSegs {
			if unesc, err := url.PathUnescape(s); err == nil {
				segs[i] = unesc
			} else {
				segs[i] = s
			}
		}
	}
	m := r.Method
	switch {
	case len(segs) == 1 && segs[0] == "clusters":
		if m == http.MethodPost {
			p.Operation = "CreateCluster"
			var body struct {
				Name string `json:"name"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil && body.Name != "" {
				p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + body.Name}
			}
		} else {
			p.Operation = "ListClusters"
		}
	case len(segs) == 2 && segs[0] == "clusters":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		if m == http.MethodDelete {
			p.Operation = "DeleteCluster"
		} else {
			p.Operation = "DescribeCluster"
		}
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "node-groups":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		if m == http.MethodPost {
			p.Operation = "CreateNodegroup"
		} else {
			p.Operation = "ListNodegroups"
		}
	case len(segs) == 4 && segs[0] == "clusters" && segs[2] == "node-groups":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:nodegroup/" + segs[1] + "/" + segs[3]}
		if m == http.MethodDelete {
			p.Operation = "DeleteNodegroup"
		} else {
			p.Operation = "DescribeNodegroup"
		}
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "access-entries":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		if m == http.MethodPost {
			p.Operation = "CreateAccessEntry"
		} else {
			p.Operation = "ListAccessEntries"
		}
	case len(segs) == 4 && segs[0] == "clusters" && segs[2] == "access-entries":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:access-entry/" + segs[1] + "/" + segs[3]}
		if m == http.MethodDelete {
			p.Operation = "DeleteAccessEntry"
		} else {
			p.Operation = "DescribeAccessEntry"
		}
	case len(segs) == 5 && segs[0] == "clusters" && segs[2] == "access-entries" && segs[4] == "access-policies":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:access-entry/" + segs[1] + "/" + segs[3]}
		if m == http.MethodPost {
			p.Operation = "AssociateAccessPolicy"
		} else {
			p.Operation = "ListAssociatedAccessPolicies"
		}
	case len(segs) == 6 && segs[0] == "clusters" && segs[2] == "access-entries" && segs[4] == "access-policies":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:access-entry/" + segs[1] + "/" + segs[3]}
		if m == http.MethodDelete {
			p.Operation = "DisassociateAccessPolicy"
		} else {
			p.Operation = m
		}
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "updates" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		p.Operation = "UpdateClusterVersion"
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "update-config" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		p.Operation = "UpdateClusterConfig"
	case len(segs) == 5 && segs[0] == "clusters" && segs[2] == "node-groups" && segs[4] == "update-config" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:nodegroup/" + segs[1] + "/" + segs[3]}
		p.Operation = "UpdateNodegroupConfig"
	case len(segs) == 5 && segs[0] == "clusters" && segs[2] == "node-groups" && segs[4] == "update-version" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:nodegroup/" + segs[1] + "/" + segs[3]}
		p.Operation = "UpdateNodegroupVersion"
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "addons":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		switch m {
		case http.MethodPost:
			p.Operation = "CreateAddon"
		case http.MethodGet:
			p.Operation = "ListAddons"
		}
	case len(segs) == 4 && segs[0] == "clusters" && segs[2] == "addons":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:addon/" + segs[1] + "/" + segs[3] + "/*"}
		switch m {
		case http.MethodDelete:
			p.Operation = "DeleteAddon"
		case http.MethodGet:
			p.Operation = "DescribeAddon"
		}
	case len(segs) == 5 && segs[0] == "clusters" && segs[2] == "addons" && segs[4] == "update" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:addon/" + segs[1] + "/" + segs[3] + "/*"}
		p.Operation = "UpdateAddon"
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "fargate-profiles":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		if m == http.MethodPost {
			p.Operation = "CreateFargateProfile"
		} else {
			p.Operation = "ListFargateProfiles"
		}
	case len(segs) == 4 && segs[0] == "clusters" && segs[2] == "fargate-profiles":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:fargateprofile/" + segs[1] + "/" + segs[3] + "/*"}
		if m == http.MethodDelete {
			p.Operation = "DeleteFargateProfile"
		} else {
			p.Operation = "DescribeFargateProfile"
		}
	case len(segs) == 3 && segs[0] == "clusters" && segs[2] == "pod-identity-associations":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:cluster/" + segs[1]}
		if m == http.MethodPost {
			p.Operation = "CreatePodIdentityAssociation"
		} else {
			p.Operation = "ListPodIdentityAssociations"
		}
	case len(segs) == 4 && segs[0] == "clusters" && segs[2] == "pod-identity-associations":
		p.ResourceARNs = []string{"arn:aws:eks:" + p.Region + ":*:podidentityassociation/" + segs[1] + "/" + segs[3]}
		if m == http.MethodDelete {
			p.Operation = "DeletePodIdentityAssociation"
		} else {
			p.Operation = "DescribePodIdentityAssociation"
		}
	case len(segs) == 2 && segs[0] == "tags":
		if segs[1] != "" {
			p.ResourceARNs = []string{segs[1]}
		}
		switch m {
		case http.MethodPost:
			p.Operation = "TagResource"
		case http.MethodDelete:
			p.Operation = "UntagResource"
		case http.MethodGet:
			p.Operation = "ListTagsForResource"
		default:
			p.Operation = m
		}
	default:
		p.Operation = m
	}
	p.Action = "eks:" + p.Operation
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
}

func classifyScheduler(r *http.Request, p *ParsedRequest) {
	escaped := strings.Trim(r.URL.EscapedPath(), "/")
	var segs []string
	if escaped != "" {
		rawSegs := strings.Split(escaped, "/")
		segs = make([]string, len(rawSegs))
		for i, s := range rawSegs {
			if unesc, err := url.PathUnescape(s); err == nil {
				segs[i] = unesc
			} else {
				segs[i] = s
			}
		}
	}
	m := r.Method
	groupName := r.URL.Query().Get("groupName")
	if groupName == "" {
		groupName = "default"
	}
	switch {
	case len(segs) == 1 && segs[0] == "schedules" && m == http.MethodGet:
		p.Operation = "ListSchedules"
	case len(segs) == 2 && segs[0] == "schedules":
		p.ResourceARNs = []string{"arn:aws:scheduler:" + p.Region + ":*:schedule/" + groupName + "/" + segs[1]}
		switch m {
		case http.MethodPost:
			p.Operation = "CreateSchedule"
		case http.MethodPut:
			p.Operation = "UpdateSchedule"
		case http.MethodDelete:
			p.Operation = "DeleteSchedule"
		default:
			p.Operation = "GetSchedule"
		}
	case len(segs) == 1 && segs[0] == "schedule-groups" && m == http.MethodGet:
		p.Operation = "ListScheduleGroups"
	case len(segs) == 2 && segs[0] == "schedule-groups":
		p.ResourceARNs = []string{"arn:aws:scheduler:" + p.Region + ":*:schedule-group/" + segs[1]}
		switch m {
		case http.MethodPost:
			p.Operation = "CreateScheduleGroup"
		case http.MethodDelete:
			p.Operation = "DeleteScheduleGroup"
		default:
			p.Operation = "GetScheduleGroup"
		}
	case len(segs) == 2 && segs[0] == "tags":
		if segs[1] != "" {
			p.ResourceARNs = []string{segs[1]}
		}
		switch m {
		case http.MethodPost:
			p.Operation = "TagResource"
		case http.MethodDelete:
			p.Operation = "UntagResource"
		case http.MethodGet:
			p.Operation = "ListTagsForResource"
		default:
			p.Operation = m
		}
	default:
		p.Operation = m
	}
	p.Action = "scheduler:" + p.Operation
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
}

func classifyGuardDuty(r *http.Request, p *ParsedRequest) {
	path := strings.Trim(r.URL.EscapedPath(), "/")
	segs := []string{}
	if path != "" {
		raw := strings.Split(path, "/")
		for _, s := range raw {
			if u, err := url.PathUnescape(s); err == nil {
				segs = append(segs, u)
			} else {
				segs = append(segs, s)
			}
		}
	}
	m := r.Method
	switch {
	case len(segs) == 1 && segs[0] == "detector":
		switch m {
		case http.MethodPost:
			p.Operation = "CreateDetector"
		case http.MethodGet:
			p.Operation = "ListDetectors"
		}
	case len(segs) == 2 && segs[0] == "detector":
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		switch m {
		case http.MethodGet:
			p.Operation = "GetDetector"
		case http.MethodPost:
			p.Operation = "UpdateDetector"
		case http.MethodDelete:
			p.Operation = "DeleteDetector"
		}
	case len(segs) == 3 && segs[0] == "detector" && segs[2] == "findings" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		p.Operation = "ListFindings"
	case len(segs) == 3 && segs[0] == "detector" && segs[2] == "filter":
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		if m == http.MethodPost {
			p.Operation = "CreateFilter"
		} else if m == http.MethodGet {
			p.Operation = "ListFilters"
		}
	case len(segs) == 4 && segs[0] == "detector" && segs[2] == "filter":
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		switch m {
		case http.MethodGet:
			p.Operation = "GetFilter"
		case http.MethodPost:
			p.Operation = "UpdateFilter"
		case http.MethodDelete:
			p.Operation = "DeleteFilter"
		}
	case len(segs) == 3 && segs[0] == "detector" && segs[2] == "ipset":
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		if m == http.MethodPost {
			p.Operation = "CreateIPSet"
		} else if m == http.MethodGet {
			p.Operation = "ListIPSets"
		}
	case len(segs) == 4 && segs[0] == "detector" && segs[2] == "ipset":
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		switch m {
		case http.MethodGet:
			p.Operation = "GetIPSet"
		case http.MethodPost:
			p.Operation = "UpdateIPSet"
		case http.MethodDelete:
			p.Operation = "DeleteIPSet"
		}
	case len(segs) == 4 && segs[0] == "detector" && segs[2] == "findings" && m == http.MethodPost:
		p.ResourceARNs = []string{"arn:aws:guardduty:" + p.Region + ":*:detector/" + segs[1]}
		switch segs[3] {
		case "create":
			p.Operation = "CreateSampleFindings"
		case "get":
			p.Operation = "GetFindings"
		case "archive":
			p.Operation = "ArchiveFindings"
		case "unarchive":
			p.Operation = "UnarchiveFindings"
		}
	}
	if p.Operation == "" {
		p.Operation = m
	}
	p.Action = "guardduty:" + p.Operation
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
}

func classifyXRay(r *http.Request, p *ParsedRequest) {
	path := strings.TrimSuffix(r.URL.EscapedPath(), "/")
	if r.Method == http.MethodPost {
		switch path {
		case "/TraceSegments":
			p.Operation = "PutTraceSegments"
		case "/TraceSummaries":
			p.Operation = "GetTraceSummaries"
		case "/Traces":
			p.Operation = "BatchGetTraces"
		case "/ServiceGraph":
			p.Operation = "GetServiceGraph"
		case "/TelemetryRecords":
			p.Operation = "PutTelemetryRecords"
		case "/GetSamplingRules":
			p.Operation = "GetSamplingRules"
		case "/CreateSamplingRule":
			p.Operation = "CreateSamplingRule"
		case "/UpdateSamplingRule":
			p.Operation = "UpdateSamplingRule"
		case "/DeleteSamplingRule":
			p.Operation = "DeleteSamplingRule"
		case "/SamplingTargets":
			p.Operation = "GetSamplingTargets"
		case "/TimeSeriesServiceStatistics":
			p.Operation = "GetTimeSeriesServiceStatistics"
		case "/TraceGraph":
			p.Operation = "GetTraceGraph"
		case "/CreateGroup":
			p.Operation = "CreateGroup"
		case "/Groups":
			p.Operation = "GetGroups"
		case "/DeleteGroup":
			p.Operation = "DeleteGroup"
		}
	}
	if p.Operation == "" {
		p.Operation = r.Method
	}
	if p.Operation == "CreateGroup" || p.Operation == "DeleteGroup" {
		var body map[string]any
		if json.Unmarshal(p.RawBody, &body) == nil {
			if ga, ok := body["GroupARN"].(string); ok && ga != "" {
				p.ResourceARNs = []string{ga}
			} else if gn, ok := body["GroupName"].(string); ok && gn != "" {
				p.ResourceARNs = []string{"arn:aws:xray:" + p.Region + ":*:group/" + gn + "/*"}
			}
		}
	}
	p.Action = "xray:" + p.Operation
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
}

func extractJSONPayloadARNs(p *ParsedRequest, svc, region string, payload map[string]any) {
	if payload == nil {
		return
	}
	for _, key := range []string{"KeyId", "TargetKeyId", "ResourceArn", "StreamARN", "StreamArn"} {
		if v, ok := payload[key].(string); ok && v != "" {
			p.ResourceARNs = append(p.ResourceARNs, v)
		}
	}
	if svc == "states" {
		for _, key := range []string{"stateMachineArn", "executionArn"} {
			if v, ok := payload[key].(string); ok && v != "" {
				p.ResourceARNs = append(p.ResourceARNs, v)
			}
		}
	}
	if dn, ok := payload["DeliveryStreamName"].(string); ok && dn != "" && svc == "firehose" {
		p.ResourceARNs = append(p.ResourceARNs, "arn:aws:firehose:"+region+":*:deliverystream/"+dn)
	}
	if svc == "events" {
		busName, _ := payload["EventBusName"].(string)
		ruleName, _ := payload["Rule"].(string)
		if ruleName == "" && (p.Operation == "PutRule" || p.Operation == "DeleteRule" || p.Operation == "EnableRule" || p.Operation == "DisableRule" || p.Operation == "DescribeRule") {
			ruleName, _ = payload["Name"].(string)
		}
		switch p.Operation {
		case "CreateEventBus", "DeleteEventBus", "DescribeEventBus":
			if busName == "" {
				busName, _ = payload["Name"].(string)
			}
			if busName != "" {
				if strings.HasPrefix(busName, "arn:") {
					p.ResourceARNs = append(p.ResourceARNs, busName)
				} else {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:events:"+region+":*:event-bus/"+busName)
				}
			}
		case "PutEvents":
			if entries, ok := payload["Entries"].([]any); ok {
				seen := map[string]bool{}
				for _, e := range entries {
					if m, ok := e.(map[string]any); ok {
						bn, _ := m["EventBusName"].(string)
						if bn == "" {
							bn = "default"
						}
						arn := bn
						if !strings.HasPrefix(bn, "arn:") {
							arn = "arn:aws:events:" + region + ":*:event-bus/" + bn
						}
						if !seen[arn] {
							seen[arn] = true
							p.ResourceARNs = append(p.ResourceARNs, arn)
						}
					}
				}
			}
		default:
			if ruleName != "" {
				if busName != "" && busName != "default" && !strings.HasPrefix(busName, "arn:") {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:events:"+region+":*:rule/"+busName+"/"+ruleName)
				} else {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:events:"+region+":*:rule/"+ruleName)
				}
			} else if busName != "" {
				if strings.HasPrefix(busName, "arn:") {
					p.ResourceARNs = append(p.ResourceARNs, busName)
				} else {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:events:"+region+":*:event-bus/"+busName)
				}
			}
		}
	}
	if qURL, ok := payload["QueueUrl"].(string); ok && qURL != "" {
		qName := qURL[strings.LastIndex(qURL, "/")+1:]
		if qName != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:sqs:"+region+":*:"+qName)
		}
	}
	if svc == "dynamodb" || svc == "dynamodbstreams" {
		for _, key := range []string{"TableName", "SourceTableName", "TargetTableName"} {
			if tn, ok := payload[key].(string); ok && tn != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:dynamodb:"+region+":*:table/"+tn)
			}
		}
		for _, key := range []string{"TableArn", "ResourceArn"} {
			if arn, ok := payload[key].(string); ok && arn != "" {
				p.ResourceARNs = append(p.ResourceARNs, arn)
			}
		}
		if reqItems, ok := payload["RequestItems"].(map[string]any); ok {
			for tn := range reqItems {
				if tn != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:dynamodb:"+region+":*:table/"+tn)
				}
			}
		}
		if txItems, ok := payload["TransactItems"].([]any); ok {
			for _, raw := range txItems {
				item, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				for _, opKey := range []string{"Put", "Update", "Delete", "Get", "ConditionCheck"} {
					if sub, ok := item[opKey].(map[string]any); ok {
						if tn, ok := sub["TableName"].(string); ok && tn != "" {
							p.ResourceARNs = append(p.ResourceARNs, "arn:aws:dynamodb:"+region+":*:table/"+tn)
						}
					}
				}
			}
		}
	}
	if sn, ok := payload["StreamName"].(string); ok && sn != "" {
		p.ResourceARNs = append(p.ResourceARNs, "arn:aws:kinesis:"+region+":*:stream/"+sn)
	}
	if qn, ok := payload["QueueName"].(string); ok && qn != "" {
		p.ResourceARNs = append(p.ResourceARNs, "arn:aws:sqs:"+region+":*:"+qn)
	}
	if sec, ok := payload["SecretId"].(string); ok && sec != "" {
		if strings.HasPrefix(sec, "arn:") {
			p.ResourceARNs = append(p.ResourceARNs, sec)
		} else {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:secretsmanager:"+region+":*:secret:"+sec)
		}
	}
	if nm, ok := payload["Name"].(string); ok && nm != "" && svc == "ssm" {
		p.ResourceARNs = append(p.ResourceARNs, "arn:aws:ssm:"+region+":*:parameter/"+strings.TrimPrefix(nm, "/"))
	}
	if lg, ok := payload["logGroupName"].(string); ok && lg != "" && svc == "logs" {
		p.ResourceARNs = append(p.ResourceARNs, "arn:aws:logs:"+region+":*:log-group:"+lg)
	}
	if svc == "monitoring" {
		if an, ok := payload["AlarmName"].(string); ok && an != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:cloudwatch:"+region+":*:alarm:"+an)
		}
		if ans, ok := payload["AlarmNames"].([]any); ok {
			for _, raw := range ans {
				if an, ok := raw.(string); ok && an != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:cloudwatch:"+region+":*:alarm:"+an)
				}
			}
		}
		if dn, ok := payload["DashboardName"].(string); ok && dn != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:cloudwatch::*:dashboard/"+dn)
		}
		if dns, ok := payload["DashboardNames"].([]any); ok {
			for _, raw := range dns {
				if dn, ok := raw.(string); ok && dn != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:cloudwatch::*:dashboard/"+dn)
				}
			}
		}
	}
	if svc == "cloudtrail" {
		for _, key := range []string{"Name", "TrailName"} {
			if tn, ok := payload[key].(string); ok && tn != "" {
				if strings.HasPrefix(tn, "arn:") {
					p.ResourceARNs = append(p.ResourceARNs, tn)
				} else {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:cloudtrail:"+region+":*:trail/"+tn)
				}
			}
		}
	}
	if svc == "config" {
		if rn, ok := payload["ConfigRuleName"].(string); ok && rn != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:config:"+region+":*:config-rule/"+rn)
		}
		if cr, ok := payload["ConfigRule"].(map[string]any); ok {
			if rn, ok := cr["ConfigRuleName"].(string); ok && rn != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:config:"+region+":*:config-rule/"+rn)
			}
		}
		if crn, ok := payload["ConfigurationRecorderName"].(string); ok && crn != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:config:"+region+":*:configuration-recorder/"+crn)
		}
		if rec, ok := payload["ConfigurationRecorder"].(map[string]any); ok {
			if crn, ok := rec["name"].(string); ok && crn != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:config:"+region+":*:configuration-recorder/"+crn)
			}
		}
	}
	if svc == "acm" {
		if ca, ok := payload["CertificateArn"].(string); ok && ca != "" {
			p.ResourceARNs = append(p.ResourceARNs, ca)
		}
	}
	if svc == "wafv2" {
		for _, k := range []string{"ARN", "WebACLArn"} {
			if v, ok := payload[k].(string); ok && v != "" {
				p.ResourceARNs = append(p.ResourceARNs, v)
			}
		}
	}
	if svc == "ecr" {
		if rn, ok := payload["repositoryName"].(string); ok && rn != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:ecr:"+region+":*:repository/"+rn)
		}
		if ra, ok := payload["resourceArn"].(string); ok && ra != "" {
			p.ResourceARNs = append(p.ResourceARNs, ra)
		}
	}
	if svc == "ecs" {
		if cl, ok := payload["cluster"].(string); ok && cl != "" {
			if strings.HasPrefix(cl, "arn:") {
				p.ResourceARNs = append(p.ResourceARNs, cl)
			} else {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:ecs:"+region+":*:cluster/"+cl)
			}
		}
		if sv, ok := payload["service"].(string); ok && sv != "" {
			if strings.HasPrefix(sv, "arn:") {
				p.ResourceARNs = append(p.ResourceARNs, sv)
			} else if cl, ok := payload["cluster"].(string); ok && cl != "" && !strings.HasPrefix(cl, "arn:") {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:ecs:"+region+":*:service/"+cl+"/"+sv)
			}
		}
		if td, ok := payload["taskDefinition"].(string); ok && td != "" && strings.HasPrefix(td, "arn:") {
			p.ResourceARNs = append(p.ResourceARNs, td)
		}
		if tk, ok := payload["task"].(string); ok && tk != "" && strings.HasPrefix(tk, "arn:") {
			p.ResourceARNs = append(p.ResourceARNs, tk)
		}
		if tks, ok := payload["tasks"].([]any); ok {
			for _, raw := range tks {
				if tk, ok := raw.(string); ok && strings.HasPrefix(tk, "arn:") {
					p.ResourceARNs = append(p.ResourceARNs, tk)
				}
			}
		}
		if ra, ok := payload["resourceArn"].(string); ok && ra != "" {
			p.ResourceARNs = append(p.ResourceARNs, ra)
		}
	}
	if svc == "glue" {
		dbName, _ := payload["DatabaseName"].(string)
		if dbName != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:database/"+dbName)
			if tbl, ok := payload["TableName"].(string); ok && tbl != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:table/"+dbName+"/"+tbl)
			} else if tbl, ok := payload["Name"].(string); ok && tbl != "" && strings.Contains(p.Operation, "Table") {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:table/"+dbName+"/"+tbl)
			} else if ti, ok := payload["TableInput"].(map[string]any); ok {
				if tbl, ok := ti["Name"].(string); ok && tbl != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:table/"+dbName+"/"+tbl)
				}
			}
		}
		if di, ok := payload["DatabaseInput"].(map[string]any); ok {
			if nm, ok := di["Name"].(string); ok && nm != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:database/"+nm)
			}
		}
		switch p.Operation {
		case "GetDatabase", "DeleteDatabase", "UpdateDatabase":
			if nm, ok := payload["Name"].(string); ok && nm != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:database/"+nm)
			}
		case "CreateCrawler", "UpdateCrawler", "DeleteCrawler", "GetCrawler", "StartCrawler", "StopCrawler":
			if nm, ok := payload["Name"].(string); ok && nm != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:crawler/"+nm)
			}
		case "CreateJob", "UpdateJob", "DeleteJob", "GetJob", "StartJobRun", "GetJobRuns":
			nm, _ := payload["Name"].(string)
			if nm == "" {
				nm, _ = payload["JobName"].(string)
			}
			if nm != "" {
				p.ResourceARNs = append(p.ResourceARNs, "arn:aws:glue:"+region+":*:job/"+nm)
			}
		}
	}
	if svc == "athena" {
		wg, _ := payload["WorkGroup"].(string)
		if wg == "" && strings.Contains(p.Operation, "WorkGroup") {
			wg, _ = payload["Name"].(string)
		}
		if wg == "" && (p.Operation == "StartQueryExecution" || p.Operation == "CreateNamedQuery" || p.Operation == "ListNamedQueries" || p.Operation == "ListQueryExecutions") {
			wg = "primary"
		}
		if wg != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:athena:"+region+":*:workgroup/"+wg)
		}
	}
	if svc == "codecommit" {
		if rn, ok := payload["repositoryName"].(string); ok && rn != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:codecommit:"+region+":*:"+rn)
		}
		if rns, ok := payload["repositoryNames"].([]any); ok {
			for _, raw := range rns {
				if rn, ok := raw.(string); ok && rn != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:codecommit:"+region+":*:"+rn)
				}
			}
		}
	}
	if svc == "codebuild" {
		nm, _ := payload["name"].(string)
		if nm == "" {
			nm, _ = payload["projectName"].(string)
		}
		if nm != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:codebuild:"+region+":*:project/"+nm)
		}
		if p.Operation == "BatchGetProjects" {
			if names, ok := payload["names"].([]any); ok {
				for _, raw := range names {
					if n, ok := raw.(string); ok && n != "" {
						p.ResourceARNs = append(p.ResourceARNs, "arn:aws:codebuild:"+region+":*:project/"+n)
					}
				}
			}
		}
	}
	if svc == "codepipeline" {
		nm, _ := payload["name"].(string)
		if nm == "" {
			nm, _ = payload["pipelineName"].(string)
		}
		if nm == "" {
			if pl, ok := payload["pipeline"].(map[string]any); ok {
				nm, _ = pl["name"].(string)
			}
		}
		if nm != "" {
			p.ResourceARNs = append(p.ResourceARNs, "arn:aws:codepipeline:"+region+":*:"+nm)
		}
	}
}

func extractS3VirtualHostBucket(host string) (string, bool) {
	h := host
	if stripped, _, err := net.SplitHostPort(h); err == nil {
		h = stripped
	}
	h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), "."))
	idx := strings.LastIndex(h, ".s3.")
	if idx <= 0 {
		return "", false
	}
	bucket := h[:idx]
	rest := h[idx+len(".s3."):]
	if bucket == "" || rest == "" {
		return "", false
	}
	switch {
	case rest == "amazonaws.com", rest == "localhost":
		return bucket, true
	case strings.HasSuffix(rest, ".amazonaws.com"):
		reg := strings.TrimSuffix(rest, ".amazonaws.com")
		return bucket, reg != "" && !strings.Contains(reg, ".")
	case strings.HasSuffix(rest, ".localhost"):
		reg := strings.TrimSuffix(rest, ".localhost")
		return bucket, reg != "" && !strings.Contains(reg, ".")
	default:
		return "", false
	}
}

func parseS3DeleteObjectsARNs(bucket string, body []byte) ([]string, error) {
	var del struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	const maxKeys = 1000
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &del); err != nil {
			return nil, &classifyError{
				protocol: "rest-xml",
				status:   http.StatusBadRequest,
				code:     "MalformedXML",
				message:  "The XML you provided was not well-formed or did not validate against our published schema.",
			}
		}
		if len(del.Objects) > maxKeys {
			return nil, &classifyError{
				protocol: "rest-xml",
				status:   http.StatusBadRequest,
				code:     "MalformedXML",
				message:  "The XML you provided was not well-formed or did not validate against our published schema (more than 1000 objects).",
			}
		}
		arns := make([]string, 0, len(del.Objects))
		for _, obj := range del.Objects {
			if obj.Key == "" {
				continue
			}
			arns = append(arns, "arn:aws:s3:::"+bucket+"/"+obj.Key)
		}
		if len(arns) > 0 {
			return arns, nil
		}
	}
	return []string{"arn:aws:s3:::" + bucket + "/*"}, nil
}

func classifyS3(r *http.Request, p *ParsedRequest) error {
	escaped := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	q := r.URL.Query()
	var bucket, rawKey string
	var hasKey bool

	if vhBucket, ok := extractS3VirtualHostBucket(r.Host); ok {
		p.IsVirtualHosted = true
		bucket = vhBucket
		rawKey = escaped
		hasKey = rawKey != ""
	} else {
		if escaped == "" {
			p.Operation = "ListBuckets"
			p.Action = "s3:ListAllMyBuckets"
			p.ResourceARNs = []string{"*"}
			return nil
		}
		var rawBucket string
		rawBucket, rawKey, hasKey = strings.Cut(escaped, "/")
		var err error
		bucket, err = url.PathUnescape(rawBucket)
		if err != nil {
			bucket = rawBucket
		}
	}
	key, err := url.PathUnescape(rawKey)
	if err != nil {
		key = rawKey
	}
	p.Bucket = bucket
	p.ObjectKey = key

	if !hasKey || key == "" {
		if q.Has("delete") && r.Method == http.MethodPost {
			arns, err := parseS3DeleteObjectsARNs(bucket, p.RawBody)
			if err != nil {
				return err
			}
			p.Operation = "DeleteObjects"
			p.Action = "s3:DeleteObject"
			p.ResourceARNs = arns
			return nil
		}
		if q.Has("notification") {
			if r.Method == http.MethodPut {
				p.Operation, p.Action = "PutBucketNotificationConfiguration", "s3:PutBucketNotification"
			} else {
				p.Operation, p.Action = "GetBucketNotificationConfiguration", "s3:GetBucketNotification"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		}
		if _, ok := q["policy"]; ok {
			switch r.Method {
			case http.MethodPut:
				p.Operation = "PutBucketPolicy"
				p.Action = "s3:PutBucketPolicy"
			case http.MethodGet:
				p.Operation = "GetBucketPolicy"
				p.Action = "s3:GetBucketPolicy"
			case http.MethodDelete:
				p.Operation = "DeleteBucketPolicy"
				p.Action = "s3:DeleteBucketPolicy"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		}
		switch {
		case q.Has("location"):
			p.Operation, p.Action = "GetBucketLocation", "s3:GetBucketLocation"
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("versioning"):
			if r.Method == http.MethodPut {
				p.Operation, p.Action = "PutBucketVersioning", "s3:PutBucketVersioning"
			} else {
				p.Operation, p.Action = "GetBucketVersioning", "s3:GetBucketVersioning"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("versions"):
			p.Operation, p.Action = "ListObjectVersions", "s3:ListBucketVersions"
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("encryption"):
			switch r.Method {
			case http.MethodPut:
				p.Operation, p.Action = "PutBucketEncryption", "s3:PutEncryptionConfiguration"
			case http.MethodDelete:
				p.Operation, p.Action = "DeleteBucketEncryption", "s3:PutEncryptionConfiguration"
			default:
				p.Operation, p.Action = "GetBucketEncryption", "s3:GetEncryptionConfiguration"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("publicAccessBlock"):
			switch r.Method {
			case http.MethodPut:
				p.Operation, p.Action = "PutPublicAccessBlock", "s3:PutBucketPublicAccessBlock"
			case http.MethodDelete:
				p.Operation, p.Action = "DeletePublicAccessBlock", "s3:PutBucketPublicAccessBlock"
			default:
				p.Operation, p.Action = "GetPublicAccessBlock", "s3:GetBucketPublicAccessBlock"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("cors"):
			switch r.Method {
			case http.MethodPut:
				p.Operation, p.Action = "PutBucketCors", "s3:PutBucketCORS"
			case http.MethodDelete:
				p.Operation, p.Action = "DeleteBucketCors", "s3:PutBucketCORS"
			default:
				p.Operation, p.Action = "GetBucketCors", "s3:GetBucketCORS"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("lifecycle"):
			switch r.Method {
			case http.MethodPut:
				p.Operation, p.Action = "PutBucketLifecycleConfiguration", "s3:PutLifecycleConfiguration"
			case http.MethodDelete:
				p.Operation, p.Action = "DeleteBucketLifecycle", "s3:PutLifecycleConfiguration"
			default:
				p.Operation, p.Action = "GetBucketLifecycleConfiguration", "s3:GetLifecycleConfiguration"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		case q.Has("tagging"):
			switch r.Method {
			case http.MethodPut:
				p.Operation, p.Action = "PutBucketTagging", "s3:PutBucketTagging"
			case http.MethodDelete:
				p.Operation, p.Action = "DeleteBucketTagging", "s3:PutBucketTagging"
			default:
				p.Operation, p.Action = "GetBucketTagging", "s3:GetBucketTagging"
			}
			p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
			return nil
		}
		switch r.Method {
		case http.MethodPut:
			p.Operation = "CreateBucket"
			p.Action = "s3:CreateBucket"
		case http.MethodDelete:
			p.Operation = "DeleteBucket"
			p.Action = "s3:DeleteBucket"
		case http.MethodHead:
			p.Operation = "HeadBucket"
			p.Action = "s3:ListBucket"
		default:
			p.Operation = "ListObjectsV2"
			p.Action = "s3:ListBucket"
		}
		p.ResourceARNs = []string{"arn:aws:s3:::" + bucket}
		return nil
	}

	p.ResourceARNs = []string{"arn:aws:s3:::" + bucket + "/" + key}
	switch {
	case q.Has("tagging"):
		switch r.Method {
		case http.MethodPut:
			p.Operation, p.Action = "PutObjectTagging", "s3:PutObjectTagging"
		case http.MethodDelete:
			p.Operation, p.Action = "DeleteObjectTagging", "s3:DeleteObjectTagging"
		default:
			p.Operation, p.Action = "GetObjectTagging", "s3:GetObjectTagging"
		}
		return nil
	case q.Has("uploads") && r.Method == http.MethodPost:
		p.Operation, p.Action = "CreateMultipartUpload", "s3:PutObject"
		return nil
	case q.Has("uploadId"):
		switch r.Method {
		case http.MethodPut:
			p.Operation, p.Action = "UploadPart", "s3:PutObject"
		case http.MethodPost:
			p.Operation, p.Action = "CompleteMultipartUpload", "s3:PutObject"
		case http.MethodDelete:
			p.Operation, p.Action = "AbortMultipartUpload", "s3:AbortMultipartUpload"
		default:
			p.Operation, p.Action = "ListParts", "s3:ListMultipartUploadParts"
		}
		return nil
	}
	switch r.Method {
	case http.MethodPut:
		p.Operation = "PutObject"
		p.Action = "s3:PutObject"
	case http.MethodGet:
		p.Operation = "GetObject"
		p.Action = "s3:GetObject"
	case http.MethodHead:
		p.Operation = "HeadObject"
		p.Action = "s3:GetObject"
	case http.MethodDelete:
		p.Operation = "DeleteObject"
		p.Action = "s3:DeleteObject"
	default:
		p.Operation = r.Method
		p.Action = "s3:" + r.Method
	}
	return nil
}

// ExtractRoute53ChangeID extracts a Route 53 change ID strictly from an HTTP escaped path.
// It rejects percent-encoded slashes, embedded slashes, multiple change/ prefixes, and empty IDs.
func ExtractRoute53ChangeID(escapedPath string) (string, error) {
	if strings.Contains(strings.ToLower(escapedPath), "%2f") {
		return "", errors.New("encoded slash is not allowed in Route 53 change path")
	}
	path := strings.TrimSuffix(escapedPath, "/")
	var rest string
	switch {
	case strings.HasPrefix(path, "/2013-04-01/change/"):
		rest = strings.TrimPrefix(path, "/2013-04-01/change/")
	case strings.HasPrefix(path, "/change/"):
		rest = strings.TrimPrefix(path, "/change/")
	default:
		return "", errors.New("invalid Route 53 change path")
	}
	// Allow at most a single literal "change/" prefix.
	rest = strings.TrimPrefix(rest, "change/")
	if rest == "" || strings.Contains(rest, "/") {
		return "", errors.New("invalid Route 53 change ID")
	}
	id, err := url.PathUnescape(rest)
	if err != nil {
		return "", errors.New("invalid Route 53 change ID encoding")
	}
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "/") {
		return "", errors.New("invalid Route 53 change ID")
	}
	return id, nil
}

func classifyRoute53(r *http.Request, p *ParsedRequest) error {
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/2013-04-01")
	path = strings.TrimRight(path, "/")
	if path == "" {
		path = "/"
	}
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	m := r.Method

	switch segs[0] {
	case "hostedzone":
		if len(segs) == 1 {
			if m == http.MethodPost {
				p.Operation = "CreateHostedZone"
			} else {
				p.Operation = "ListHostedZones"
			}
			p.ResourceARNs = []string{"*"}
		} else {
			zid := segs[1]
			if unesc, err := url.PathUnescape(zid); err == nil {
				zid = unesc
			}
			// Cut at first slash identically to route53 handler so %2F cannot bypass IAM Deny.
			if idx := strings.IndexByte(zid, '/'); idx >= 0 {
				zid = zid[:idx]
			}
			p.ResourceARNs = []string{"arn:aws:route53:::hostedzone/" + zid}
			if len(segs) == 2 {
				switch m {
				case http.MethodGet:
					p.Operation = "GetHostedZone"
				case http.MethodDelete:
					p.Operation = "DeleteHostedZone"
				default:
					p.Operation = m
				}
			} else {
				switch segs[2] {
				case "rrset":
					if m == http.MethodPost {
						p.Operation = "ChangeResourceRecordSets"
					} else {
						p.Operation = "ListResourceRecordSets"
					}
				case "associatevpc":
					p.Operation = "AssociateVPCWithHostedZone"
				case "disassociatevpc":
					p.Operation = "DisassociateVPCFromHostedZone"
				default:
					p.Operation = m
				}
			}
		}
	case "healthcheck":
		if len(segs) == 1 {
			if m == http.MethodPost {
				p.Operation = "CreateHealthCheck"
			} else {
				p.Operation = "ListHealthChecks"
			}
			p.ResourceARNs = []string{"*"}
		} else {
			hcid := segs[1]
			if unesc, err := url.PathUnescape(hcid); err == nil {
				hcid = unesc
			}
			if idx := strings.IndexByte(hcid, '/'); idx >= 0 {
				hcid = hcid[:idx]
			}
			p.ResourceARNs = []string{"arn:aws:route53:::healthcheck/" + hcid}
			if len(segs) >= 3 && segs[2] == "status" && m == http.MethodGet {
				p.Operation = "GetHealthCheckStatus"
			} else {
				switch m {
				case http.MethodGet:
					p.Operation = "GetHealthCheck"
				case http.MethodPost, http.MethodPatch:
					p.Operation = "UpdateHealthCheck"
				case http.MethodDelete:
					p.Operation = "DeleteHealthCheck"
				default:
					p.Operation = m
				}
			}
		}
	case "change":
		if m == http.MethodGet {
			raw := strings.TrimPrefix(r.URL.EscapedPath(), "/2013-04-01")
			if raw == "/change" || strings.HasPrefix(raw, "/change/") {
				cid, err := ExtractRoute53ChangeID(r.URL.EscapedPath())
				if err != nil {
					return &classifyError{
						protocol: "rest-xml",
						status:   http.StatusBadRequest,
						code:     "InvalidInput",
						message:  err.Error(),
					}
				}
				p.Operation = "GetChange"
				p.ResourceARNs = []string{"arn:aws:route53:::change/" + cid}
			} else {
				p.Operation = m
				p.ResourceARNs = []string{"*"}
			}
		} else {
			p.Operation = m
			p.ResourceARNs = []string{"*"}
		}
	default:
		p.Operation = m
		p.ResourceARNs = []string{"*"}
	}
	p.Action = "route53:" + p.Operation
	return nil
}

func safeUnescapeSegment(seg string) string {
	if unesc, err := url.PathUnescape(seg); err == nil {
		seg = unesc
	}
	// Cut at first slash so %2F cannot bypass IAM Deny rules matching single path segments.
	if idx := strings.IndexByte(seg, '/'); idx >= 0 {
		seg = seg[:idx]
	}
	return seg
}

func rejectEncodedSlash(seg string) (string, error) {
	if strings.Contains(strings.ToLower(seg), "%2f") {
		return "", errors.New("invalid percent-encoded slash in resource path")
	}
	if unesc, err := url.PathUnescape(seg); err == nil {
		seg = unesc
	}
	if strings.Contains(seg, "/") {
		return "", errors.New("invalid slash in resource identifier")
	}
	return seg, nil
}

func classifyOpenSearch(r *http.Request, p *ParsedRequest) error {
	path := strings.TrimRight(r.URL.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	m := r.Method
	reg := p.Region
	switch {
	case path == "/2021-01-01/domain" && m == http.MethodGet:
		p.Operation = "ListDomainNames"
		p.ResourceARNs = []string{"*"}
	case path == "/2021-01-01/opensearch/domain" && m == http.MethodPost:
		p.Operation = "CreateDomain"
		var body struct {
			DomainName string `json:"DomainName"`
		}
		if json.Unmarshal(p.RawBody, &body) == nil && body.DomainName != "" {
			p.ResourceARNs = []string{"arn:aws:es:" + reg + ":*:domain/" + body.DomainName}
		} else {
			p.ResourceARNs = []string{"*"}
		}
	case path == "/2021-01-01/opensearch/domain-info" && m == http.MethodPost:
		p.Operation = "DescribeDomains"
		var body struct {
			DomainNames []string `json:"DomainNames"`
		}
		if json.Unmarshal(p.RawBody, &body) == nil && len(body.DomainNames) > 0 {
			for _, dn := range body.DomainNames {
				if dn != "" {
					p.ResourceARNs = append(p.ResourceARNs, "arn:aws:es:"+reg+":*:domain/"+dn)
				}
			}
		}
		if len(p.ResourceARNs) == 0 {
			p.ResourceARNs = []string{"*"}
		}
	case strings.HasPrefix(path, "/2021-01-01/opensearch/domain/"):
		rest := strings.TrimPrefix(path, "/2021-01-01/opensearch/domain/")
		segs := strings.Split(rest, "/")
		dn, err := rejectEncodedSlash(segs[0])
		if err != nil {
			return err
		}
		if dn != "" {
			p.ResourceARNs = []string{"arn:aws:es:" + reg + ":*:domain/" + dn}
		} else {
			p.ResourceARNs = []string{"*"}
		}
		if len(segs) == 1 {
			switch m {
			case http.MethodGet:
				p.Operation = "DescribeDomain"
			case http.MethodDelete:
				p.Operation = "DeleteDomain"
			default:
				p.Operation = m
			}
		} else {
			switch segs[1] {
			case "config":
				if m == http.MethodGet {
					p.Operation = "DescribeDomainConfig"
				} else if m == http.MethodPost {
					p.Operation = "UpdateDomainConfig"
				} else {
					p.Operation = m
				}
			case "progress":
				p.Operation = "DescribeDomainChangeProgress"
			default:
				p.Operation = m
			}
		}
	case path == "/2021-01-01/tags":
		if m == http.MethodGet {
			p.Operation = "ListTags"
			if arn := strings.TrimSpace(r.URL.Query().Get("arn")); strings.HasPrefix(arn, "arn:") {
				p.ResourceARNs = []string{arn}
			}
		} else if m == http.MethodPost {
			p.Operation = "AddTags"
			var body struct {
				ARN string `json:"ARN"`
			}
			if json.Unmarshal(p.RawBody, &body) == nil && strings.HasPrefix(body.ARN, "arn:") {
				p.ResourceARNs = []string{body.ARN}
			}
		} else {
			p.Operation = m
		}
		if len(p.ResourceARNs) == 0 {
			p.ResourceARNs = []string{"*"}
		}
	case path == "/2021-01-01/tags-removal" && m == http.MethodPost:
		p.Operation = "RemoveTags"
		var body struct {
			ARN string `json:"ARN"`
		}
		if json.Unmarshal(p.RawBody, &body) == nil && strings.HasPrefix(body.ARN, "arn:") {
			p.ResourceARNs = []string{body.ARN}
		} else {
			p.ResourceARNs = []string{"*"}
		}
	default:
		p.Operation = m
		p.ResourceARNs = []string{"*"}
	}
	p.Action = "es:" + p.Operation
	return nil
}

func classifyBackup(r *http.Request, p *ParsedRequest) error {
	path := strings.TrimRight(r.URL.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	m := r.Method
	reg := p.Region
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	switch {
	case segs[0] == "backup-vaults":
		if len(segs) == 1 {
			if m == http.MethodGet {
				p.Operation = "ListBackupVaults"
			} else {
				p.Operation = m
			}
			p.ResourceARNs = []string{"*"}
		} else {
			vault, err := rejectEncodedSlash(segs[1])
			if err != nil {
				return err
			}
			if vault != "" {
				p.ResourceARNs = []string{"arn:aws:backup:" + reg + ":*:backup-vault:" + vault}
			} else {
				p.ResourceARNs = []string{"*"}
			}
			if len(segs) == 2 {
				switch m {
				case http.MethodPut:
					p.Operation = "CreateBackupVault"
				case http.MethodGet:
					p.Operation = "DescribeBackupVault"
				case http.MethodDelete:
					p.Operation = "DeleteBackupVault"
				default:
					p.Operation = m
				}
			} else if segs[2] == "recovery-points" {
				if len(segs) == 3 {
					p.Operation = "ListRecoveryPointsByBackupVault"
				} else {
					if m == http.MethodDelete {
						p.Operation = "DeleteRecoveryPoint"
					} else {
						p.Operation = "DescribeRecoveryPoint"
					}
				}
			} else if segs[2] == "access-policy" {
				switch m {
				case http.MethodPut:
					p.Operation = "PutBackupVaultAccessPolicy"
				case http.MethodGet:
					p.Operation = "GetBackupVaultAccessPolicy"
				case http.MethodDelete:
					p.Operation = "DeleteBackupVaultAccessPolicy"
				default:
					p.Operation = m
				}
			} else {
				p.Operation = m
			}
		}
	case len(segs) >= 2 && segs[0] == "backup" && segs[1] == "plans":
		if len(segs) == 2 {
			switch m {
			case http.MethodGet:
				p.Operation = "ListBackupPlans"
			case http.MethodPut:
				p.Operation = "CreateBackupPlan"
			default:
				p.Operation = m
			}
			p.ResourceARNs = []string{"*"}
		} else {
			planID, err := rejectEncodedSlash(segs[2])
			if err != nil {
				return err
			}
			if planID != "" {
				p.ResourceARNs = []string{"arn:aws:backup:" + reg + ":*:backup-plan:" + planID}
			} else {
				p.ResourceARNs = []string{"*"}
			}
			if len(segs) == 3 {
				switch m {
				case http.MethodGet:
					p.Operation = "GetBackupPlan"
				case http.MethodPost:
					p.Operation = "UpdateBackupPlan"
				case http.MethodDelete:
					p.Operation = "DeleteBackupPlan"
				default:
					p.Operation = m
				}
			} else if segs[3] == "selections" {
				if len(segs) == 4 {
					switch m {
					case http.MethodGet:
						p.Operation = "ListBackupSelections"
					case http.MethodPut:
						p.Operation = "CreateBackupSelection"
					default:
						p.Operation = m
					}
				} else {
					switch m {
					case http.MethodGet:
						p.Operation = "GetBackupSelection"
					case http.MethodDelete:
						p.Operation = "DeleteBackupSelection"
					default:
						p.Operation = m
					}
				}
			} else {
				p.Operation = m
			}
		}
	case segs[0] == "backup-jobs":
		if len(segs) == 1 {
			switch m {
			case http.MethodGet:
				p.Operation = "ListBackupJobs"
			case http.MethodPut:
				p.Operation = "StartBackupJob"
			default:
				p.Operation = m
			}
		} else {
			switch m {
			case http.MethodGet:
				p.Operation = "DescribeBackupJob"
			case http.MethodPost:
				p.Operation = "StopBackupJob"
			default:
				p.Operation = m
			}
		}
		p.ResourceARNs = []string{"*"}
	case segs[0] == "restore-jobs":
		if len(segs) == 1 {
			switch m {
			case http.MethodGet:
				p.Operation = "ListRestoreJobs"
			case http.MethodPut:
				p.Operation = "StartRestoreJob"
			default:
				p.Operation = m
			}
		} else {
			p.Operation = "DescribeRestoreJob"
		}
		p.ResourceARNs = []string{"*"}
	case (segs[0] == "tags" || segs[0] == "untag") && len(segs) >= 2:
		if segs[0] == "untag" {
			p.Operation = "UntagResource"
		} else if m == http.MethodGet {
			p.Operation = "ListTags"
		} else if m == http.MethodPost {
			p.Operation = "TagResource"
		} else {
			p.Operation = m
		}
		rawARN := strings.Join(segs[1:], "/")
		if unesc, err := url.PathUnescape(rawARN); err == nil {
			rawARN = unesc
		}
		if strings.HasPrefix(rawARN, "arn:") && !strings.Contains(rawARN, "..") {
			p.ResourceARNs = []string{rawARN}
		} else {
			p.ResourceARNs = []string{"*"}
		}
	default:
		p.Operation = m
		p.ResourceARNs = []string{"*"}
	}
	p.Action = "backup:" + p.Operation
	return nil
}

func classifyEFS(r *http.Request, p *ParsedRequest) error {
	path := strings.TrimRight(r.URL.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	m := r.Method
	reg := p.Region
	// Strip known EFS API version prefix.
	rest := strings.TrimPrefix(path, "/2015-02-01")
	if rest == path {
		rest = strings.TrimPrefix(path, "/2019-07-01")
	}
	segs := strings.Split(strings.TrimPrefix(rest, "/"), "/")
	switch segs[0] {
	case "file-systems":
		if len(segs) == 1 {
			if m == http.MethodPost {
				p.Operation = "CreateFileSystem"
				p.ResourceARNs = []string{"*"}
			} else {
				p.Operation = "DescribeFileSystems"
				if fsID := strings.TrimSpace(r.URL.Query().Get("FileSystemId")); fsID != "" {
					p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + fsID}
				} else {
					p.ResourceARNs = []string{"*"}
				}
			}
		} else {
			fsID, err := rejectEncodedSlash(segs[1])
			if err != nil {
				return err
			}
			if fsID != "" {
				p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + fsID}
			} else {
				p.ResourceARNs = []string{"*"}
			}
			if len(segs) == 2 {
				switch m {
				case http.MethodDelete:
					p.Operation = "DeleteFileSystem"
				case http.MethodPut:
					p.Operation = "UpdateFileSystem"
				default:
					p.Operation = m
				}
			} else {
				switch segs[2] {
				case "lifecycle-configuration":
					if m == http.MethodPut {
						p.Operation = "PutLifecycleConfiguration"
					} else {
						p.Operation = "DescribeLifecycleConfiguration"
					}
				case "backup-policy":
					if m == http.MethodPut {
						p.Operation = "PutBackupPolicy"
					} else {
						p.Operation = "DescribeBackupPolicy"
					}
				case "policy":
					switch m {
					case http.MethodPut:
						p.Operation = "PutFileSystemPolicy"
					case http.MethodDelete:
						p.Operation = "DeleteFileSystemPolicy"
					default:
						p.Operation = "DescribeFileSystemPolicy"
					}
				default:
					p.Operation = m
				}
			}
		}
	case "mount-targets":
		if len(segs) == 1 {
			if m == http.MethodPost {
				p.Operation = "CreateMountTarget"
				var body struct {
					FileSystemId string `json:"FileSystemId"`
				}
				if json.Unmarshal(p.RawBody, &body) == nil && body.FileSystemId != "" {
					p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + body.FileSystemId}
				} else {
					p.ResourceARNs = []string{"*"}
				}
			} else {
				p.Operation = "DescribeMountTargets"
				if fsID := strings.TrimSpace(r.URL.Query().Get("FileSystemId")); fsID != "" {
					p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + fsID}
				} else {
					p.ResourceARNs = []string{"*"}
				}
			}
		} else {
			if _, err := rejectEncodedSlash(segs[1]); err != nil {
				return err
			}
			p.ResourceARNs = []string{"*"}
			if len(segs) == 2 {
				if m == http.MethodDelete {
					p.Operation = "DeleteMountTarget"
				} else {
					p.Operation = m
				}
			} else if segs[2] == "security-groups" {
				if m == http.MethodPut {
					p.Operation = "ModifyMountTargetSecurityGroups"
				} else {
					p.Operation = "DescribeMountTargetSecurityGroups"
				}
			} else {
				p.Operation = m
			}
		}
	case "access-points":
		if len(segs) == 1 {
			if m == http.MethodPost {
				p.Operation = "CreateAccessPoint"
				var body struct {
					FileSystemId string `json:"FileSystemId"`
				}
				if json.Unmarshal(p.RawBody, &body) == nil && body.FileSystemId != "" {
					p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + body.FileSystemId}
				} else {
					p.ResourceARNs = []string{"*"}
				}
			} else {
				p.Operation = "DescribeAccessPoints"
				if fsID := strings.TrimSpace(r.URL.Query().Get("FileSystemId")); fsID != "" {
					p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + fsID}
				} else if apID := strings.TrimSpace(r.URL.Query().Get("AccessPointId")); apID != "" {
					p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:access-point/" + apID}
				} else {
					p.ResourceARNs = []string{"*"}
				}
			}
		} else {
			apID, err := rejectEncodedSlash(segs[1])
			if err != nil {
				return err
			}
			if apID != "" {
				p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:access-point/" + apID}
			} else {
				p.ResourceARNs = []string{"*"}
			}
			if m == http.MethodDelete {
				p.Operation = "DeleteAccessPoint"
			} else {
				p.Operation = m
			}
		}
	case "resource-tags":
		switch m {
		case http.MethodGet:
			p.Operation = "ListTagsForResource"
		case http.MethodPost:
			p.Operation = "TagResource"
		case http.MethodDelete:
			p.Operation = "UntagResource"
		default:
			p.Operation = m
		}
		if len(segs) >= 2 {
			resID, err := rejectEncodedSlash(segs[1])
			if err != nil {
				return err
			}
			switch {
			case strings.HasPrefix(resID, "fs-"):
				p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:file-system/" + resID}
			case strings.HasPrefix(resID, "fsap-"):
				p.ResourceARNs = []string{"arn:aws:elasticfilesystem:" + reg + ":*:access-point/" + resID}
			default:
				p.ResourceARNs = []string{"*"}
			}
		} else {
			p.ResourceARNs = []string{"*"}
		}
	default:
		p.Operation = m
		p.ResourceARNs = []string{"*"}
	}
	p.Action = "elasticfilesystem:" + p.Operation
	return nil
}
