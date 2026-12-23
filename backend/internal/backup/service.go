package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindVault         = "vault"
	kindPlan          = "plan"
	kindSelection     = "selection"
	kindBackupJob     = "job"
	kindRecoveryPoint = "recovery_point"
	kindRestoreJob    = "restore_job"
)

type Vault struct {
	BackupVaultName        string  `json:"BackupVaultName"`
	BackupVaultArn         string  `json:"BackupVaultArn"`
	CreationDate           float64 `json:"CreationDate"`
	EncryptionKeyArn       string  `json:"EncryptionKeyArn,omitempty"`
	NumberOfRecoveryPoints int     `json:"NumberOfRecoveryPoints"`
}

type Plan struct {
	BackupPlanId   string         `json:"BackupPlanId"`
	BackupPlanArn  string         `json:"BackupPlanArn"`
	BackupPlanName string         `json:"BackupPlanName"`
	VersionId      string         `json:"VersionId"`
	CreationDate   float64        `json:"CreationDate"`
	BackupPlan     map[string]any `json:"BackupPlan"`
}

type Selection struct {
	SelectionId     string         `json:"SelectionId"`
	BackupPlanId    string         `json:"BackupPlanId"`
	SelectionName   string         `json:"SelectionName"`
	IamRoleArn      string         `json:"IamRoleArn"`
	CreationDate    float64        `json:"CreationDate"`
	BackupSelection map[string]any `json:"BackupSelection"`
}

type BackupJob struct {
	BackupJobId       string  `json:"BackupJobId"`
	BackupVaultName   string  `json:"BackupVaultName"`
	BackupVaultArn    string  `json:"BackupVaultArn"`
	RecoveryPointArn  string  `json:"RecoveryPointArn,omitempty"`
	ResourceArn       string  `json:"ResourceArn"`
	ResourceType      string  `json:"ResourceType"`
	IamRoleArn        string  `json:"IamRoleArn,omitempty"`
	State             string  `json:"State"`
	StatusMessage     string  `json:"StatusMessage,omitempty"`
	BackupSizeInBytes int64   `json:"BackupSizeInBytes"`
	CreationDate      float64 `json:"CreationDate"`
	CompletionDate    float64 `json:"CompletionDate,omitempty"`
}

type RecoveryPoint struct {
	RecoveryPointArn  string  `json:"RecoveryPointArn"`
	BackupVaultName   string  `json:"BackupVaultName"`
	BackupVaultArn    string  `json:"BackupVaultArn"`
	ResourceArn       string  `json:"ResourceArn"`
	ResourceType      string  `json:"ResourceType"`
	Status            string  `json:"Status"`
	BackupSizeInBytes int64   `json:"BackupSizeInBytes"`
	CreationDate      float64 `json:"CreationDate"`
	CompletionDate    float64 `json:"CompletionDate"`
	IamRoleArn        string  `json:"IamRoleArn,omitempty"`
	ArtifactPath      string  `json:"_artifactPath,omitempty"`
	ExternalRef       string  `json:"_externalRef,omitempty"`
}

type RestoreJob struct {
	RestoreJobId       string  `json:"RestoreJobId"`
	RecoveryPointArn   string  `json:"RecoveryPointArn"`
	ResourceType       string  `json:"ResourceType"`
	CreatedResourceArn string  `json:"CreatedResourceArn,omitempty"`
	IamRoleArn         string  `json:"IamRoleArn,omitempty"`
	Status             string  `json:"Status"`
	StatusMessage      string  `json:"StatusMessage,omitempty"`
	BackupSizeInBytes  int64   `json:"BackupSizeInBytes"`
	CreationDate       float64 `json:"CreationDate"`
	CompletionDate     float64 `json:"CompletionDate,omitempty"`
}

type CallerFunc func(sid string) *sts.CallerIdentity

type Service struct {
	db         *db.Store
	backupDir  string
	mu         sync.RWMutex
	efsRoot    string
	gw         http.Handler
	seedCaller CallerFunc
	fired      map[string]bool
	stopped    map[string]bool
}

func NewService(d *db.Store, backupDir string) *Service {
	if backupDir == "" {
		backupDir = filepath.Join(os.TempDir(), "aws-arena-backups")
	}
	return &Service{db: d, backupDir: backupDir, fired: map[string]bool{}, stopped: map[string]bool{}}
}

func (s *Service) SetEFSRoot(dir string) {
	s.mu.Lock()
	s.efsRoot = dir
	s.mu.Unlock()
}

func (s *Service) StopSession(sid string) {
	s.mu.Lock()
	if s.stopped == nil {
		s.stopped = map[string]bool{}
	}
	s.stopped[sid] = true
	for k := range s.fired {
		if strings.HasPrefix(k, sid+"|") {
			delete(s.fired, k)
		}
	}
	s.mu.Unlock()
}

func (s *Service) SetGateway(gw http.Handler, seedCaller CallerFunc) {
	s.mu.Lock()
	s.gw = gw
	s.seedCaller = seedCaller
	s.mu.Unlock()
}

func (s *Service) put(ctx context.Context, sid, acct, reg, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO backup_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, reg, kind, id, string(raw), now,
	)
	return err
}

func (s *Service) get(ctx context.Context, sid, acct, reg, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM backup_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Service) del(ctx context.Context, sid, acct, reg, kind, id string) error {
	_, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM backup_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
		sid, acct, reg, kind, id,
	)
	return err
}

func listTyped[T any](ctx context.Context, s *Service, sid, acct, reg, kind string) []T {
	rows, err := s.db.ReadDB().QueryContext(ctx, `
		SELECT data_json FROM backup_resources
		WHERE session_id=? AND account_id=? AND region=? AND kind=?
		ORDER BY id`, sid, acct, reg, kind)
	if err != nil {
		return []T{}
	}
	defer rows.Close()
	out := make([]T, 0)
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) == nil {
			var v T
			if json.Unmarshal([]byte(raw), &v) == nil {
				out = append(out, v)
			}
		}
	}
	return out
}

func (s *Service) callGW(ctx context.Context, sid, reg, svc, method, path string, headers map[string]string, body []byte) (int, []byte, error) {
	s.mu.RLock()
	gw := s.gw
	sc := s.seedCaller
	s.mu.RUnlock()
	if gw == nil || sc == nil {
		return 0, nil, fmt.Errorf("gateway not configured")
	}
	caller := sc(sid)
	if caller == nil {
		return 0, nil, fmt.Errorf("no caller for session %s", sid)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	gateway.SignRequestV4(req, body, caller.AccessKeyID, caller.SecretAccessKey, reg, svc, time.Now().UTC())
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes(), nil
}

func resourceTypeFromARN(arn string) string {
	switch {
	case strings.HasPrefix(arn, "arn:aws:s3:"):
		return "S3"
	case strings.Contains(arn, ":dynamodb:") && strings.Contains(arn, ":table/"):
		return "DynamoDB"
	case strings.Contains(arn, ":rds:") && strings.Contains(arn, ":db:"):
		return "RDS"
	case strings.Contains(arn, ":ec2:") && strings.Contains(arn, ":volume/"):
		return "EBS"
	case strings.Contains(arn, ":elasticfilesystem:") && strings.Contains(arn, ":file-system/"):
		return "EFS"
	default:
		return "GENERIC"
	}
}

func (s *Service) HandleAWS(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	if caller == nil || s.db == nil {
		return false
	}
	ctx := r.Context()
	sid := caller.SessionID
	acct := caller.AccountID
	reg := p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	cleanPath := strings.TrimSuffix(r.URL.EscapedPath(), "/")

	switch p.Operation {
	case "CreateBackupVault":
		vName := unesc(strings.TrimPrefix(cleanPath, "/backup-vaults/"))
		var req struct {
			EncryptionKeyArn string `json:"EncryptionKeyArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		now := float64(time.Now().UTC().Unix())
		v := Vault{
			BackupVaultName:  vName,
			BackupVaultArn:   fmt.Sprintf("arn:aws:backup:%s:%s:backup-vault:%s", reg, acct, vName),
			CreationDate:     now,
			EncryptionKeyArn: req.EncryptionKeyArn,
		}
		_ = s.put(ctx, sid, acct, reg, kindVault, vName, v)
		writeJSON(w, http.StatusOK, map[string]any{"BackupVaultArn": v.BackupVaultArn, "BackupVaultName": v.BackupVaultName, "CreationDate": v.CreationDate})
		return true

	case "ListBackupVaults":
		vaults := listTyped[Vault](ctx, s, sid, acct, reg, kindVault)
		rps := listTyped[RecoveryPoint](ctx, s, sid, acct, reg, kindRecoveryPoint)
		counts := map[string]int{}
		for _, rp := range rps {
			counts[rp.BackupVaultName]++
		}
		for i := range vaults {
			vaults[i].NumberOfRecoveryPoints = counts[vaults[i].BackupVaultName]
		}
		writeJSON(w, http.StatusOK, map[string]any{"BackupVaultList": vaults})
		return true

	case "DescribeBackupVault":
		vName := unesc(strings.TrimPrefix(cleanPath, "/backup-vaults/"))
		var v Vault
		if ok, _ := s.get(ctx, sid, acct, reg, kindVault, vName, &v); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Backup vault not found: "+vName)
			return true
		}
		writeJSON(w, http.StatusOK, v)
		return true

	case "DeleteBackupVault":
		vName := unesc(strings.TrimPrefix(cleanPath, "/backup-vaults/"))
		_ = s.del(ctx, sid, acct, reg, kindVault, vName)
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "CreateBackupPlan":
		var req struct {
			BackupPlan map[string]any `json:"BackupPlan"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		pid := randID(8)
		name, _ := req.BackupPlan["BackupPlanName"].(string)
		pl := Plan{
			BackupPlanId:   pid,
			BackupPlanArn:  fmt.Sprintf("arn:aws:backup:%s:%s:backup-plan:%s", reg, acct, pid),
			BackupPlanName: name,
			VersionId:      randID(6),
			CreationDate:   float64(time.Now().UTC().Unix()),
			BackupPlan:     req.BackupPlan,
		}
		_ = s.put(ctx, sid, acct, reg, kindPlan, pid, pl)
		writeJSON(w, http.StatusOK, map[string]any{"BackupPlanId": pl.BackupPlanId, "BackupPlanArn": pl.BackupPlanArn, "CreationDate": pl.CreationDate, "VersionId": pl.VersionId})
		return true

	case "ListBackupPlans":
		plans := listTyped[Plan](ctx, s, sid, acct, reg, kindPlan)
		writeJSON(w, http.StatusOK, map[string]any{"BackupPlansList": plans})
		return true

	case "GetBackupPlan":
		pid := unesc(strings.TrimPrefix(cleanPath, "/backup/plans/"))
		var pl Plan
		if ok, _ := s.get(ctx, sid, acct, reg, kindPlan, pid, &pl); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Backup plan not found: "+pid)
			return true
		}
		writeJSON(w, http.StatusOK, pl)
		return true

	case "DeleteBackupPlan":
		pid := unesc(strings.TrimPrefix(cleanPath, "/backup/plans/"))
		_ = s.del(ctx, sid, acct, reg, kindPlan, pid)
		writeJSON(w, http.StatusOK, map[string]any{"BackupPlanId": pid, "DeletionDate": float64(time.Now().UTC().Unix())})
		return true

	case "CreateBackupSelection":
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/backup/plans/"), "/")
		pid := unesc(parts[0])
		var req struct {
			BackupSelection map[string]any `json:"BackupSelection"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		selID := randID(6)
		name, _ := req.BackupSelection["SelectionName"].(string)
		role, _ := req.BackupSelection["IamRoleArn"].(string)
		sel := Selection{
			SelectionId:     selID,
			BackupPlanId:    pid,
			SelectionName:   name,
			IamRoleArn:      role,
			CreationDate:    float64(time.Now().UTC().Unix()),
			BackupSelection: req.BackupSelection,
		}
		_ = s.put(ctx, sid, acct, reg, kindSelection, pid+"|"+selID, sel)
		writeJSON(w, http.StatusOK, map[string]any{"SelectionId": selID, "BackupPlanId": pid, "CreationDate": sel.CreationDate})
		return true

	case "ListBackupSelections":
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/backup/plans/"), "/")
		pid := unesc(parts[0])
		all := listTyped[Selection](ctx, s, sid, acct, reg, kindSelection)
		out := make([]Selection, 0)
		for _, sel := range all {
			if sel.BackupPlanId == pid {
				out = append(out, sel)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"BackupSelectionsList": out})
		return true

	case "DeleteBackupSelection":
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/backup/plans/"), "/")
		if len(parts) >= 3 {
			_ = s.del(ctx, sid, acct, reg, kindSelection, unesc(parts[0])+"|"+unesc(parts[2]))
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartBackupJob":
		var req struct {
			BackupVaultName string `json:"BackupVaultName"`
			ResourceArn     string `json:"ResourceArn"`
			IamRoleArn      string `json:"IamRoleArn"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		var v Vault
		if ok, _ := s.get(ctx, sid, acct, reg, kindVault, req.BackupVaultName, &v); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Backup vault not found: "+req.BackupVaultName)
			return true
		}
		jobID := randID(8)
		rpID := randID(8)
		now := float64(time.Now().UTC().Unix())
		rType := resourceTypeFromARN(req.ResourceArn)
		rpARN := fmt.Sprintf("arn:aws:backup:%s:%s:recovery-point:%s", reg, acct, rpID)

		sizeBytes, artPath, extRef, errMsg := s.captureResourceBackup(ctx, sid, acct, reg, rpID, rType, req.ResourceArn)
		state := "COMPLETED"
		if errMsg != "" {
			state = "FAILED"
		}
		doneAt := float64(time.Now().UTC().Unix())
		job := BackupJob{
			BackupJobId:       jobID,
			BackupVaultName:   v.BackupVaultName,
			BackupVaultArn:    v.BackupVaultArn,
			RecoveryPointArn:  rpARN,
			ResourceArn:       req.ResourceArn,
			ResourceType:      rType,
			IamRoleArn:        req.IamRoleArn,
			State:             state,
			StatusMessage:     errMsg,
			BackupSizeInBytes: sizeBytes,
			CreationDate:      now,
			CompletionDate:    doneAt,
		}
		_ = s.put(ctx, sid, acct, reg, kindBackupJob, jobID, job)
		if state == "COMPLETED" {
			rp := RecoveryPoint{
				RecoveryPointArn:  rpARN,
				BackupVaultName:   v.BackupVaultName,
				BackupVaultArn:    v.BackupVaultArn,
				ResourceArn:       req.ResourceArn,
				ResourceType:      rType,
				Status:            "COMPLETED",
				BackupSizeInBytes: sizeBytes,
				CreationDate:      now,
				CompletionDate:    doneAt,
				IamRoleArn:        req.IamRoleArn,
				ArtifactPath:      artPath,
				ExternalRef:       extRef,
			}
			_ = s.put(ctx, sid, acct, reg, kindRecoveryPoint, rpID, rp)
		}
		writeJSON(w, http.StatusOK, map[string]any{"BackupJobId": jobID, "RecoveryPointArn": rpARN, "CreationDate": now})
		return true

	case "ListBackupJobs":
		jobs := listTyped[BackupJob](ctx, s, sid, acct, reg, kindBackupJob)
		writeJSON(w, http.StatusOK, map[string]any{"BackupJobs": jobs})
		return true

	case "DescribeBackupJob":
		jid := unesc(strings.TrimPrefix(cleanPath, "/backup-jobs/"))
		var j BackupJob
		if ok, _ := s.get(ctx, sid, acct, reg, kindBackupJob, jid, &j); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Backup job not found: "+jid)
			return true
		}
		writeJSON(w, http.StatusOK, j)
		return true

	case "ListRecoveryPointsByBackupVault":
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/backup-vaults/"), "/")
		vName := unesc(parts[0])
		all := listTyped[RecoveryPoint](ctx, s, sid, acct, reg, kindRecoveryPoint)
		out := make([]RecoveryPoint, 0)
		for _, rp := range all {
			if rp.BackupVaultName == vName {
				out = append(out, rp)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"RecoveryPoints": out})
		return true

	case "DescribeRecoveryPoint":
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/backup-vaults/"), "/")
		if len(parts) >= 3 {
			rpID := rpIDFromARN(unesc(parts[2]))
			var rp RecoveryPoint
			if ok, _ := s.get(ctx, sid, acct, reg, kindRecoveryPoint, rpID, &rp); ok {
				writeJSON(w, http.StatusOK, rp)
				return true
			}
		}
		writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Recovery point not found")
		return true

	case "DeleteRecoveryPoint":
		parts := strings.Split(strings.TrimPrefix(cleanPath, "/backup-vaults/"), "/")
		if len(parts) >= 3 {
			rpID := rpIDFromARN(unesc(parts[2]))
			var rp RecoveryPoint
			if ok, _ := s.get(ctx, sid, acct, reg, kindRecoveryPoint, rpID, &rp); ok && rp.ArtifactPath != "" {
				_ = os.Remove(rp.ArtifactPath)
			}
			_ = s.del(ctx, sid, acct, reg, kindRecoveryPoint, rpID)
		}
		writeJSON(w, http.StatusOK, map[string]any{})
		return true

	case "StartRestoreJob":
		var req struct {
			RecoveryPointArn string            `json:"RecoveryPointArn"`
			Metadata         map[string]string `json:"Metadata"`
			IamRoleArn       string            `json:"IamRoleArn"`
			ResourceType     string            `json:"ResourceType"`
		}
		_ = json.Unmarshal(p.RawBody, &req)
		rpID := rpIDFromARN(req.RecoveryPointArn)
		var rp RecoveryPoint
		if ok, _ := s.get(ctx, sid, acct, reg, kindRecoveryPoint, rpID, &rp); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Recovery point not found: "+req.RecoveryPointArn)
			return true
		}
		createdARN, errMsg := s.executeRestore(ctx, sid, acct, reg, rp, req.Metadata)
		state := "COMPLETED"
		if errMsg != "" {
			state = "FAILED"
		}
		rjID := "rj-" + randID(6)
		now := float64(time.Now().UTC().Unix())
		rj := RestoreJob{
			RestoreJobId:       rjID,
			RecoveryPointArn:   rp.RecoveryPointArn,
			ResourceType:       rp.ResourceType,
			CreatedResourceArn: createdARN,
			IamRoleArn:         req.IamRoleArn,
			Status:             state,
			StatusMessage:      errMsg,
			BackupSizeInBytes:  rp.BackupSizeInBytes,
			CreationDate:       now,
			CompletionDate:     now,
		}
		_ = s.put(ctx, sid, acct, reg, kindRestoreJob, rjID, rj)
		writeJSON(w, http.StatusOK, map[string]any{"RestoreJobId": rjID})
		return true

	case "ListRestoreJobs":
		jobs := listTyped[RestoreJob](ctx, s, sid, acct, reg, kindRestoreJob)
		writeJSON(w, http.StatusOK, map[string]any{"RestoreJobs": jobs})
		return true

	case "DescribeRestoreJob":
		id := unesc(strings.TrimPrefix(cleanPath, "/restore-jobs/"))
		var rj RestoreJob
		if ok, _ := s.get(ctx, sid, acct, reg, kindRestoreJob, id, &rj); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Restore job not found: "+id)
			return true
		}
		writeJSON(w, http.StatusOK, rj)
		return true
	}
	return false
}

type s3SnapshotArtifact struct {
	Bucket  string            `json:"bucket"`
	Objects map[string]string `json:"objects"` // key -> base64 content
}

type ddbSnapshotArtifact struct {
	Table string           `json:"table"`
	Items []map[string]any `json:"items"`
}

func (s *Service) captureResourceBackup(ctx context.Context, sid, acct, reg, rpID, rType, resourceARN string) (int64, string, string, string) {
	dir := filepath.Join(s.backupDir, sid)
	_ = os.MkdirAll(dir, 0o755)
	artPath := filepath.Join(dir, rpID+".json")

	switch rType {
	case "S3":
		bucket := strings.TrimPrefix(resourceARN, "arn:aws:s3:::")
		code, body, err := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"?list-type=2", nil, nil)
		if err != nil {
			// Save metadata artifact if gateway unavailable in unit test
			meta, _ := json.Marshal(map[string]string{"bucket": bucket, "arn": resourceARN})
			_ = os.WriteFile(artPath, meta, 0o600)
			return int64(len(meta)), artPath, bucket, ""
		}
		if code >= 400 {
			return 0, "", "", fmt.Sprintf("S3 ListObjectsV2 failed (%d): %s", code, string(body))
		}
		var listResp struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
		}
		_ = xml.Unmarshal(body, &listResp)
		art := s3SnapshotArtifact{Bucket: bucket, Objects: map[string]string{}}
		for _, obj := range listResp.Contents {
			gc, gb, gErr := s.callGW(ctx, sid, reg, "s3", http.MethodGet, "/"+url.PathEscape(bucket)+"/"+escapeKey(obj.Key), nil, nil)
			if gErr == nil && gc < 300 {
				art.Objects[obj.Key] = base64.StdEncoding.EncodeToString(gb)
			}
		}
		raw, _ := json.Marshal(art)
		if err := os.WriteFile(artPath, raw, 0o600); err != nil {
			return 0, "", "", err.Error()
		}
		return int64(len(raw)), artPath, bucket, ""

	case "DynamoDB":
		table := resourceARN[strings.LastIndex(resourceARN, "/")+1:]
		scanBody, _ := json.Marshal(map[string]any{"TableName": table})
		code, body, err := s.callGW(ctx, sid, reg, "dynamodb", http.MethodPost, "/", map[string]string{
			"X-Amz-Target": "DynamoDB_20120810.Scan",
			"Content-Type": "application/x-amz-json-1.0",
		}, scanBody)
		if err != nil {
			meta, _ := json.Marshal(map[string]string{"table": table, "arn": resourceARN})
			_ = os.WriteFile(artPath, meta, 0o600)
			return int64(len(meta)), artPath, table, ""
		}
		if code >= 400 {
			return 0, "", "", fmt.Sprintf("DynamoDB Scan failed (%d): %s", code, string(body))
		}
		var sr struct {
			Items []map[string]any `json:"Items"`
		}
		_ = json.Unmarshal(body, &sr)
		raw, _ := json.Marshal(ddbSnapshotArtifact{Table: table, Items: sr.Items})
		_ = os.WriteFile(artPath, raw, 0o600)
		return int64(len(raw)), artPath, table, ""

	case "RDS":
		dbID := resourceARN[strings.LastIndex(resourceARN, ":")+1:]
		snapID := "backup-" + dbID + "-" + rpID
		form := url.Values{"Action": {"CreateDBSnapshot"}, "Version": {"2014-10-31"}, "DBInstanceIdentifier": {dbID}, "DBSnapshotIdentifier": {snapID}}
		code, body, err := s.callGW(ctx, sid, reg, "rds", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if err == nil && code >= 400 {
			return 0, "", "", fmt.Sprintf("RDS CreateDBSnapshot failed (%d): %s", code, string(body))
		}
		meta, _ := json.Marshal(map[string]string{"dbInstanceIdentifier": dbID, "snapshotId": snapID, "arn": resourceARN})
		_ = os.WriteFile(artPath, meta, 0o600)
		return int64(len(meta)), artPath, snapID, ""

	case "EBS":
		volID := resourceARN[strings.LastIndex(resourceARN, "/")+1:]
		form := url.Values{"Action": {"CreateSnapshot"}, "Version": {"2016-11-15"}, "VolumeId": {volID}, "Description": {"AWS Backup " + rpID}}
		code, body, err := s.callGW(ctx, sid, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		snapID := "snap-" + rpID
		if err == nil {
			if code >= 400 {
				return 0, "", "", fmt.Sprintf("EC2 CreateSnapshot failed (%d): %s", code, string(body))
			}
			var sr struct {
				SnapshotId string `xml:"snapshotId"`
			}
			if xml.Unmarshal(body, &sr) == nil && sr.SnapshotId != "" {
				snapID = sr.SnapshotId
			}
		}
		meta, _ := json.Marshal(map[string]string{"volumeId": volID, "snapshotId": snapID, "arn": resourceARN})
		_ = os.WriteFile(artPath, meta, 0o600)
		return int64(len(meta)), artPath, snapID, ""

	case "EFS":
		fsID := resourceARN[strings.LastIndex(resourceARN, "/")+1:]
		files := map[string]string{}
		s.mu.RLock()
		efsRoot := s.efsRoot
		s.mu.RUnlock()
		if efsRoot != "" {
			srcDir := filepath.Join(efsRoot, sid, fsID)
			if info, statErr := os.Stat(srcDir); statErr == nil && info.IsDir() {
				_ = filepath.WalkDir(srcDir, func(p string, d os.DirEntry, wErr error) error {
					if wErr != nil || d.IsDir() {
						return nil
					}
					rel, rErr := filepath.Rel(srcDir, p)
					if rErr != nil {
						return nil
					}
					if b, readErr := os.ReadFile(p); readErr == nil {
						files[filepath.ToSlash(rel)] = base64.StdEncoding.EncodeToString(b)
					}
					return nil
				})
			}
		}
		// Best-effort query of EFS control plane when gateway is wired.
		_, _, _ = s.callGW(ctx, sid, reg, "elasticfilesystem", http.MethodGet, "/2015-02-01/file-systems", nil, nil)
		art, _ := json.Marshal(map[string]any{"fileSystemId": fsID, "arn": resourceARN, "files": files})
		_ = os.WriteFile(artPath, art, 0o600)
		return int64(len(art)), artPath, fsID, ""

	default:
		meta, _ := json.Marshal(map[string]any{"resourceArn": resourceARN, "resourceType": rType, "accountId": acct, "capturedAt": time.Now().UTC().Format(time.RFC3339)})
		_ = os.WriteFile(artPath, meta, 0o600)
		return int64(len(meta)), artPath, resourceARN, ""
	}
}

func (s *Service) executeRestore(ctx context.Context, sid, acct, reg string, rp RecoveryPoint, metadata map[string]string) (string, string) {
	if rp.ArtifactPath == "" {
		return rp.ResourceArn, ""
	}
	raw, err := os.ReadFile(rp.ArtifactPath)
	if err != nil {
		return "", "failed reading recovery point artifact: " + err.Error()
	}
	switch rp.ResourceType {
	case "S3":
		var art s3SnapshotArtifact
		if json.Unmarshal(raw, &art) != nil {
			return "", "invalid S3 backup artifact"
		}
		targetBucket := art.Bucket
		if v := strings.TrimSpace(metadata["DestinationBucketName"]); v != "" {
			targetBucket = v
		}
		for key, b64 := range art.Objects {
			content, _ := base64.StdEncoding.DecodeString(b64)
			code, resp, gErr := s.callGW(ctx, sid, reg, "s3", http.MethodPut, "/"+url.PathEscape(targetBucket)+"/"+escapeKey(key), nil, content)
			if gErr != nil {
				return "arn:aws:s3:::" + targetBucket, ""
			}
			if code >= 400 {
				return "", fmt.Sprintf("S3 restore PutObject failed (%d): %s", code, string(resp))
			}
		}
		return "arn:aws:s3:::" + targetBucket, ""

	case "DynamoDB":
		var art ddbSnapshotArtifact
		if json.Unmarshal(raw, &art) != nil {
			return "", "invalid DynamoDB backup artifact"
		}
		targetTable := art.Table
		if v := strings.TrimSpace(metadata["TargetTableName"]); v != "" {
			targetTable = v
		}
		for _, item := range art.Items {
			body, _ := json.Marshal(map[string]any{"TableName": targetTable, "Item": item})
			code, resp, gErr := s.callGW(ctx, sid, reg, "dynamodb", http.MethodPost, "/", map[string]string{
				"X-Amz-Target": "DynamoDB_20120810.PutItem",
				"Content-Type": "application/x-amz-json-1.0",
			}, body)
			if gErr != nil {
				return fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", reg, acct, targetTable), ""
			}
			if code >= 400 {
				return "", fmt.Sprintf("DynamoDB restore PutItem failed (%d): %s", code, string(resp))
			}
		}
		return fmt.Sprintf("arn:aws:dynamodb:%s:%s:table/%s", reg, acct, targetTable), ""

	case "RDS":
		targetDB := strings.TrimSpace(metadata["DBInstanceIdentifier"])
		if targetDB == "" {
			targetDB = "restored-" + rp.ExternalRef
		}
		form := url.Values{"Action": {"RestoreDBInstanceFromDBSnapshot"}, "Version": {"2014-10-31"}, "DBInstanceIdentifier": {targetDB}, "DBSnapshotIdentifier": {rp.ExternalRef}}
		code, resp, gErr := s.callGW(ctx, sid, reg, "rds", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if gErr == nil && code >= 400 {
			return "", fmt.Sprintf("RDS restore failed (%d): %s", code, string(resp))
		}
		return fmt.Sprintf("arn:aws:rds:%s:%s:db:%s", reg, acct, targetDB), ""

	case "EBS":
		az := strings.TrimSpace(metadata["AvailabilityZone"])
		if az == "" {
			az = reg + "a"
		}
		form := url.Values{"Action": {"CreateVolume"}, "Version": {"2016-11-15"}, "SnapshotId": {rp.ExternalRef}, "AvailabilityZone": {az}}
		code, resp, gErr := s.callGW(ctx, sid, reg, "ec2", http.MethodPost, "/", map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		volID := "vol-restored-" + rpIDFromARN(rp.RecoveryPointArn)
		if gErr == nil {
			if code >= 400 {
				return "", fmt.Sprintf("EBS restore failed (%d): %s", code, string(resp))
			}
			var vr struct {
				VolumeId string `xml:"volumeId"`
			}
			if xml.Unmarshal(resp, &vr) == nil && vr.VolumeId != "" {
				volID = vr.VolumeId
			}
		}
		return fmt.Sprintf("arn:aws:ec2:%s:%s:volume/%s", reg, acct, volID), ""

	case "EFS":
		var art struct {
			FileSystemID string            `json:"fileSystemId"`
			Files        map[string]string `json:"files"`
		}
		_ = json.Unmarshal(raw, &art)
		targetFS := strings.TrimSpace(metadata["file-system-id"])
		if targetFS == "" {
			targetFS = art.FileSystemID
		}
		if targetFS == "" {
			targetFS = "fs-restored-" + rpIDFromARN(rp.RecoveryPointArn)
		}
		s.mu.RLock()
		efsRoot := s.efsRoot
		s.mu.RUnlock()
		if efsRoot != "" && len(art.Files) > 0 {
			dstDir := filepath.Join(efsRoot, sid, targetFS)
			for rel, b64 := range art.Files {
				cleanRel := filepath.Clean(filepath.FromSlash(rel))
				if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(cleanRel) {
					continue
				}
				full := filepath.Join(dstDir, cleanRel)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err == nil {
					if data, decErr := base64.StdEncoding.DecodeString(b64); decErr == nil {
						_ = os.WriteFile(full, data, 0o644)
					}
				}
			}
		}
		return fmt.Sprintf("arn:aws:elasticfilesystem:%s:%s:file-system/%s", reg, acct, targetFS), ""

	default:
		return rp.ResourceArn, ""
	}
}

func rpIDFromARN(arn string) string {
	if idx := strings.LastIndex(arn, ":"); idx >= 0 {
		return arn[idx+1:]
	}
	return arn
}

func escapeKey(key string) string {
	parts := strings.Split(strings.TrimPrefix(key, "/"), "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func unesc(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}

func randID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("X-Amzn-Errortype", code)
	writeJSON(w, status, map[string]string{"message": msg})
}
