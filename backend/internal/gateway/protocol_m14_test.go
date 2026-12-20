package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestClassifyM14Services(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name       string
		svc        string
		method     string
		targetPath string
		headers    map[string]string
		body       string
		wantAction string
		wantARN    string
		wantProto  string
	}{
		{
			name:       "glue create table",
			svc:        "glue",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "AWSGlue.CreateTable", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"DatabaseName":"analytics","TableInput":{"Name":"events"}}`,
			wantAction: "glue:CreateTable",
			wantARN:    "arn:aws:glue:us-east-1:*:table/analytics/events",
			wantProto:  "json-1.1",
		},
		{
			name:       "glue start crawler",
			svc:        "glue",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "AWSGlue.StartCrawler", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"Name":"c1"}`,
			wantAction: "glue:StartCrawler",
			wantARN:    "arn:aws:glue:us-east-1:*:crawler/c1",
			wantProto:  "json-1.1",
		},
		{
			name:       "glue get job",
			svc:        "glue",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "AWSGlue.GetJob", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"JobName":"etl1"}`,
			wantAction: "glue:GetJob",
			wantARN:    "arn:aws:glue:us-east-1:*:job/etl1",
			wantProto:  "json-1.1",
		},
		{
			name:       "athena start query",
			svc:        "athena",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "AmazonAthena.StartQueryExecution", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"QueryString":"SELECT 1","WorkGroup":"wg1"}`,
			wantAction: "athena:StartQueryExecution",
			wantARN:    "arn:aws:athena:us-east-1:*:workgroup/wg1",
			wantProto:  "json-1.1",
		},
		{
			name:       "codecommit get repo",
			svc:        "codecommit",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "CodeCommit_20150413.GetRepository", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"repositoryName":"my-repo"}`,
			wantAction: "codecommit:GetRepository",
			wantARN:    "arn:aws:codecommit:us-east-1:*:my-repo",
			wantProto:  "json-1.1",
		},
		{
			name:       "codebuild start build",
			svc:        "codebuild",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "CodeBuild_20161006.StartBuild", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"projectName":"my-build"}`,
			wantAction: "codebuild:StartBuild",
			wantARN:    "arn:aws:codebuild:us-east-1:*:project/my-build",
			wantProto:  "json-1.1",
		},
		{
			name:       "codepipeline create",
			svc:        "codepipeline",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"X-Amz-Target": "CodePipeline_20150709.CreatePipeline", "Content-Type": "application/x-amz-json-1.1"},
			body:       `{"pipeline":{"name":"my-pipe"}}`,
			wantAction: "codepipeline:CreatePipeline",
			wantARN:    "arn:aws:codepipeline:us-east-1:*:my-pipe",
			wantProto:  "json-1.1",
		},
		{
			name:       "cloudformation create stack",
			svc:        "cloudformation",
			method:     http.MethodPost,
			targetPath: "/",
			headers:    map[string]string{"Content-Type": "application/x-www-form-urlencoded"},
			body:       "Action=CreateStack&Version=2010-05-15&StackName=app-stack",
			wantAction: "cloudformation:CreateStack",
			wantARN:    "arn:aws:cloudformation:us-east-1:*:stack/app-stack/*",
			wantProto:  "query",
		},
		{
			name:       "opensearch create domain",
			svc:        "es",
			method:     http.MethodPost,
			targetPath: "/2021-01-01/opensearch/domain",
			headers:    map[string]string{"Content-Type": "application/json"},
			body:       `{"DomainName":"logs-dom"}`,
			wantAction: "es:CreateDomain",
			wantARN:    "arn:aws:es:us-east-1:*:domain/logs-dom",
			wantProto:  "rest-json",
		},
		{
			name:       "opensearch percent-2f cut",
			svc:        "es",
			method:     http.MethodDelete,
			targetPath: "/2021-01-01/opensearch/domain/prod%2Fextra",
			wantAction: "es:DeleteDomain",
			wantARN:    "arn:aws:es:us-east-1:*:domain/prod",
			wantProto:  "rest-json",
		},
		{
			name:       "backup create vault",
			svc:        "backup",
			method:     http.MethodPut,
			targetPath: "/backup-vaults/main-vault",
			wantAction: "backup:CreateBackupVault",
			wantARN:    "arn:aws:backup:us-east-1:*:backup-vault:main-vault",
			wantProto:  "rest-json",
		},
		{
			name:       "backup percent-2f cut",
			svc:        "backup",
			method:     http.MethodDelete,
			targetPath: "/backup/plans/plan-1%2Ffoo",
			wantAction: "backup:DeleteBackupPlan",
			wantARN:    "arn:aws:backup:us-east-1:*:backup-plan:plan-1",
			wantProto:  "rest-json",
		},
		{
			name:       "efs create mount target",
			svc:        "elasticfilesystem",
			method:     http.MethodPost,
			targetPath: "/2015-02-01/mount-targets",
			headers:    map[string]string{"Content-Type": "application/json"},
			body:       `{"FileSystemId":"fs-1234","SubnetId":"subnet-abc"}`,
			wantAction: "elasticfilesystem:CreateMountTarget",
			wantARN:    "arn:aws:elasticfilesystem:us-east-1:*:file-system/fs-1234",
			wantProto:  "rest-json",
		},
		{
			name:       "efs percent-2f cut",
			svc:        "elasticfilesystem",
			method:     http.MethodDelete,
			targetPath: "/2015-02-01/file-systems/fs-9999%2Fevil",
			wantAction: "elasticfilesystem:DeleteFileSystem",
			wantARN:    "arn:aws:elasticfilesystem:us-east-1:*:file-system/fs-9999",
			wantProto:  "rest-json",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.targetPath, strings.NewReader(tc.body))
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			SignRequestV4(req, []byte(tc.body), "AKIAIOSFODNN7EXAMPLE", "secret", "us-east-1", tc.svc, now)
			p, err := ClassifyRequest(req, []byte(tc.body))
			if err != nil {
				t.Fatalf("ClassifyRequest error: %v", err)
			}
			if p.Action != tc.wantAction || p.Protocol != tc.wantProto {
				t.Fatalf("got action=%q proto=%q, want action=%q proto=%q", p.Action, p.Protocol, tc.wantAction, tc.wantProto)
			}
			found := false
			for _, a := range p.ResourceARNs {
				if a == tc.wantARN {
					found = true
				}
			}
			if !found {
				t.Fatalf("ARNs=%v missing %q", p.ResourceARNs, tc.wantARN)
			}
		})
	}
}
