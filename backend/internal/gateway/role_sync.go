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

func extractExecutionRoleARNs(p *ParsedRequest, body []byte) []string {
	if p == nil || len(body) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(arn string) {
		arn = strings.TrimSpace(arn)
		if arn == "" || seen[arn] {
			return
		}
		seen[arn] = true
		out = append(out, arn)
	}

	switch p.Service {
	case "scheduler":
		if p.Operation != "CreateSchedule" && p.Operation != "UpdateSchedule" {
			return nil
		}
		var req struct {
			Target struct {
				RoleArn string `json:"RoleArn"`
			} `json:"Target"`
		}
		if json.Unmarshal(body, &req) == nil {
			add(req.Target.RoleArn)
		}
	case "firehose":
		if p.Operation != "CreateDeliveryStream" && p.Operation != "UpdateDestination" {
			return nil
		}
		type roleCfg struct {
			RoleARN string `json:"RoleARN"`
		}
		var req struct {
			S3DestinationConfiguration                        roleCfg `json:"S3DestinationConfiguration"`
			ExtendedS3DestinationConfiguration                roleCfg `json:"ExtendedS3DestinationConfiguration"`
			KinesisStreamSourceConfiguration                  roleCfg `json:"KinesisStreamSourceConfiguration"`
			RedshiftDestinationConfiguration                  roleCfg `json:"RedshiftDestinationConfiguration"`
			ElasticsearchDestinationConfiguration             roleCfg `json:"ElasticsearchDestinationConfiguration"`
			AmazonopensearchserviceDestinationConfiguration   roleCfg `json:"AmazonopensearchserviceDestinationConfiguration"`
			OpenSearchDestinationConfiguration                roleCfg `json:"OpenSearchDestinationConfiguration"`
			HttpEndpointDestinationConfiguration              roleCfg `json:"HttpEndpointDestinationConfiguration"`
			IcebergDestinationConfiguration                   roleCfg `json:"IcebergDestinationConfiguration"`
			SplunkDestinationConfiguration                    roleCfg `json:"SplunkDestinationConfiguration"`
			SnowflakeDestinationConfiguration                 roleCfg `json:"SnowflakeDestinationConfiguration"`
			S3DestinationUpdate                               roleCfg `json:"S3DestinationUpdate"`
			ExtendedS3DestinationUpdate                       roleCfg `json:"ExtendedS3DestinationUpdate"`
			RedshiftDestinationUpdate                         roleCfg `json:"RedshiftDestinationUpdate"`
			ElasticsearchDestinationUpdate                    roleCfg `json:"ElasticsearchDestinationUpdate"`
			AmazonopensearchserviceDestinationUpdate          roleCfg `json:"AmazonopensearchserviceDestinationUpdate"`
			HttpEndpointDestinationUpdate                     roleCfg `json:"HttpEndpointDestinationUpdate"`
			IcebergDestinationUpdate                          roleCfg `json:"IcebergDestinationUpdate"`
			SplunkDestinationUpdate                           roleCfg `json:"SplunkDestinationUpdate"`
			SnowflakeDestinationUpdate                        roleCfg `json:"SnowflakeDestinationUpdate"`
		}
		if json.Unmarshal(body, &req) == nil {
			for _, c := range []roleCfg{
				req.S3DestinationConfiguration,
				req.ExtendedS3DestinationConfiguration,
				req.KinesisStreamSourceConfiguration,
				req.RedshiftDestinationConfiguration,
				req.ElasticsearchDestinationConfiguration,
				req.AmazonopensearchserviceDestinationConfiguration,
				req.OpenSearchDestinationConfiguration,
				req.HttpEndpointDestinationConfiguration,
				req.IcebergDestinationConfiguration,
				req.SplunkDestinationConfiguration,
				req.SnowflakeDestinationConfiguration,
				req.S3DestinationUpdate,
				req.ExtendedS3DestinationUpdate,
				req.RedshiftDestinationUpdate,
				req.ElasticsearchDestinationUpdate,
				req.AmazonopensearchserviceDestinationUpdate,
				req.HttpEndpointDestinationUpdate,
				req.IcebergDestinationUpdate,
				req.SplunkDestinationUpdate,
				req.SnowflakeDestinationUpdate,
			} {
				add(c.RoleARN)
			}
		}
	case "states":
		if p.Operation != "CreateStateMachine" && p.Operation != "UpdateStateMachine" {
			return nil
		}
		var req struct {
			RoleArn string `json:"roleArn"`
		}
		if json.Unmarshal(body, &req) == nil {
			add(req.RoleArn)
		}
	case "events":
		if p.Operation != "PutTargets" {
			return nil
		}
		var req struct {
			Targets []struct {
				RoleArn string `json:"RoleArn"`
			} `json:"Targets"`
		}
		if json.Unmarshal(body, &req) == nil {
			for _, t := range req.Targets {
				add(t.RoleArn)
			}
		}
	case "config":
		if p.Operation != "PutConfigurationRecorder" {
			return nil
		}
		var req struct {
			ConfigurationRecorder struct {
				RoleARN string `json:"roleARN"`
			} `json:"ConfigurationRecorder"`
		}
		if json.Unmarshal(body, &req) == nil {
			add(req.ConfigurationRecorder.RoleARN)
		}
	default:
		return nil
	}
	return out
}

func (g *Gateway) syncExecutionRolesToEmulator(ctx context.Context, inst *emulator.Instance, p *ParsedRequest, sid, accountID string, body []byte) {
	if g.iamStore == nil || inst == nil || accountID == "" {
		return
	}
	roleARNs := extractExecutionRoleARNs(p, body)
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
		normDoc := string(NormalizeAccountID(docBytes, "application/json", accountID, emulatorDefaultAccount))

		form := url.Values{}
		form.Set("Action", "CreateRole")
		form.Set("Version", "2010-05-08")
		form.Set("RoleName", roleName)
		form.Set("AssumeRolePolicyDocument", normDoc)
		if path != "" {
			form.Set("Path", path)
		}
		code, respBody := g.postEmulatorIAM(ctx, client, endpoint, inst, form)
		if code == http.StatusConflict || strings.Contains(string(respBody), "EntityAlreadyExists") {
			upd := url.Values{}
			upd.Set("Action", "UpdateAssumeRolePolicy")
			upd.Set("Version", "2010-05-08")
			upd.Set("RoleName", roleName)
			upd.Set("PolicyDocument", normDoc)
			uCode, uBody := g.postEmulatorIAM(ctx, client, endpoint, inst, upd)
			if uCode < 200 || uCode >= 300 {
				log.Printf("role_sync UpdateAssumeRolePolicy(%s) failed: status=%d body=%s", roleName, uCode, strings.TrimSpace(string(uBody)))
			}
		} else if code < 200 || code >= 300 {
			log.Printf("role_sync CreateRole(%s) failed: status=%d body=%s", roleName, code, strings.TrimSpace(string(respBody)))
		}
	}
}

func (g *Gateway) postEmulatorIAM(ctx context.Context, client *http.Client, endpoint string, inst *emulator.Instance, form url.Values) (int, []byte) {
	payload := []byte(form.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, nil
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	req.ContentLength = int64(len(payload))
	SignRequestV4(req, payload, inst.AccessKeyID, inst.SecretAccessKey, "us-east-1", "iam", time.Now().UTC())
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

func (g *Gateway) syncBucketPoliciesToEmulator(ctx context.Context, inst *emulator.Instance, p *ParsedRequest, sid, accountID string, body []byte) {
	if g.iamStore == nil || inst == nil || accountID == "" {
		return
	}
	buckets := extractBucketPolicySyncTargets(p, body)
	if len(buckets) == 0 {
		return
	}
	client := defaultRoleSyncClient
	if len(inst.CAPEM) > 0 {
		client = g.emulatorClient(inst.ContainerID, inst.CAPEM)
	}
	region := inst.Region
	if region == "" {
		region = p.Region
	}
	if region == "" {
		region = "us-east-1"
	}
	base := strings.TrimRight(inst.BaseURL, "/")

	for _, bucket := range buckets {
		doc, err := g.iamStore.GetResourcePolicy(ctx, sid, fmt.Sprintf("arn:aws:s3::%s:%s", accountID, bucket))
		if err != nil {
			log.Printf("bucket_policy_sync GetResourcePolicy(%s) error: %v", bucket, err)
			continue
		}
		targetURL := base + "/" + url.PathEscape(bucket) + "?policy"
		if doc == nil {
			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL, nil)
			if err != nil {
				log.Printf("bucket_policy_sync NewRequest DELETE(%s) error: %v", bucket, err)
				continue
			}
			SignRequestV4(req, nil, inst.AccessKeyID, inst.SecretAccessKey, region, "s3", time.Now().UTC())
			resp, err := client.Do(req)
			if err != nil {
				log.Printf("bucket_policy_sync DELETE(%s) transport error: %v", bucket, err)
				continue
			}
			respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotFound {
				log.Printf("bucket_policy_sync DELETE(%s) failed: status=%d body=%s", bucket, resp.StatusCode, strings.TrimSpace(string(respBody)))
			}
			continue
		}

		pol := *doc
		if pol.Version == "" {
			pol.Version = "2012-10-17"
		}
		docBytes, err := json.Marshal(pol)
		if err != nil {
			continue
		}
		normDoc := NormalizeAccountID(docBytes, "application/json", accountID, emulatorDefaultAccount)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, bytes.NewReader(normDoc))
		if err != nil {
			log.Printf("bucket_policy_sync NewRequest PUT(%s) error: %v", bucket, err)
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(len(normDoc))
		SignRequestV4(req, normDoc, inst.AccessKeyID, inst.SecretAccessKey, region, "s3", time.Now().UTC())
		resp, err := client.Do(req)
		if err != nil {
			log.Printf("bucket_policy_sync PUT(%s) transport error: %v", bucket, err)
			continue
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			log.Printf("bucket_policy_sync PUT(%s) failed: status=%d body=%s", bucket, resp.StatusCode, strings.TrimSpace(string(respBody)))
		}
	}
}
