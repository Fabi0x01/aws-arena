package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/emulator"
)

var defaultRoleSyncClient = &http.Client{Timeout: 30 * time.Second}

func extractAllJSONStringsByKey(body []byte, targetKeyLower string) []string {
	dec := json.NewDecoder(bytes.NewReader(body))
	var out []string
	type frame struct {
		isObject  bool
		expectKey bool
		lastKey   string
	}
	var stack []frame
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				stack = append(stack, frame{isObject: true, expectKey: true})
			case '[':
				stack = append(stack, frame{isObject: false})
			case '}', ']':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				if len(stack) > 0 && stack[len(stack)-1].isObject {
					stack[len(stack)-1].expectKey = true
					stack[len(stack)-1].lastKey = ""
				}
			}
		case string:
			if len(stack) > 0 && stack[len(stack)-1].isObject {
				top := &stack[len(stack)-1]
				if top.expectKey {
					top.lastKey = v
					top.expectKey = false
				} else {
					if strings.ToLower(top.lastKey) == targetKeyLower {
						out = append(out, v)
					}
					top.expectKey = true
					top.lastKey = ""
				}
			}
		default:
			if len(stack) > 0 && stack[len(stack)-1].isObject && !stack[len(stack)-1].expectKey {
				stack[len(stack)-1].expectKey = true
				stack[len(stack)-1].lastKey = ""
			}
		}
	}
	return out
}

func extractGlueRoleValues(body []byte) []string {
	dec := json.NewDecoder(bytes.NewReader(body))
	type frame struct {
		isObject  bool
		expectKey bool
		lastKey   string
		keyName   string
	}
	var stack []frame
	var out []string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch v := tok.(type) {
		case json.Delim:
			switch v {
			case '{':
				parentKey := ""
				if len(stack) > 0 && stack[len(stack)-1].isObject {
					parentKey = strings.ToLower(stack[len(stack)-1].lastKey)
				}
				stack = append(stack, frame{isObject: true, expectKey: true, keyName: parentKey})
			case '[':
				stack = append(stack, frame{isObject: false})
			case '}', ']':
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				if len(stack) > 0 && stack[len(stack)-1].isObject {
					stack[len(stack)-1].expectKey = true
					stack[len(stack)-1].lastKey = ""
				}
			}
		case string:
			if len(stack) > 0 && stack[len(stack)-1].isObject {
				top := &stack[len(stack)-1]
				if top.expectKey {
					top.lastKey = v
					top.expectKey = false
				} else {
					if strings.ToLower(top.lastKey) == "role" {
						// Only match top-level Role (depth 1) or JobUpdate.Role (depth 2).
						if len(stack) == 1 || (len(stack) == 2 && stack[1].keyName == "jobupdate") {
							out = append(out, v)
						}
					}
					top.expectKey = true
					top.lastKey = ""
				}
			}
		default:
			if len(stack) > 0 && stack[len(stack)-1].isObject && !stack[len(stack)-1].expectKey {
				stack[len(stack)-1].expectKey = true
				stack[len(stack)-1].lastKey = ""
			}
		}
	}
	return out
}

func extractExecutionRoleARNs(r *http.Request, p *ParsedRequest, accountID string, body []byte) []string {
	if p == nil {
		return nil
	}
	var jsonKey string
	switch p.Service {
	case "scheduler":
		if p.Operation != "CreateSchedule" && p.Operation != "UpdateSchedule" {
			return nil
		}
		jsonKey = "rolearn"
	case "firehose":
		if p.Operation != "CreateDeliveryStream" && p.Operation != "UpdateDestination" {
			return nil
		}
		jsonKey = "rolearn"
	case "states":
		if p.Operation != "CreateStateMachine" && p.Operation != "UpdateStateMachine" {
			return nil
		}
		jsonKey = "rolearn"
	case "events":
		if p.Operation != "PutTargets" {
			return nil
		}
		jsonKey = "rolearn"
	case "config":
		if p.Operation != "PutConfigurationRecorder" {
			return nil
		}
		jsonKey = "rolearn"
	case "glue":
		if p.Operation != "CreateCrawler" && p.Operation != "UpdateCrawler" && p.Operation != "CreateJob" && p.Operation != "UpdateJob" {
			return nil
		}
		if len(body) == 0 {
			return nil
		}
		var out []string
		seen := map[string]bool{}
		for _, arn := range extractGlueRoleValues(body) {
			arn = strings.TrimSpace(arn)
			if arn == "" {
				continue
			}
			if !strings.HasPrefix(arn, "arn:") && accountID != "" {
				arn = fmt.Sprintf("arn:aws:iam::%s:role/%s", accountID, strings.TrimPrefix(arn, "/"))
			}
			if !seen[arn] {
				seen[arn] = true
				out = append(out, arn)
			}
		}
		return out
	case "codebuild":
		if p.Operation == "CreateProject" || p.Operation == "UpdateProject" {
			jsonKey = "servicerole"
		} else if p.Operation == "StartBuild" || p.Operation == "StartBuildBatch" {
			jsonKey = "serviceroleoverride"
		} else {
			return nil
		}
	case "codepipeline":
		if p.Operation != "CreatePipeline" && p.Operation != "UpdatePipeline" {
			return nil
		}
		jsonKey = "rolearn"
	case "backup":
		if p.Operation != "CreateBackupSelection" && p.Operation != "StartBackupJob" && p.Operation != "StartRestoreJob" {
			return nil
		}
		jsonKey = "iamrolearn"
	case "pipes":
		if p.Operation != "CreatePipe" && p.Operation != "UpdatePipe" {
			return nil
		}
		jsonKey = "rolearn"
	case "codedeploy":
		if p.Operation != "CreateDeploymentGroup" && p.Operation != "UpdateDeploymentGroup" {
			return nil
		}
		jsonKey = "servicerolearn"
	case "appsync":
		if p.Operation != "CreateDataSource" && p.Operation != "UpdateDataSource" {
			return nil
		}
		jsonKey = "servicerolearn"
	case "batch":
		if p.Operation != "CreateComputeEnvironment" && p.Operation != "RegisterJobDefinition" {
			return nil
		}
		var out []string
		seen := map[string]bool{}
		for _, k := range []string{"servicerole", "jobrolearn", "executionrolearn"} {
			for _, arn := range extractAllJSONStringsByKey(body, k) {
				arn = strings.TrimSpace(arn)
				if arn != "" && !seen[arn] {
					seen[arn] = true
					out = append(out, arn)
				}
			}
		}
		return out
	case "lakeformation":
		if p.Operation != "RegisterResource" {
			return nil
		}
		jsonKey = "rolearn"
	case "iot":
		if p.Operation != "CreateTopicRule" && p.Operation != "ReplaceTopicRule" {
			return nil
		}
		jsonKey = "rolearn"
	case "datasync":
		if p.Operation != "CreateLocationS3" && p.Operation != "CreateTask" && p.Operation != "UpdateTask" {
			return nil
		}
		var out []string
		seen := map[string]bool{}
		for _, k := range []string{"bucketaccessrolearn", "rolearn"} {
			for _, arn := range extractAllJSONStringsByKey(body, k) {
				arn = strings.TrimSpace(arn)
				if arn != "" && !seen[arn] {
					seen[arn] = true
					out = append(out, arn)
				}
			}
		}
		return out
	case "transfer":
		if p.Operation != "CreateServer" && p.Operation != "UpdateServer" && p.Operation != "CreateUser" && p.Operation != "UpdateUser" {
			return nil
		}
		var out []string
		seen := map[string]bool{}
		for _, k := range []string{"loggingrole", "role"} {
			for _, arn := range extractAllJSONStringsByKey(body, k) {
				arn = strings.TrimSpace(arn)
				if arn != "" && !seen[arn] {
					seen[arn] = true
					out = append(out, arn)
				}
			}
		}
		return out
	case "servicecatalog":
		if p.Operation != "CreateConstraint" && p.Operation != "UpdateConstraint" {
			return nil
		}
		jsonKey = "rolearn"
	case "cloudformation":
		if p.Operation != "CreateStack" && p.Operation != "UpdateStack" && p.Operation != "CreateChangeSet" {
			return nil
		}
		var out []string
		seen := map[string]bool{}
		collect := func(vals url.Values) {
			for k, vs := range vals {
				if !strings.EqualFold(k, "RoleARN") {
					continue
				}
				for _, v := range vs {
					v = strings.TrimSpace(v)
					if v != "" && !seen[v] {
						seen[v] = true
						out = append(out, v)
					}
				}
			}
		}
		if len(body) > 0 {
			if vals, err := url.ParseQuery(string(body)); err == nil {
				collect(vals)
			}
		}
		if r != nil {
			collect(r.URL.Query())
		}
		return out
	default:
		return nil
	}

	if len(body) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, arn := range extractAllJSONStringsByKey(body, jsonKey) {
		arn = strings.TrimSpace(arn)
		if arn == "" || seen[arn] {
			continue
		}
		seen[arn] = true
		out = append(out, arn)
	}
	return out
}

func (g *Gateway) syncExecutionRolesToEmulator(ctx context.Context, r *http.Request, inst *emulator.Instance, p *ParsedRequest, sid, accountID string, body []byte) {
	if g.iamStore == nil || inst == nil || accountID == "" {
		return
	}
	roleARNs := extractExecutionRoleARNs(r, p, accountID, body)
	if len(roleARNs) == 0 {
		return
	}
	prefix := "arn:aws:iam::" + accountID + ":role/"
	client := defaultRoleSyncClient
	if len(inst.CAPEM) > 0 {
		client = g.emulatorClient(inst.ContainerID, inst.CAPEM)
	}
	endpoint := strings.TrimRight(inst.BaseURL, "/") + "/"

	for _, roleARN := range roleARNs {
		if !strings.HasPrefix(roleARN, prefix) {
			continue
		}
		princ, err := g.iamStore.GetPrincipal(ctx, sid, roleARN)
		if err != nil || princ == nil || princ.Kind != "role" || princ.TrustPolicy == nil || len(princ.TrustPolicy.Statement) == 0 {
			continue
		}
		rest := strings.TrimPrefix(roleARN, prefix)
		path := ""
		roleName := rest
		if idx := strings.LastIndex(rest, "/"); idx >= 0 {
			path = "/" + rest[:idx+1]
			roleName = rest[idx+1:]
		}
		if roleName == "" {
			continue
		}

		doc := *princ.TrustPolicy
		if doc.Version == "" {
			doc.Version = "2012-10-17"
		}
		docBytes, err := json.Marshal(doc)
		if err != nil {
			continue
		}
		normDoc := string(docBytes)

		form := url.Values{}
		form.Set("Action", "CreateRole")
		form.Set("Version", "2010-05-08")
		form.Set("RoleName", roleName)
		form.Set("AssumeRolePolicyDocument", normDoc)
		if path != "" {
			form.Set("Path", path)
		}
		code, respBody := g.postEmulatorIAM(ctx, client, endpoint, inst, accountID, form)
		if code == http.StatusConflict || strings.Contains(string(respBody), "EntityAlreadyExists") {
			upd := url.Values{}
			upd.Set("Action", "UpdateAssumeRolePolicy")
			upd.Set("Version", "2010-05-08")
			upd.Set("RoleName", roleName)
			upd.Set("PolicyDocument", normDoc)
			uCode, uBody := g.postEmulatorIAM(ctx, client, endpoint, inst, accountID, upd)
			if uCode < 200 || uCode >= 300 {
				log.Printf("role_sync UpdateAssumeRolePolicy(%s) failed: status=%d body=%s", roleName, uCode, strings.TrimSpace(string(uBody)))
			}
		} else if code < 200 || code >= 300 {
			log.Printf("role_sync CreateRole(%s) failed: status=%d body=%s", roleName, code, strings.TrimSpace(string(respBody)))
		}
	}
}

func (g *Gateway) postEmulatorIAM(ctx context.Context, client *http.Client, endpoint string, inst *emulator.Instance, accountID string, form url.Values) (int, []byte) {
	payload := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.ContentLength = int64(len(payload))
	signAK := inst.AccessKeyID
	if isAWSAccountID(accountID) {
		signAK = accountID
	}
	signSK := inst.SecretAccessKey
	if signSK == "" {
		signSK = emulator.DefaultFlociSecret
	}
	SignRequestV4(req, payload, signAK, signSK, "us-east-1", "iam", time.Now().UTC())
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("role_sync postEmulatorIAM(%s) transport error: %v", form.Get("Action"), err)
		return 0, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	return resp.StatusCode, body
}

func extractBucketPolicySyncTargets(p *ParsedRequest, body []byte) []string {
	if p == nil || len(body) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(bucket string) {
		bucket = strings.TrimSpace(bucket)
		if bucket == "" || bucket == "." || bucket == ".." || seen[bucket] {
			return
		}
		if strings.ContainsAny(bucket, `/\?#`+" \t\r\n") {
			return
		}
		seen[bucket] = true
		out = append(out, bucket)
	}

	switch p.Service {
	case "cloudtrail":
		if p.Operation != "CreateTrail" && p.Operation != "UpdateTrail" {
			return nil
		}
		var req struct {
			S3BucketName string `json:"S3BucketName"`
		}
		if json.Unmarshal(body, &req) == nil {
			add(req.S3BucketName)
		}
	case "config":
		if p.Operation != "PutDeliveryChannel" {
			return nil
		}
		var req struct {
			DeliveryChannel struct {
				S3BucketName string `json:"s3BucketName"`
			} `json:"DeliveryChannel"`
		}
		if json.Unmarshal(body, &req) == nil {
			add(req.DeliveryChannel.S3BucketName)
		}
	default:
		return nil
	}
	return out
}

func isValidBucketSyncTarget(bucket string) bool {
	bucket = strings.TrimSpace(bucket)
	if bucket == "" || bucket == "." || bucket == ".." {
		return false
	}
	if strings.ContainsAny(bucket, `/\?#`+" \t\r\n") {
		return false
	}
	return true
}

func (g *Gateway) mirrorBucketPolicyToEmulatorRegion(ctx context.Context, sid, accountID, region, bucket string) {
	if g.emu == nil || g.iamStore == nil || accountID == "" || !isValidBucketSyncTarget(bucket) {
		return
	}
	if region == "" {
		region = "us-east-1"
	}
	inst, ok := g.emu.Get(sid, accountID, region)
	if !ok || inst == nil {
		return
	}
	mctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	g.syncSingleBucketPolicy(mctx, inst, sid, accountID, region, strings.TrimSpace(bucket))
}

func (g *Gateway) syncBucketPoliciesToEmulator(ctx context.Context, inst *emulator.Instance, p *ParsedRequest, sid, accountID string, body []byte) {
	if g.iamStore == nil || inst == nil || accountID == "" {
		return
	}
	buckets := extractBucketPolicySyncTargets(p, body)
	if len(buckets) == 0 {
		return
	}
	region := inst.Region
	if region == "" {
		region = p.Region
	}
	if region == "" {
		region = "us-east-1"
	}
	for _, bucket := range buckets {
		g.syncSingleBucketPolicy(ctx, inst, sid, accountID, region, bucket)
	}
}

func (g *Gateway) syncSingleBucketPolicy(ctx context.Context, inst *emulator.Instance, sid, accountID, region, bucket string) {
	if !isValidBucketSyncTarget(bucket) {
		return
	}
	client := defaultRoleSyncClient
	if len(inst.CAPEM) > 0 {
		client = g.emulatorClient(inst.ContainerID, inst.CAPEM)
	}
	base := strings.TrimRight(inst.BaseURL, "/")
	doc, err := g.iamStore.GetResourcePolicy(ctx, sid, fmt.Sprintf("arn:aws:s3::%s:%s", accountID, bucket))
	if err != nil {
		log.Printf("bucket_policy_sync GetResourcePolicy(%s) error: %v", bucket, err)
		return
	}
	targetURL := base + "/" + url.PathEscape(bucket) + "?policy"
	signAK := inst.AccessKeyID
	if isAWSAccountID(accountID) {
		signAK = accountID
	}
	signSK := inst.SecretAccessKey
	if signSK == "" {
		signSK = emulator.DefaultFlociSecret
	}
	if doc == nil || len(doc.Statement) == 0 {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL, nil)
		if err != nil {
			log.Printf("bucket_policy_sync NewRequest DELETE(%s) error: %v", bucket, err)
			return
		}
		SignRequestV4(req, nil, signAK, signSK, region, "s3", time.Now().UTC())
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("bucket_policy_sync DELETE(%s) transport error: %v", bucket, err)
			return
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
			log.Printf("bucket_policy_sync DELETE(%s) failed: status=%d body=%s", bucket, resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
		return
	}

	pol := *doc
	if pol.Version == "" {
		pol.Version = "2012-10-17"
	}
	docBytes, err := json.Marshal(pol)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, bytes.NewReader(docBytes))
	if err != nil {
		log.Printf("bucket_policy_sync NewRequest PUT(%s) error: %v", bucket, err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.ContentLength = int64(len(docBytes))
	SignRequestV4(req, docBytes, signAK, signSK, region, "s3", time.Now().UTC())
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("bucket_policy_sync PUT(%s) transport error: %v", bucket, err)
		return
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("bucket_policy_sync PUT(%s) failed: status=%d body=%s", bucket, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
}
