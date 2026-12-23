package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindGDDetector = "detector"
	kindGDFinding  = "finding"
)

type GDDetector struct {
	DetectorId                 string `json:"detectorId"`
	Status                     string `json:"status"`
	FindingPublishingFrequency string `json:"findingPublishingFrequency,omitempty"`
	CreatedAt                  string `json:"createdAt"`
	AccountID                  string `json:"_accountId,omitempty"`
	Region                     string `json:"_region,omitempty"`
}

type GDFindingService struct {
	Archived       bool   `json:"archived"`
	Count          int    `json:"count"`
	EventFirstSeen string `json:"eventFirstSeen,omitempty"`
	EventLastSeen  string `json:"eventLastSeen,omitempty"`
}

type GDFinding struct {
	Id          string            `json:"id"`
	Arn         string            `json:"arn"`
	AccountId   string            `json:"accountId"`
	Region      string            `json:"region"`
	Type        string            `json:"type"`
	Severity    float64           `json:"severity"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	CreatedAt   string            `json:"createdAt"`
	UpdatedAt   string            `json:"updatedAt"`
	Service     *GDFindingService `json:"service,omitempty"`
	DetectorId  string            `json:"_detectorId,omitempty"`
	Archived    bool              `json:"_archived,omitempty"`
}

type GuardDutyService struct {
	store *Store
}

func NewGuardDutyService(d *db.Store) *GuardDutyService {
	return &GuardDutyService{store: NewStore(d, "guardduty_resources")}
}

// AnalyzeAuditEvent emits GuardDuty findings on suspicious IAM/STS/console actions.
func (s *GuardDutyService) AnalyzeAuditEvent(ctx context.Context, sid, acct, reg, principalARN, svc, op string, allowed bool) {
	if s == nil || s.store == nil {
		return
	}
	var findingType, title string
	var sev float64
	switch {
	case strings.Contains(principalARN, ":root") && svc == "iam" && op == "CreateAccessKey":
		findingType = "Policy:IAMUser/RootCredentialUsage"
		title = "Root user created an access key"
		sev = 8.0
	case !allowed && (op == "AssumeRole" || op == "AttachRolePolicy" || op == "PutUserPolicy" || op == "CreateUser"):
		findingType = "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration"
		title = "Unauthorized privilege escalation attempt: " + svc + ":" + op
		sev = 5.5
	case svc == "cloudtrail" && (op == "StopLogging" || op == "DeleteTrail"):
		findingType = "Stealth:IAMUser/CloudTrailLoggingDisabled"
		title = "CloudTrail logging disabled (" + op + ")"
		sev = 7.5
	case svc == "s3" && (op == "DeletePublicAccessBlock" || op == "DeleteBucketPublicAccessBlock"):
		findingType = "Policy:S3/BucketAnonymousAccessGranted"
		title = "S3 public access block removed"
		sev = 6.5
	case svc == "kms" && op == "ScheduleKeyDeletion":
		findingType = "Impact:KMS/KeyDeletion"
		title = "KMS key deletion scheduled"
		sev = 6.0
	case !allowed && svc == "secretsmanager" && op == "GetSecretValue":
		findingType = "Recon:IAMUser/SecretsAccessDenied"
		title = "Unauthorized secret access attempt"
		sev = 4.5
	default:
		return
	}
	dets, _ := ListTyped[GDDetector](ctx, s.store, sid, acct, reg, kindGDDetector)
	detID := ""
	for _, d := range dets {
		if strings.EqualFold(d.Status, "ENABLED") {
			detID = d.DetectorId
			break
		}
	}
	if detID == "" {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	fid := randHex(16)
	f := GDFinding{
		Id:          fid,
		Arn:         fmt.Sprintf("arn:aws:guardduty:%s:%s:detector/%s/finding/%s", reg, acct, detID, fid),
		AccountId:   acct,
		Region:      reg,
		Type:        findingType,
		Severity:    sev,
		Title:       title,
		Description: fmt.Sprintf("Principal %s invoked %s:%s", principalARN, svc, op),
		CreatedAt:   now,
		UpdatedAt:   now,
		Service:     &GDFindingService{Archived: false, Count: 1, EventFirstSeen: now, EventLastSeen: now},
		DetectorId:  detID,
	}
	_ = s.store.Put(ctx, sid, acct, reg, kindGDFinding, fid, f)
}

func (s *GuardDutyService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	detID := ""
	if len(parts) >= 2 && parts[0] == "detector" {
		detID = parts[1]
	}

	switch p.Operation {
	case "CreateDetector":
		id := randHex(16)
		det := GDDetector{DetectorId: id, Status: "ENABLED", CreatedAt: time.Now().UTC().Format(time.RFC3339), AccountID: acct, Region: reg}
		_ = s.store.Put(ctx, sid, acct, reg, kindGDDetector, id, det)
		writeRESTJSON(w, http.StatusOK, map[string]any{"detectorId": id})
		return true

	case "ListDetectors":
		dets, _ := ListTyped[GDDetector](ctx, s.store, sid, acct, reg, kindGDDetector)
		ids := make([]string, 0, len(dets))
		for _, d := range dets {
			ids = append(ids, d.DetectorId)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"detectorIds": ids})
		return true

	case "GetDetector":
		var det GDDetector
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindGDDetector, detID, &det); !ok {
			writeRESTJSONErr(w, http.StatusNotFound, "BadRequestException", "Detector not found")
			return true
		}
		writeRESTJSON(w, http.StatusOK, det)
		return true

	case "UpdateDetector":
		var req struct {
			Enable                     *bool  `json:"enable"`
			FindingPublishingFrequency string `json:"findingPublishingFrequency"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var det GDDetector
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindGDDetector, detID, &det); !ok {
			writeRESTJSONErr(w, http.StatusNotFound, "BadRequestException", "Detector not found")
			return true
		}
		if req.Enable != nil {
			if *req.Enable {
				det.Status = "ENABLED"
			} else {
				det.Status = "DISABLED"
			}
		}
		if req.FindingPublishingFrequency != "" {
			det.FindingPublishingFrequency = req.FindingPublishingFrequency
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindGDDetector, detID, det)
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "DeleteDetector":
		_ = s.store.Delete(ctx, sid, acct, reg, kindGDDetector, detID)
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateSampleFindings":
		var req struct {
			FindingTypes []string `json:"findingTypes"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		if len(req.FindingTypes) == 0 {
			req.FindingTypes = []string{"Recon:EC2/PortProbeUnprotectedPort"}
		}
		now := time.Now().UTC().Format(time.RFC3339)
		for _, ft := range req.FindingTypes {
			fid := randHex(16)
			f := GDFinding{
				Id: fid, Arn: fmt.Sprintf("arn:aws:guardduty:%s:%s:detector/%s/finding/%s", reg, acct, detID, fid),
				AccountId: acct, Region: reg, Type: ft, Severity: 5.0,
				Title: "Sample finding: " + ft, Description: "Sample GuardDuty finding",
				CreatedAt: now, UpdatedAt: now, DetectorId: detID,
				Service: &GDFindingService{Archived: false, Count: 1, EventFirstSeen: now, EventLastSeen: now},
			}
			_ = s.store.Put(ctx, sid, acct, reg, kindGDFinding, fid, f)
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "ListFindings":
		all, _ := ListTyped[GDFinding](ctx, s.store, sid, acct, reg, kindGDFinding)
		ids := make([]string, 0)
		for _, f := range all {
			if detID == "" || f.DetectorId == detID {
				ids = append(ids, f.Id)
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"findingIds": ids})
		return true

	case "GetFindings":
		var req struct {
			FindingIds []string `json:"findingIds"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		out := make([]GDFinding, 0)
		for _, id := range req.FindingIds {
			var f GDFinding
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindGDFinding, id, &f); ok {
				if f.Service == nil {
					f.Service = &GDFindingService{Archived: f.Archived, Count: 1}
				}
				out = append(out, f)
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"findings": out})
		return true

	case "ArchiveFindings", "UnarchiveFindings":
		archived := p.Operation == "ArchiveFindings"
		var req struct {
			FindingIds []string `json:"findingIds"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		for _, id := range req.FindingIds {
			var f GDFinding
			if ok, _ := s.store.Get(ctx, sid, acct, reg, kindGDFinding, id, &f); ok {
				f.Archived = archived
				if f.Service == nil {
					f.Service = &GDFindingService{Count: 1}
				}
				f.Service.Archived = archived
				f.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				_ = s.store.Put(ctx, sid, acct, reg, kindGDFinding, id, f)
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true
	}
	return false
}
