package ecr

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
)

func TestM11ECRLifecycleMutabilityScanningAndTags(t *testing.T) {
	svc, _, _, caller, _ := setupECR(t)
	call := func(op string, body map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		p := &gateway.ParsedRequest{Service: "ecr", Operation: op, Region: "us-east-1", RawBody: raw}
		if !svc.HandleAWS(rec, req, p, caller) {
			t.Fatalf("ECR did not handle %s", op)
		}
		return rec
	}

	// Create repo and capture ARN.
	cr := call("CreateRepository", map[string]any{"repositoryName": "m11/app"})
	if cr.Code != 200 {
		t.Fatalf("CreateRepository: %d %s", cr.Code, cr.Body.String())
	}
	var crOut struct {
		Repository Repository `json:"repository"`
	}
	_ = json.Unmarshal(cr.Body.Bytes(), &crOut)
	arn := crOut.Repository.RepositoryArn

	// Lifecycle policy CRUD + validation.
	if rec := call("GetLifecyclePolicy", map[string]any{"repositoryName": "m11/app"}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "LifecyclePolicyNotFoundException") {
		t.Fatalf("expected LifecyclePolicyNotFoundException, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("PutLifecyclePolicy", map[string]any{"repositoryName": "m11/app", "lifecyclePolicyText": `{"rules":[]}`}); rec.Code != 400 {
		t.Fatalf("expected 400 for empty lifecycle rules, got %d %s", rec.Code, rec.Body.String())
	}
	polText := `{"rules":[{"rulePriority":1,"description":"keep 5","selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":5},"action":{"type":"expire"}}]}`
	if rec := call("PutLifecyclePolicy", map[string]any{"repositoryName": "m11/app", "lifecyclePolicyText": polText}); rec.Code != 200 {
		t.Fatalf("PutLifecyclePolicy: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("GetLifecyclePolicy", map[string]any{"repositoryName": "m11/app"}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "keep 5") {
		t.Fatalf("GetLifecyclePolicy: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("DeleteLifecyclePolicy", map[string]any{"repositoryName": "m11/app"}); rec.Code != 200 {
		t.Fatalf("DeleteLifecyclePolicy: %d %s", rec.Code, rec.Body.String())
	}

	// Mutability toggle + overwrite rejection.
	if rec := call("PutImageTagMutability", map[string]any{"repositoryName": "m11/app", "imageTagMutability": "IMMUTABLE"}); rec.Code != 200 {
		t.Fatalf("PutImageTagMutability: %d %s", rec.Code, rec.Body.String())
	}
	// Scan on push enabled.
	if rec := call("PutImageScanningConfiguration", map[string]any{"repositoryName": "m11/app", "imageScanningConfiguration": map[string]any{"scanOnPush": true}}); rec.Code != 200 {
		t.Fatalf("PutImageScanningConfiguration: %d %s", rec.Code, rec.Body.String())
	}
	// Put vuln image triggers scan-on-push automatically.
	m1 := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"sha256:aaa","size":10},"layers":[]}`
	if rec := call("PutImage", map[string]any{"repositoryName": "m11/app", "imageTag": "vuln-1", "imageManifest": m1}); rec.Code != 200 {
		t.Fatalf("PutImage: %d %s", rec.Code, rec.Body.String())
	}
	// Overwriting immutable tag fails.
	m2 := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"sha256:bbb","size":12},"layers":[]}`
	if rec := call("PutImage", map[string]any{"repositoryName": "m11/app", "imageTag": "vuln-1", "imageManifest": m2}); rec.Code != 400 || !strings.Contains(rec.Body.String(), "ImageTagAlreadyExistsException") {
		t.Fatalf("expected ImageTagAlreadyExistsException, got %d %s", rec.Code, rec.Body.String())
	}
	// DescribeImageScanFindings returns auto-scan findings.
	if rec := call("DescribeImageScanFindings", map[string]any{"repositoryName": "m11/app", "imageId": map[string]any{"imageTag": "vuln-1"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "CVE-2024-0001") {
		t.Fatalf("DescribeImageScanFindings: %d %s", rec.Code, rec.Body.String())
	}
	// Manual StartImageScan on clean image.
	if rec := call("PutImage", map[string]any{"repositoryName": "m11/app", "imageTag": "clean-1", "imageManifest": m2}); rec.Code != 200 {
		t.Fatalf("PutImage clean: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("StartImageScan", map[string]any{"repositoryName": "m11/app", "imageId": map[string]any{"imageTag": "clean-1"}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "COMPLETE") {
		t.Fatalf("StartImageScan: %d %s", rec.Code, rec.Body.String())
	}

	// Tag CRUD + missing ARN guard.
	if rec := call("TagResource", map[string]any{"resourceArn": "arn:aws:ecr:us-east-1:111111111111:repository/missing", "tags": []Tag{{Key: "k", Value: "v"}}}); rec.Code != 400 {
		t.Fatalf("expected 400 tagging missing repo, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("TagResource", map[string]any{"resourceArn": arn, "tags": []Tag{{Key: "env", Value: "m11"}}}); rec.Code != 200 {
		t.Fatalf("TagResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("ListTagsForResource", map[string]any{"resourceArn": arn}); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"m11"`) {
		t.Fatalf("ListTagsForResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("UntagResource", map[string]any{"resourceArn": arn, "tagKeys": []string{"env"}}); rec.Code != 200 {
		t.Fatalf("UntagResource: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("ListTagsForResource", map[string]any{"resourceArn": arn}); rec.Code != 200 || strings.Contains(rec.Body.String(), `"m11"`) {
		t.Fatalf("expected tag removed, got %d %s", rec.Code, rec.Body.String())
	}

	// Remediation: lifecycle policy rejects [null] rule objects and omits fake lastEvaluatedAt.
	if rec := call("PutLifecyclePolicy", map[string]any{"repositoryName": "m11/app", "lifecyclePolicyText": `{"rules":[null]}`}); rec.Code != 400 {
		t.Fatalf("expected 400 for [null] lifecycle rule, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("GetLifecyclePolicy", map[string]any{"repositoryName": "m11/app"}); rec.Code == 200 && strings.Contains(rec.Body.String(), "lastEvaluatedAt") {
		t.Fatalf("expected lastEvaluatedAt omitted when never evaluated, got %s", rec.Body.String())
	}

	// Remediation: digest-only StartImageScan preserves CVE findings from vuln-* tag and multi-tag lookup is deterministic.
	var vulnOut struct {
		Image struct {
			ImageId ImageIdentifier `json:"imageId"`
		} `json:"image"`
	}
	m3 := `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"sha256:ccc","size":14},"layers":[]}`
	putV := call("PutImage", map[string]any{"repositoryName": "m11/app", "imageTag": "vuln-digest", "imageManifest": m3})
	if putV.Code != 200 {
		t.Fatalf("PutImage vuln-digest: %d %s", putV.Code, putV.Body.String())
	}
	_ = json.Unmarshal(putV.Body.Bytes(), &vulnOut)
	if rec := call("StartImageScan", map[string]any{"repositoryName": "m11/app", "imageId": map[string]any{"imageDigest": vulnOut.Image.ImageId.ImageDigest}}); rec.Code != 200 {
		t.Fatalf("StartImageScan by digest: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("DescribeImageScanFindings", map[string]any{"repositoryName": "m11/app", "imageId": map[string]any{"imageDigest": vulnOut.Image.ImageId.ImageDigest}}); rec.Code != 200 || !strings.Contains(rec.Body.String(), "CVE-2024-0001") {
		t.Fatalf("expected digest-only scan to preserve CVE-2024-0001, got %d %s", rec.Code, rec.Body.String())
	}
	// Tag order determinism.
	_ = call("TagResource", map[string]any{"resourceArn": arn, "tags": []Tag{{Key: "z", Value: "1"}, {Key: "a", Value: "2"}}})
	tagsRec := call("ListTagsForResource", map[string]any{"resourceArn": arn})
	var tagsOut struct {
		Tags []Tag `json:"tags"`
	}
	_ = json.Unmarshal(tagsRec.Body.Bytes(), &tagsOut)
	if len(tagsOut.Tags) != 2 || tagsOut.Tags[0].Key != "a" || tagsOut.Tags[1].Key != "z" {
		t.Fatalf("expected sorted tags [a, z], got %+v", tagsOut.Tags)
	}
}
