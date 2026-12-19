package gateway

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
)

// ParsedRequest captures the normalized AWS API intent extracted from any wire protocol.
type ParsedRequest struct {
	Service      string
	Action       string // IAM-style "svc:Action", e.g. "s3:PutObject"
	Operation    string // Bare action name, e.g. "PutObject"
	Region       string
	ResourceARNs []string
	Context      map[string]string
	AccessKeyID  string
	IsPresigned  bool
	Protocol     string // query, json-1.1, rest-xml, rest-json
	RawBody      []byte
	Bucket       string
	ObjectKey    string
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

	// JSON 1.0 / 1.1 (e.g., KMS TrentService.Decrypt, DynamoDB, SQS, Organizations).
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		p.Protocol = "json-1.1"
		if _, op, ok := strings.Cut(target, "."); ok {
			p.Operation = op
			p.Action = svc + ":" + op
		}
		var payload map[string]any
		if json.Unmarshal(body, &payload) == nil {
			if kid, ok := payload["KeyId"].(string); ok && kid != "" {
				p.ResourceARNs = append(p.ResourceARNs, kid)
			}
			if arn, ok := payload["ResourceArn"].(string); ok && arn != "" {
				p.ResourceARNs = append(p.ResourceARNs, arn)
			}
		}
		if len(p.ResourceARNs) == 0 {
			p.ResourceARNs = []string{"*"}
		}
		return p, nil
	}

	// S3 REST-XML (path-style: /<bucket> or /<bucket>/<key>).
	if svc == "s3" {
		p.Protocol = "rest-xml"
		classifyS3(r, p)
		return p, nil
	}

	// Query/XML (IAM, STS, EC2).
	if strings.Contains(r.Header.Get("Content-Type"), "x-www-form-urlencoded") || r.URL.Query().Get("Action") != "" {
		p.Protocol = "query"
		op := r.URL.Query().Get("Action")
		if vals, err := url.ParseQuery(string(body)); err == nil {
			if op == "" {
				op = vals.Get("Action")
			}
			if rArn := vals.Get("RoleArn"); rArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, rArn)
			}
			if pArn := vals.Get("PolicySourceArn"); pArn != "" {
				p.ResourceARNs = append(p.ResourceARNs, pArn)
			}
		}
		if rArn := r.URL.Query().Get("RoleArn"); rArn != "" && len(p.ResourceARNs) == 0 {
			p.ResourceARNs = append(p.ResourceARNs, rArn)
		}
		if pArn := r.URL.Query().Get("PolicySourceArn"); pArn != "" && len(p.ResourceARNs) == 0 {
			p.ResourceARNs = append(p.ResourceARNs, pArn)
		}
		p.Operation = op
		p.Action = svc + ":" + op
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
		case "/enable-control":
			p.Operation = "EnableControl"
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
		default:
			p.Operation = r.Method
		}
		p.Action = svc + ":" + p.Operation
		p.ResourceARNs = []string{"*"}
		return p, nil
	}

	p.Protocol = "rest-json"
	p.Operation = r.Method
	p.Action = svc + ":" + r.Method
	p.ResourceARNs = []string{"*"}
	return p, nil
}

func classifyS3(r *http.Request, p *ParsedRequest) {
	trimmed := strings.TrimPrefix(r.URL.Path, "/")
	q := r.URL.Query()
	if trimmed == "" {
		p.Operation = "ListBuckets"
		p.Action = "s3:ListAllMyBuckets"
		p.ResourceARNs = []string{"*"}
		return
	}
	bucket, key, hasKey := strings.Cut(trimmed, "/")
	p.Bucket = bucket
	p.ObjectKey = key

	if !hasKey || key == "" {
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
			return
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
		return
	}

	p.ResourceARNs = []string{"arn:aws:s3:::" + bucket + "/" + key}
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
}
