package gateway

import (
	"bytes"
	"context"
	"encoding/json"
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
