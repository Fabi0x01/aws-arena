package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ScheduleMatchesTime evaluates AWS Backup cron(...) and rate(...) expressions against now (UTC).
func ScheduleMatchesTime(expr string, now time.Time) bool {
	now = now.UTC()
	e := strings.TrimSpace(expr)
	if e == "" {
		return false
	}
	lower := strings.ToLower(e)
	if strings.HasPrefix(lower, "rate(") && strings.HasSuffix(e, ")") {
		inner := strings.TrimSpace(e[5 : len(e)-1])
		parts := strings.Fields(inner)
		if len(parts) != 2 {
			return false
		}
		n, err := strconv.Atoi(parts[0])
		if err != nil || n <= 0 {
			return false
		}
		unit := strings.ToLower(parts[1])
		switch {
		case strings.HasPrefix(unit, "minute"):
			return now.Minute()%n == 0
		case strings.HasPrefix(unit, "hour"):
			return now.Minute() == 0 && now.Hour()%n == 0
		case strings.HasPrefix(unit, "day"):
			return now.Hour() == 0 && now.Minute() == 0 && now.YearDay()%n == 0
		default:
			return false
		}
	}
	if strings.HasPrefix(lower, "cron(") && strings.HasSuffix(e, ")") {
		inner := strings.TrimSpace(e[5 : len(e)-1])
		fields := strings.Fields(inner)
		if len(fields) != 6 {
			return false
		}
		if !matchCronField(fields[0], now.Minute(), 0, 59) {
			return false
		}
		if !matchCronField(fields[1], now.Hour(), 0, 23) {
			return false
		}
		if fields[2] != "?" && !matchCronField(fields[2], now.Day(), 1, 31) {
			return false
		}
		if !matchCronField(fields[3], int(now.Month()), 1, 12) {
			return false
		}
		awsDOW := int(now.Weekday()) + 1 // AWS cron: 1=SUN..7=SAT
		if fields[4] != "?" && !matchCronField(fields[4], awsDOW, 1, 7) {
			return false
		}
		if !matchCronField(fields[5], now.Year(), 1970, 2199) {
			return false
		}
		return true
	}
	return false
}

func matchCronField(field string, val, minVal, maxVal int) bool {
	if field == "*" || field == "?" {
		return true
	}
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if strings.Contains(part, "/") {
			baseStep := strings.SplitN(part, "/", 2)
			step, err := strconv.Atoi(baseStep[1])
			if err != nil || step <= 0 {
				continue
			}
			base := minVal
			if baseStep[0] != "*" {
				b, bErr := strconv.Atoi(baseStep[0])
				if bErr != nil {
					continue
				}
				base = b
			}
			if val >= base && val <= maxVal && (val-base)%step == 0 {
				return true
			}
			continue
		}
		if n, err := strconv.Atoi(part); err == nil && n == val {
			return true
		}
	}
	return false
}

// RunDuePlans checks every stored backup plan across sessions and triggers real backup jobs
// for rules whose ScheduleExpression matches now (deduplicated per minute bucket).
func (s *Service) RunDuePlans(ctx context.Context, now time.Time) int {
	if s == nil || s.db == nil {
		return 0
	}
	now = now.UTC()
	bucket := now.Format("200601021504")
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT session_id, account_id, region, id, data_json FROM backup_resources WHERE kind=?`, kindPlan)
	if err != nil {
		return 0
	}
	type planRow struct {
		sid, acct, reg, id, raw string
	}
	var plans []planRow
	for rows.Next() {
		var r planRow
		if rows.Scan(&r.sid, &r.acct, &r.reg, &r.id, &r.raw) == nil {
			plans = append(plans, r)
		}
	}
	_ = rows.Close()

	triggered := 0
	for _, pr := range plans {
		s.mu.RLock()
		isStopped := s.stopped[pr.sid]
		s.mu.RUnlock()
		if isStopped {
			continue
		}
		var pl Plan
		if json.Unmarshal([]byte(pr.raw), &pl) != nil || pl.BackupPlan == nil {
			continue
		}
		rules, _ := pl.BackupPlan["Rules"].([]any)
		if len(rules) == 0 {
			continue
		}
		sels := listTyped[Selection](ctx, s, pr.sid, pr.acct, pr.reg, kindSelection)
		for _, rawRule := range rules {
			rm, _ := rawRule.(map[string]any)
			if rm == nil {
				continue
			}
			expr, _ := rm["ScheduleExpression"].(string)
			ruleName, _ := rm["RuleName"].(string)
			vaultName, _ := rm["TargetBackupVaultName"].(string)
			if vaultName == "" || !ScheduleMatchesTime(expr, now) {
				continue
			}
			dedupKey := fmt.Sprintf("%s|%s|%s|%s", pr.sid, pl.BackupPlanId, ruleName, bucket)
			s.mu.Lock()
			if s.fired == nil {
				s.fired = map[string]bool{}
			}
			already := s.fired[dedupKey]
			if !already {
				s.fired[dedupKey] = true
			}
			s.mu.Unlock()
			if already {
				continue
			}
			var v Vault
			if ok, _ := s.get(ctx, pr.sid, pr.acct, pr.reg, kindVault, vaultName, &v); !ok {
				continue
			}
			for _, sel := range sels {
				if sel.BackupPlanId != pl.BackupPlanId {
					continue
				}
				resList, _ := sel.BackupSelection["Resources"].([]any)
				for _, resRaw := range resList {
					resARN, _ := resRaw.(string)
					if resARN == "" {
						continue
					}
					if s.startBackupInternal(ctx, pr.sid, pr.acct, pr.reg, v, resARN, sel.IamRoleArn) {
						triggered++
					}
				}
			}
		}
	}
	return triggered
}

func (s *Service) startBackupInternal(ctx context.Context, sid, acct, reg string, v Vault, resourceARN, iamRoleARN string) bool {
	jobID := randID(8)
	rpID := randID(8)
	now := float64(time.Now().UTC().Unix())
	rType := resourceTypeFromARN(resourceARN)
	rpARN := fmt.Sprintf("arn:aws:backup:%s:%s:recovery-point:%s", reg, acct, rpID)
	sizeBytes, artPath, extRef, errMsg := s.captureResourceBackup(ctx, sid, acct, reg, rpID, rType, resourceARN)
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
		ResourceArn:       resourceARN,
		ResourceType:      rType,
		IamRoleArn:        iamRoleARN,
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
			ResourceArn:       resourceARN,
			ResourceType:      rType,
			Status:            "COMPLETED",
			BackupSizeInBytes: sizeBytes,
			CreationDate:      now,
			CompletionDate:    doneAt,
			IamRoleArn:        iamRoleARN,
			ArtifactPath:      artPath,
			ExternalRef:       extRef,
		}
		_ = s.put(ctx, sid, acct, reg, kindRecoveryPoint, rpID, rp)
		return true
	}
	return false
}

// StartScheduler starts a background 1-minute ticker invoking RunDuePlans until ctx is canceled.
func (s *Service) StartScheduler(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case t := <-ticker.C:
				s.RunDuePlans(ctx, t)
			}
		}
	}()
}
