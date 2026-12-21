package iam

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

type AccountPasswordPolicy struct {
	MinimumPasswordLength      int  `json:"minimumPasswordLength"`
	RequireSymbols             bool `json:"requireSymbols"`
	RequireNumbers             bool `json:"requireNumbers"`
	RequireUppercaseCharacters bool `json:"requireUppercaseCharacters"`
	RequireLowercaseCharacters bool `json:"requireLowercaseCharacters"`
	AllowUsersToChangePassword bool `json:"allowUsersToChangePassword"`
	ExpirePasswords            bool `json:"expirePasswords"`
	MaxPasswordAge             int  `json:"maxPasswordAge,omitempty"`
	PasswordReusePrevention    int  `json:"passwordReusePrevention,omitempty"`
	HardExpiry                 bool `json:"hardExpiry"`
}

type storedCredentialReport struct {
	GeneratedTime string `json:"generatedTime"`
	CSV           string `json:"csv"`
}

func (s *Store) putIAMExtra(ctx context.Context, sid, acct, kind, id string, val any) error {
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.DB().ExecContext(ctx, `
		INSERT INTO extra_services_resources (session_id, account_id, region, kind, id, data_json, updated_at)
		VALUES (?, ?, 'global', ?, ?, ?, ?)
		ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET
			data_json=excluded.data_json,
			updated_at=excluded.updated_at`,
		sid, acct, kind, id, string(raw), now,
	)
	return err
}

func (s *Store) getIAMExtra(ctx context.Context, sid, acct, kind, id string, out any) (bool, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx, `
		SELECT data_json FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region='global' AND kind=? AND id=?`,
		sid, acct, kind, id,
	).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func (s *Store) deleteIAMExtra(ctx context.Context, sid, acct, kind, id string) (int64, error) {
	res, err := s.db.DB().ExecContext(ctx, `
		DELETE FROM extra_services_resources
		WHERE session_id=? AND account_id=? AND region='global' AND kind=? AND id=?`,
		sid, acct, kind, id,
	)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}

func (s *Service) buildCredentialReportCSV(ctx context.Context, sid, accountID string) (string, string) {
	now := time.Now().UTC().Format(time.RFC3339)
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"user", "arn", "user_creation_time", "password_enabled", "password_last_used",
		"password_last_changed", "password_next_rotation", "mfa_active",
		"access_key_1_active", "access_key_1_last_rotated", "access_key_1_last_used_date",
		"access_key_1_last_used_region", "access_key_1_last_used_service",
		"access_key_2_active", "access_key_2_last_rotated", "access_key_2_last_used_date",
		"access_key_2_last_used_region", "access_key_2_last_used_service",
		"cert_1_active", "cert_1_last_rotated", "cert_2_active", "cert_2_last_rotated",
	})
	_ = cw.Write([]string{
		"<root_account>", fmt.Sprintf("arn:aws:iam::%s:root", accountID), now,
		"not_supported", "no_information", "not_supported", "not_supported", "false",
		"false", "N/A", "N/A", "N/A", "N/A",
		"false", "N/A", "N/A", "N/A", "N/A",
		"false", "N/A", "false", "N/A",
	})
	users, _ := s.store.ListPrincipalsByAccount(ctx, sid, accountID, "user")
	sort.Slice(users, func(i, j int) bool { return users[i].Name < users[j].Name })
	for _, u := range users {
		ak1Active, ak1Rot := "false", "N/A"
		ak2Active, ak2Rot := "false", "N/A"
		if len(u.AccessKeys) > 0 {
			ak1Active = strconv.FormatBool(strings.EqualFold(u.AccessKeys[0].Status, "Active"))
			ak1Rot = u.AccessKeys[0].CreatedAt
		}
		if len(u.AccessKeys) > 1 {
			ak2Active = strconv.FormatBool(strings.EqualFold(u.AccessKeys[1].Status, "Active"))
			ak2Rot = u.AccessKeys[1].CreatedAt
		}
		_ = cw.Write([]string{
			u.Name, u.ARN, now, "false", "no_information", "N/A", "N/A", "false",
			ak1Active, ak1Rot, "N/A", "N/A", "N/A",
			ak2Active, ak2Rot, "N/A", "N/A", "N/A",
			"false", "N/A", "false", "N/A",
		})
	}
	cw.Flush()
	return buf.String(), now
}

func (s *Service) serveAccountExtras(w http.ResponseWriter, r *http.Request, sid, accountID, action string) bool {
	ctx := r.Context()
	f := r.Form
	parseBool := func(k string) bool {
		return strings.EqualFold(f.Get(k), "true")
	}

	switch action {
	case "GenerateCredentialReport":
		csvData, ts := s.buildCredentialReportCSV(ctx, sid, accountID)
		rec := storedCredentialReport{GeneratedTime: ts, CSV: csvData}
		if err := s.store.putIAMExtra(ctx, sid, accountID, "iam_credential_report", "default", rec); err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<GenerateCredentialReportResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GenerateCredentialReportResult><State>COMPLETE</State><Description>No report exists. Starting a new report generation task</Description></GenerateCredentialReportResult></GenerateCredentialReportResponse>`)
		return true

	case "GetCredentialReport":
		var rec storedCredentialReport
		ok, _ := s.store.getIAMExtra(ctx, sid, accountID, "iam_credential_report", "default", &rec)
		if !ok {
			writeIAMError(w, http.StatusGone, "ReportNotPresent", "Report does not exist. Generate a credential report first.")
			return true
		}
		b64 := base64.StdEncoding.EncodeToString([]byte(rec.CSV))
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetCredentialReportResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetCredentialReportResult><Content>%s</Content><ReportFormat>text/csv</ReportFormat><GeneratedTime>%s</GeneratedTime></GetCredentialReportResult></GetCredentialReportResponse>`, xmlEscape(b64), xmlEscape(rec.GeneratedTime)))
		return true

	case "UpdateAccountPasswordPolicy":
		minLen := 8
		if v := strings.TrimSpace(f.Get("MinimumPasswordLength")); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 6 || n > 128 {
				writeIAMError(w, http.StatusBadRequest, "ValidationError", "MinimumPasswordLength must be between 6 and 128")
				return true
			}
			minLen = n
		}
		maxAge := 0
		expire := false
		if v := strings.TrimSpace(f.Get("MaxPasswordAge")); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				maxAge = n
				expire = true
			}
		}
		reuse := 0
		if v := strings.TrimSpace(f.Get("PasswordReusePrevention")); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				reuse = n
			}
		}
		pol := AccountPasswordPolicy{
			MinimumPasswordLength:      minLen,
			RequireSymbols:             parseBool("RequireSymbols"),
			RequireNumbers:             parseBool("RequireNumbers"),
			RequireUppercaseCharacters: parseBool("RequireUppercaseCharacters"),
			RequireLowercaseCharacters: parseBool("RequireLowercaseCharacters"),
			AllowUsersToChangePassword: parseBool("AllowUsersToChangePassword"),
			ExpirePasswords:            expire,
			MaxPasswordAge:             maxAge,
			PasswordReusePrevention:    reuse,
			HardExpiry:                 parseBool("HardExpiry"),
		}
		if err := s.store.putIAMExtra(ctx, sid, accountID, "iam_password_policy", "default", pol); err != nil {
			writeIAMError(w, http.StatusInternalServerError, "ServiceFailure", err.Error())
			return true
		}
		writeXML(w, http.StatusOK, `<UpdateAccountPasswordPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true

	case "GetAccountPasswordPolicy":
		var pol AccountPasswordPolicy
		ok, _ := s.store.getIAMExtra(ctx, sid, accountID, "iam_password_policy", "default", &pol)
		if !ok {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "The Password Policy with domain name "+accountID+" cannot be found.")
			return true
		}
		extra := ""
		if pol.MaxPasswordAge > 0 {
			extra += fmt.Sprintf("<MaxPasswordAge>%d</MaxPasswordAge>", pol.MaxPasswordAge)
		}
		if pol.PasswordReusePrevention > 0 {
			extra += fmt.Sprintf("<PasswordReusePrevention>%d</PasswordReusePrevention>", pol.PasswordReusePrevention)
		}
		writeXML(w, http.StatusOK, fmt.Sprintf(`<GetAccountPasswordPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"><GetAccountPasswordPolicyResult><PasswordPolicy><MinimumPasswordLength>%d</MinimumPasswordLength><RequireSymbols>%t</RequireSymbols><RequireNumbers>%t</RequireNumbers><RequireUppercaseCharacters>%t</RequireUppercaseCharacters><RequireLowercaseCharacters>%t</RequireLowercaseCharacters><AllowUsersToChangePassword>%t</AllowUsersToChangePassword><ExpirePasswords>%t</ExpirePasswords>%s<HardExpiry>%t</HardExpiry></PasswordPolicy></GetAccountPasswordPolicyResult></GetAccountPasswordPolicyResponse>`,
			pol.MinimumPasswordLength, pol.RequireSymbols, pol.RequireNumbers, pol.RequireUppercaseCharacters, pol.RequireLowercaseCharacters, pol.AllowUsersToChangePassword, pol.ExpirePasswords, extra, pol.HardExpiry))
		return true

	case "DeleteAccountPasswordPolicy":
		n, _ := s.store.deleteIAMExtra(ctx, sid, accountID, "iam_password_policy", "default")
		if n == 0 {
			writeIAMError(w, http.StatusNotFound, "NoSuchEntity", "The Password Policy with domain name "+accountID+" cannot be found.")
			return true
		}
		writeXML(w, http.StatusOK, `<DeleteAccountPasswordPolicyResponse xmlns="https://iam.amazonaws.com/doc/2010-05-08/"/>`)
		return true
	}
	return false
}
