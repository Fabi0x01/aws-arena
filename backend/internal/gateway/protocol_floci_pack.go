package gateway

import (
	"encoding/json"
	"net/http"
	"strings"
)

// classifyFlociPackREST classifies REST-JSON services added in the Floci Packages 1–3 expansion:
// bedrock / bedrock-runtime, iot, iotdata / iot-data, codeartifact, lakeformation, s3vectors,
// s3tables, and rds-data.
// MUST be called after the Query/XML and X-Amz-Target branches and after classifyM20REST.
func classifyFlociPackREST(svc string, r *http.Request, p *ParsedRequest) bool {
	path := strings.TrimSuffix(r.URL.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	m := r.Method
	var op string

	switch svc {
	case "bedrock", "bedrock-runtime":
		op = classifyBedrockOp(m, path)
	case "iot":
		op = classifyIoTOp(m, path)
	case "iotdata", "iot-data":
		op = classifyIoTDataOp(m, path)
	case "codeartifact":
		op = classifyCodeArtifactOp(m, path)
	case "lakeformation":
		op = classifyLakeFormationOp(m, path)
	case "s3vectors":
		op = classifyS3VectorsOp(m, path)
	case "s3tables":
		op = classifyS3TablesOp(m, path)
	case "rds-data":
		op = classifyRDSDataOp(m, path)
	case "account":
		op = classifyAccountOp(m, path)
	default:
		return false
	}

	if op == "" {
		return false
	}
	p.Protocol = "rest-json"
	p.Operation = op
	prefix := iamActionPrefix(svc)
	if svc == "iotdata" || svc == "iot-data" {
		prefix = "iot"
	} else if svc == "bedrock-runtime" {
		prefix = "bedrock"
	}
	p.Action = prefix + ":" + op
	if len(p.ResourceARNs) == 0 {
		if svc == "s3vectors" || svc == "s3tables" {
			if arns := extractS3ExtARNs(svc, p.Region, path, p.RawBody); len(arns) > 0 {
				p.ResourceARNs = arns
			}
		}
	}
	if len(p.ResourceARNs) == 0 {
		p.ResourceARNs = []string{"*"}
	}
	return true
}

func classifyAccountOp(m, path string) string {
	if m != http.MethodPost {
		return ""
	}
	switch path {
	case "/getContactInformation":
		return "GetContactInformation"
	case "/putContactInformation":
		return "PutContactInformation"
	case "/getAlternateContact":
		return "GetAlternateContact"
	case "/putAlternateContact":
		return "PutAlternateContact"
	case "/deleteAlternateContact":
		return "DeleteAlternateContact"
	case "/listRegions":
		return "ListRegions"
	case "/enableRegion":
		return "EnableRegion"
	case "/disableRegion":
		return "DisableRegion"
	case "/getRegionOptStatus":
		return "GetRegionOptStatus"
	case "/getAccountInformation":
		return "GetAccountInformation"
	case "/putAccountName":
		return "PutAccountName"
	default:
		return ""
	}
}

func extractS3ExtARNs(svc, reg, path string, body []byte) []string {
	var out []string
	if svc == "s3tables" {
		for _, pfx := range []string{"/buckets/", "/namespaces/", "/tables/"} {
			if strings.HasPrefix(path, pfx) {
				rest := strings.TrimPrefix(path, pfx)
				first := strings.SplitN(rest, "/", 2)[0]
				if first != "" {
					if strings.Contains(first, "%3A") || strings.Contains(first, "arn:") {
						first = strings.ReplaceAll(strings.ReplaceAll(first, "%3A", ":"), "%2F", "/")
						out = append(out, first)
					} else {
						out = append(out, "arn:aws:s3tables:"+reg+":*:bucket/"+first)
					}
					return out
				}
			}
		}
	}
	if len(body) > 0 && body[0] == '{' {
		var m map[string]any
		if json.Unmarshal(body, &m) == nil {
			if arn, _ := m["tableBucketARN"].(string); arn != "" {
				out = append(out, arn)
			}
			if arn, _ := m["vectorBucketArn"].(string); arn != "" {
				out = append(out, arn)
			}
			if bn, _ := m["vectorBucketName"].(string); bn != "" {
				if idx, _ := m["indexName"].(string); idx != "" {
					out = append(out, "arn:aws:s3vectors:"+reg+":*:bucket/"+bn+"/index/"+idx)
				} else {
					out = append(out, "arn:aws:s3vectors:"+reg+":*:bucket/"+bn)
				}
			}
			if bn, _ := m["name"].(string); bn != "" && svc == "s3tables" {
				out = append(out, "arn:aws:s3tables:"+reg+":*:bucket/"+bn)
			}
		}
	}
	return out
}

func classifyBedrockOp(m, path string) string {
	switch {
	case path == "/foundation-models" && m == http.MethodGet:
		return "ListFoundationModels"
	case strings.HasPrefix(path, "/foundation-models/") && m == http.MethodGet:
		return "GetFoundationModel"
	case path == "/guardrails":
		if m == http.MethodGet {
			return "ListGuardrails"
		}
		if m == http.MethodPost {
			return "CreateGuardrail"
		}
	case strings.HasPrefix(path, "/guardrail/") && m == http.MethodPost:
		rest := strings.TrimPrefix(path, "/guardrail/")
		parts := strings.Split(rest, "/")
		if len(parts) == 4 && parts[1] == "version" && parts[3] == "apply" {
			return "ApplyGuardrail"
		}
	case strings.HasPrefix(path, "/guardrails/"):
		rest := strings.TrimPrefix(path, "/guardrails/")
		if !strings.Contains(rest, "/") {
			switch m {
			case http.MethodGet:
				return "GetGuardrail"
			case http.MethodPut:
				return "UpdateGuardrail"
			case http.MethodDelete:
				return "DeleteGuardrail"
			case http.MethodPost:
				return "CreateGuardrailVersion"
			}
		}
	case path == "/inference-profiles" && m == http.MethodGet:
		return "ListInferenceProfiles"
	case strings.HasPrefix(path, "/inference-profiles/") && m == http.MethodGet:
		return "GetInferenceProfile"
	case path == "/logging/modelinvocations":
		switch m {
		case http.MethodGet:
			return "GetModelInvocationLoggingConfiguration"
		case http.MethodPut:
			return "PutModelInvocationLoggingConfiguration"
		case http.MethodDelete:
			return "DeleteModelInvocationLoggingConfiguration"
		}
	case strings.HasPrefix(path, "/model/") && m == http.MethodPost:
		rest := strings.TrimPrefix(path, "/model/")
		idx := strings.LastIndexByte(rest, '/')
		if idx > 0 {
			switch rest[idx+1:] {
			case "converse":
				return "Converse"
			case "converse-stream":
				return "ConverseStream"
			case "invoke":
				return "InvokeModel"
			case "invoke-with-response-stream":
				return "InvokeModelWithResponseStream"
			case "count-tokens":
				return "CountTokens"
			}
		}
	case path == "/tagResource" && m == http.MethodPost:
		return "TagResource"
	case path == "/untagResource" && m == http.MethodPost:
		return "UntagResource"
	case path == "/listTagsForResource" && m == http.MethodPost:
		return "ListTagsForResource"
	}
	return ""
}

func classifyIoTOp(m, path string) string {
	switch {
	case path == "/things" && m == http.MethodGet:
		return "ListThings"
	case strings.HasPrefix(path, "/things/"):
		rest := strings.TrimPrefix(path, "/things/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 && parts[0] != "" {
			switch m {
			case http.MethodPost:
				return "CreateThing"
			case http.MethodGet:
				return "DescribeThing"
			case http.MethodPatch:
				return "UpdateThing"
			case http.MethodDelete:
				return "DeleteThing"
			}
		}
		if len(parts) == 2 && parts[1] == "principals" {
			switch m {
			case http.MethodGet:
				return "ListThingPrincipals"
			case http.MethodPut:
				return "AttachThingPrincipal"
			case http.MethodDelete:
				return "DetachThingPrincipal"
			}
		}
	case path == "/keys-and-certificate" && m == http.MethodPost:
		return "CreateKeysAndCertificate"
	case path == "/certificates" && m == http.MethodGet:
		return "ListCertificates"
	case strings.HasPrefix(path, "/certificates/"):
		rest := strings.TrimPrefix(path, "/certificates/")
		if !strings.Contains(rest, "/") && rest != "" {
			switch m {
			case http.MethodGet:
				return "DescribeCertificate"
			case http.MethodPut:
				return "UpdateCertificate"
			case http.MethodDelete:
				return "DeleteCertificate"
			}
		}
	case path == "/policies" && m == http.MethodGet:
		return "ListPolicies"
	case strings.HasPrefix(path, "/policies/"):
		rest := strings.TrimPrefix(path, "/policies/")
		if !strings.Contains(rest, "/") && rest != "" {
			switch m {
			case http.MethodPost:
				return "CreatePolicy"
			case http.MethodGet:
				return "GetPolicy"
			case http.MethodDelete:
				return "DeletePolicy"
			}
		}
	case strings.HasPrefix(path, "/target-policies/"):
		rest := strings.TrimPrefix(path, "/target-policies/")
		if rest != "" {
			switch m {
			case http.MethodPut:
				return "AttachPolicy"
			case http.MethodDelete:
				return "DetachPolicy"
			case http.MethodPost:
				return "ListAttachedPolicies"
			}
		}
	case path == "/rules" && m == http.MethodGet:
		return "ListTopicRules"
	case strings.HasPrefix(path, "/rules/"):
		rest := strings.TrimPrefix(path, "/rules/")
		if !strings.Contains(rest, "/") && rest != "" {
			switch m {
			case http.MethodPost:
				return "CreateTopicRule"
			case http.MethodGet:
				return "GetTopicRule"
			case http.MethodPatch:
				return "ReplaceTopicRule"
			case http.MethodDelete:
				return "DeleteTopicRule"
			}
		}
	case path == "/endpoint" && m == http.MethodGet:
		return "DescribeEndpoint"
	case path == "/tags":
		if m == http.MethodGet {
			return "ListTagsForResource"
		}
		if m == http.MethodPost {
			return "TagResource"
		}
	case path == "/untag" && m == http.MethodPost:
		return "UntagResource"
	}
	return ""
}

func classifyIoTDataOp(m, path string) string {
	switch {
	case strings.HasPrefix(path, "/things/"):
		rest := strings.TrimPrefix(path, "/things/")
		parts := strings.Split(rest, "/")
		if len(parts) == 2 && parts[0] != "" && parts[1] == "shadow" {
			switch m {
			case http.MethodGet:
				return "GetThingShadow"
			case http.MethodPost:
				return "UpdateThingShadow"
			case http.MethodDelete:
				return "DeleteThingShadow"
			}
		}
	case strings.HasPrefix(path, "/topics/") && m == http.MethodPost:
		return "Publish"
	case path == "/retainedMessage" && m == http.MethodGet:
		return "ListRetainedMessages"
	case strings.HasPrefix(path, "/retainedMessage/") && m == http.MethodGet:
		return "GetRetainedMessage"
	}
	return ""
}

func classifyCodeArtifactOp(m, path string) string {
	switch path {
	case "/v1/domains":
		if m == http.MethodPost {
			return "ListDomains"
		}
	case "/v1/domain":
		switch m {
		case http.MethodPost:
			return "CreateDomain"
		case http.MethodGet:
			return "DescribeDomain"
		case http.MethodDelete:
			return "DeleteDomain"
		}
	case "/v1/repositories":
		if m == http.MethodPost {
			return "ListRepositories"
		}
	case "/v1/domain/repositories":
		if m == http.MethodPost {
			return "ListRepositoriesInDomain"
		}
	case "/v1/repository":
		switch m {
		case http.MethodPost:
			return "CreateRepository"
		case http.MethodGet:
			return "DescribeRepository"
		case http.MethodPut:
			return "UpdateRepository"
		case http.MethodDelete:
			return "DeleteRepository"
		}
	case "/v1/repository/endpoint":
		if m == http.MethodPost {
			return "GetRepositoryEndpoint"
		}
	case "/v1/authorization-token":
		if m == http.MethodPost {
			return "GetAuthorizationToken"
		}
	case "/v1/packages":
		if m == http.MethodPost {
			return "ListPackages"
		}
	case "/v1/package/versions":
		if m == http.MethodPost {
			return "ListPackageVersions"
		}
	case "/v1/package/version":
		if m == http.MethodGet {
			return "DescribePackageVersion"
		}
	case "/v1/package/version/publish":
		if m == http.MethodPut {
			return "PublishPackageVersion"
		}
	case "/v1/package/versions/delete":
		if m == http.MethodPost {
			return "DeletePackageVersions"
		}
	case "/v1/domain/permissions/policy":
		switch m {
		case http.MethodPut:
			return "PutDomainPermissionsPolicy"
		case http.MethodGet:
			return "GetDomainPermissionsPolicy"
		case http.MethodDelete:
			return "DeleteDomainPermissionsPolicy"
		}
	case "/v1/repository/permissions/policy":
		switch m {
		case http.MethodPut:
			return "PutRepositoryPermissionsPolicy"
		case http.MethodGet:
			return "GetRepositoryPermissionsPolicy"
		case http.MethodDelete:
			return "DeleteRepositoryPermissionsPolicy"
		}
	case "/v1/repository/external-connection":
		switch m {
		case http.MethodPost:
			return "AssociateExternalConnection"
		case http.MethodDelete:
			return "DisassociateExternalConnection"
		}
	case "/v1/package/version/assets":
		if m == http.MethodPost {
			return "ListPackageVersionAssets"
		}
	case "/v1/package/version/asset":
		if m == http.MethodGet {
			return "GetPackageVersionAsset"
		}
	case "/v1/package/versions/status":
		if m == http.MethodPost {
			return "UpdatePackageVersionsStatus"
		}
	case "/v1/tags":
		if m == http.MethodPost {
			return "ListTagsForResource"
		}
	case "/v1/tag":
		if m == http.MethodPost {
			return "TagResource"
		}
	case "/v1/untag":
		if m == http.MethodPost {
			return "UntagResource"
		}
	}
	return ""
}

func classifyLakeFormationOp(m, path string) string {
	if m != http.MethodPost {
		return ""
	}
	op := strings.TrimPrefix(path, "/")
	if op == "" || strings.Contains(op, "/") {
		return ""
	}
	return op
}

func classifyS3VectorsOp(m, path string) string {
	if strings.HasPrefix(path, "/tags/") {
		switch m {
		case http.MethodGet:
			return "ListTagsForResource"
		case http.MethodPost:
			return "TagResource"
		case http.MethodDelete:
			return "UntagResource"
		}
		return ""
	}
	if m != http.MethodPost {
		return ""
	}
	op := strings.TrimPrefix(path, "/")
	if op == "" || strings.Contains(op, "/") {
		return ""
	}
	return op
}

func classifyS3TablesOp(m, path string) string {
	switch {
	case path == "/buckets":
		if m == http.MethodPut {
			return "CreateTableBucket"
		}
		if m == http.MethodGet {
			return "ListTableBuckets"
		}
	case strings.HasPrefix(path, "/buckets/"):
		rest := strings.TrimPrefix(path, "/buckets/")
		if !strings.Contains(rest, "/") && rest != "" {
			if m == http.MethodGet {
				return "GetTableBucket"
			}
			if m == http.MethodDelete {
				return "DeleteTableBucket"
			}
		}
	case strings.HasPrefix(path, "/namespaces/"):
		rest := strings.TrimPrefix(path, "/namespaces/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 && parts[0] != "" {
			if m == http.MethodPut {
				return "CreateNamespace"
			}
			if m == http.MethodGet {
				return "ListNamespaces"
			}
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			if m == http.MethodGet {
				return "GetNamespace"
			}
			if m == http.MethodDelete {
				return "DeleteNamespace"
			}
		}
	case strings.HasPrefix(path, "/tables/"):
		rest := strings.TrimPrefix(path, "/tables/")
		parts := strings.Split(rest, "/")
		if len(parts) == 1 && parts[0] != "" && m == http.MethodGet {
			return "ListTables"
		}
		if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
			if m == http.MethodPut {
				return "CreateTable"
			}
			if m == http.MethodGet {
				return "ListTables"
			}
		}
		if len(parts) == 3 && parts[0] != "" && parts[1] != "" && parts[2] != "" {
			if m == http.MethodGet {
				return "GetTable"
			}
			if m == http.MethodDelete {
				return "DeleteTable"
			}
		}
	case strings.HasPrefix(path, "/tag/"):
		switch m {
		case http.MethodGet:
			return "ListTagsForResource"
		case http.MethodPost:
			return "TagResource"
		case http.MethodDelete:
			return "UntagResource"
		}
	}
	return ""
}

func classifyRDSDataOp(m, path string) string {
	if m != http.MethodPost {
		return ""
	}
	switch path {
	case "/Execute":
		return "ExecuteStatement"
	case "/BatchExecute":
		return "BatchExecuteStatement"
	case "/BeginTransaction":
		return "BeginTransaction"
	case "/CommitTransaction":
		return "CommitTransaction"
	case "/RollbackTransaction":
		return "RollbackTransaction"
	}
	return ""
}
