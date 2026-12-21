package observability

import (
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
	kindBackupVault = "vault"
	kindBackupPlan  = "plan"
	kindBackupJob   = "job"
	kindBackupRP    = "recovery_point"
)

type BackupVault struct {
	BackupVaultName string  `json:"BackupVaultName"`
	BackupVaultArn  string  `json:"BackupVaultArn"`
	CreationDate    float64 `json:"CreationDate"`
}

type BackupPlan struct {
	BackupPlanId  string         `json:"BackupPlanId"`
	BackupPlanArn string         `json:"BackupPlanArn"`
	BackupPlan    map[string]any `json:"BackupPlan"`
	VersionId     string         `json:"VersionId"`
	CreationDate  float64        `json:"CreationDate"`
}

type BackupJob struct {
	BackupJobId      string  `json:"BackupJobId"`
	BackupVaultName  string  `json:"BackupVaultName"`
	ResourceArn      string  `json:"ResourceArn"`
	RecoveryPointArn string  `json:"RecoveryPointArn"`
	State            string  `json:"State"`
	CreationDate     float64 `json:"CreationDate"`
	CompletionDate   float64 `json:"CompletionDate"`
}

type RecoveryPoint struct {
	RecoveryPointArn string  `json:"RecoveryPointArn"`
	BackupVaultName  string  `json:"BackupVaultName"`
	ResourceArn      string  `json:"ResourceArn"`
	Status           string  `json:"Status"`
	CreationDate     float64 `json:"CreationDate"`
}

type BackupService struct {
	store *Store
}

func NewBackupService(d *db.Store) *BackupService {
	return &BackupService{store: NewStore(d, "backup_resources")}
}

func (s *BackupService) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.store == nil {
		return false
	}
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")

	switch p.Operation {
	case "CreateBackupVault":
		name := ""
		if len(parts) >= 2 {
			name = parts[1]
		}
		v := BackupVault{
			BackupVaultName: name,
			BackupVaultArn:  fmt.Sprintf("arn:aws:backup:%s:%s:backup-vault:%s", reg, acct, name),
			CreationDate:    float64(time.Now().UTC().Unix()),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBackupVault, name, v)
		writeRESTJSON(w, http.StatusOK, v)
		return true

	case "DescribeBackupVault":
		name := ""
		if len(parts) >= 2 {
			name = parts[1]
		}
		var v BackupVault
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBackupVault, name, &v); !ok {
			writeRESTJSONErr(w, http.StatusNotFound, "ResourceNotFoundException", "Vault not found")
			return true
		}
		writeRESTJSON(w, http.StatusOK, v)
		return true

	case "ListBackupVaults":
		list, _ := ListTyped[BackupVault](ctx, s.store, sid, acct, reg, kindBackupVault)
		writeRESTJSON(w, http.StatusOK, map[string]any{"BackupVaultList": list})
		return true

	case "DeleteBackupVault":
		if len(parts) >= 2 {
			_ = s.store.Delete(ctx, sid, acct, reg, kindBackupVault, parts[1])
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateBackupPlan":
		var req struct {
			BackupPlan map[string]any `json:"BackupPlan"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		id := randHex(16)
		pl := BackupPlan{
			BackupPlanId:  id,
			BackupPlanArn: fmt.Sprintf("arn:aws:backup:%s:%s:backup-plan:%s", reg, acct, id),
			BackupPlan:    req.BackupPlan,
			VersionId:     randHex(8),
			CreationDate:  float64(time.Now().UTC().Unix()),
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindBackupPlan, id, pl)
		writeRESTJSON(w, http.StatusOK, pl)
		return true

	case "GetBackupPlan":
		id := ""
		if len(parts) >= 3 {
			id = parts[2]
		}
		var pl BackupPlan
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindBackupPlan, id, &pl); !ok {
			writeRESTJSONErr(w, http.StatusNotFound, "ResourceNotFoundException", "Plan not found")
			return true
		}
		writeRESTJSON(w, http.StatusOK, pl)
		return true

	case "ListBackupPlans":
		list, _ := ListTyped[BackupPlan](ctx, s.store, sid, acct, reg, kindBackupPlan)
		writeRESTJSON(w, http.StatusOK, map[string]any{"BackupPlansList": list})
		return true

	case "DeleteBackupPlan":
		if len(parts) >= 3 {
			_ = s.store.Delete(ctx, sid, acct, reg, kindBackupPlan, parts[2])
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartBackupJob":
		var req struct {
			BackupVaultName string `json:"BackupVaultName"`
			ResourceArn     string `json:"ResourceArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		now := float64(time.Now().UTC().Unix())
		jobID := randHex(16)
		rpARN := fmt.Sprintf("arn:aws:backup:%s:%s:recovery-point:%s", reg, acct, randHex(12))
		job := BackupJob{
			BackupJobId:      jobID,
			BackupVaultName:  req.BackupVaultName,
			ResourceArn:      req.ResourceArn,
			RecoveryPointArn: rpARN,
			State:            "COMPLETED",
			CreationDate:     now,
			CompletionDate:   now,
		}
		rp := RecoveryPoint{RecoveryPointArn: rpARN, BackupVaultName: req.BackupVaultName, ResourceArn: req.ResourceArn, Status: "COMPLETED", CreationDate: now}
		_ = s.store.Put(ctx, sid, acct, reg, kindBackupJob, jobID, job)
		_ = s.store.Put(ctx, sid, acct, reg, kindBackupRP, rpARN, rp)
		writeRESTJSON(w, http.StatusOK, job)
		return true

	case "ListBackupJobs":
		list, _ := ListTyped[BackupJob](ctx, s.store, sid, acct, reg, kindBackupJob)
		writeRESTJSON(w, http.StatusOK, map[string]any{"BackupJobs": list})
		return true

	case "ListRecoveryPointsByBackupVault":
		vault := ""
		if len(parts) >= 2 {
			vault = parts[1]
		}
		all, _ := ListTyped[RecoveryPoint](ctx, s.store, sid, acct, reg, kindBackupRP)
		out := make([]RecoveryPoint, 0)
		for _, rp := range all {
			if vault == "" || rp.BackupVaultName == vault {
				out = append(out, rp)
			}
		}
		writeRESTJSON(w, http.StatusOK, map[string]any{"RecoveryPoints": out})
		return true
	}
	return false
}
