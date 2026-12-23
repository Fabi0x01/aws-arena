package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

const kmsAliasStoreKind = "kms_alias"

func isKMSOverlayOp(op string) bool {
	switch op {
	case "CreateAlias", "UpdateAlias", "DeleteAlias", "CreateGrant", "RevokeGrant", "RetireGrant":
		return true
	}
	return false
}

func (g *Gateway) kmsAliasKey(sid, acct, reg, aliasName string) string {
	name := strings.TrimSpace(aliasName)
	if idx := strings.Index(name, ":alias/"); idx >= 0 {
		name = "alias/" + name[idx+len(":alias/"):]
	}
	return sid + "|" + acct + "|" + reg + "|" + name
}

func (g *Gateway) resolveKMSAlias(sid, acct, reg, raw string) string {
	k := g.kmsAliasKey(sid, acct, reg, raw)
	g.mu.RLock()
	if g.kmsAliases != nil {
		if target, ok := g.kmsAliases[k]; ok {
			g.mu.RUnlock()
			return target
		}
	}
	g.mu.RUnlock()
	if g.store != nil {
		aliasName := strings.TrimSpace(raw)
		if idx := strings.Index(aliasName, ":alias/"); idx >= 0 {
			aliasName = "alias/" + aliasName[idx+len(":alias/"):]
		}
		var rawJSON string
		err := g.store.ReadDB().QueryRow(
			`SELECT data_json FROM extra_services_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=? LIMIT 1`,
			sid, acct, reg, kmsAliasStoreKind, aliasName,
		).Scan(&rawJSON)
		if err == nil && rawJSON != "" {
			var rec struct {
				TargetARN string `json:"targetArn"`
			}
			if json.Unmarshal([]byte(rawJSON), &rec) == nil && rec.TargetARN != "" {
				g.mu.Lock()
				if g.kmsAliases == nil {
					g.kmsAliases = make(map[string]string)
				}
				g.kmsAliases[k] = rec.TargetARN
				g.mu.Unlock()
				return rec.TargetARN
			}
		}
	}
	return ""
}

func (g *Gateway) normalizeKMSKeyARN(sid, acct, reg, keyID string) string {
	k := strings.TrimSpace(keyID)
	if k == "" {
		return ""
	}
	if strings.HasPrefix(k, "alias/") || strings.Contains(k, ":alias/") {
		if target := g.resolveKMSAlias(sid, acct, reg, k); target != "" {
			return target
		}
	}
	if strings.HasPrefix(k, "arn:") {
		return k
	}
	return fmt.Sprintf("arn:aws:kms:%s:%s:key/%s", reg, acct, k)
}

func (g *Gateway) applyKMSPostResponse(ctx context.Context, sid, acct string, p *ParsedRequest, respBody []byte) {
	if p == nil || g.iamStore == nil {
		return
	}
	switch p.Operation {
	case "CreateAlias", "UpdateAlias":
		var req struct {
			AliasName   string `json:"AliasName"`
			TargetKeyId string `json:"TargetKeyId"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || req.AliasName == "" || req.TargetKeyId == "" {
			return
		}
		targetARN := g.normalizeKMSKeyARN(sid, acct, p.Region, req.TargetKeyId)
		aliasName := strings.TrimSpace(req.AliasName)
		if idx := strings.Index(aliasName, ":alias/"); idx >= 0 {
			aliasName = "alias/" + aliasName[idx+len(":alias/"):]
		}
		g.mu.Lock()
		if g.kmsAliases == nil {
			g.kmsAliases = make(map[string]string)
		}
		g.kmsAliases[g.kmsAliasKey(sid, acct, p.Region, req.AliasName)] = targetARN
		g.mu.Unlock()
		if g.store != nil {
			recBytes, _ := json.Marshal(map[string]string{"targetArn": targetARN})
			_, _ = g.store.WriteDB().ExecContext(ctx, `
				INSERT INTO extra_services_resources (session_id, account_id, region, kind, id, data_json, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(session_id, account_id, region, kind, id) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
				sid, acct, p.Region, kmsAliasStoreKind, aliasName, string(recBytes), time.Now().UTC().Format(time.RFC3339Nano))
		}

	case "DeleteAlias":
		var req struct {
			AliasName string `json:"AliasName"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || req.AliasName == "" {
			return
		}
		aliasName := strings.TrimSpace(req.AliasName)
		if idx := strings.Index(aliasName, ":alias/"); idx >= 0 {
			aliasName = "alias/" + aliasName[idx+len(":alias/"):]
		}
		g.mu.Lock()
		if g.kmsAliases != nil {
			delete(g.kmsAliases, g.kmsAliasKey(sid, acct, p.Region, req.AliasName))
		}
		g.mu.Unlock()
		if g.store != nil {
			_, _ = g.store.WriteDB().ExecContext(ctx,
				`DELETE FROM extra_services_resources WHERE session_id=? AND account_id=? AND region=? AND kind=? AND id=?`,
				sid, acct, p.Region, kmsAliasStoreKind, aliasName)
		}

	case "CreateGrant":
		var req struct {
			KeyId            string   `json:"KeyId"`
			GranteePrincipal string   `json:"GranteePrincipal"`
			Operations       []string `json:"Operations"`
		}
		var resp struct {
			GrantId string `json:"GrantId"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || req.KeyId == "" || req.GranteePrincipal == "" || len(req.Operations) == 0 {
			return
		}
		_ = json.Unmarshal(respBody, &resp)
		if resp.GrantId == "" {
			return
		}
		keyARN := g.normalizeKMSKeyARN(sid, acct, p.Region, req.KeyId)
		if keyARN == "" {
			return
		}
		actions := make(iam.StringOrSlice, 0, len(req.Operations))
		for _, op := range req.Operations {
			op = strings.TrimSpace(op)
			if op == "" {
				continue
			}
			if !strings.Contains(op, ":") {
				op = "kms:" + op
			}
			actions = append(actions, op)
		}
		if len(actions) == 0 {
			return
		}
		doc, _ := g.iamStore.GetResourcePolicy(ctx, sid, keyARN)
		if doc == nil {
			doc = &iam.PolicyDoc{
				Version: "2012-10-17",
				Statement: []iam.Statement{{
					Effect:    "Allow",
					Principal: map[string]any{"AWS": "arn:aws:iam::" + acct + ":root"},
					Action:    iam.StringOrSlice{"kms:*"},
					Resource:  iam.StringOrSlice{"*"},
				}},
			}
		}
		grantSid := "arena-kms-grant-" + resp.GrantId
		kept := make([]iam.Statement, 0, len(doc.Statement)+1)
		for _, st := range doc.Statement {
			if st.Sid != grantSid {
				kept = append(kept, st)
			}
		}
		kept = append(kept, iam.Statement{
			Sid:       grantSid,
			Effect:    "Allow",
			Principal: map[string]any{"AWS": req.GranteePrincipal},
			Action:    actions,
			Resource:  iam.StringOrSlice{keyARN},
		})
		doc.Statement = kept
		_ = g.iamStore.SetResourcePolicy(ctx, sid, keyARN, *doc)
		if g.eval != nil {
			g.eval.Invalidate(sid)
		}

	case "RevokeGrant", "RetireGrant":
		var req struct {
			KeyId   string `json:"KeyId"`
			GrantId string `json:"GrantId"`
		}
		if json.Unmarshal(p.RawBody, &req) != nil || req.KeyId == "" || req.GrantId == "" {
			return
		}
		keyARN := g.normalizeKMSKeyARN(sid, acct, p.Region, req.KeyId)
		doc, _ := g.iamStore.GetResourcePolicy(ctx, sid, keyARN)
		if doc == nil {
			return
		}
		grantSid := "arena-kms-grant-" + req.GrantId
		kept := make([]iam.Statement, 0, len(doc.Statement))
		changed := false
		for _, st := range doc.Statement {
			if st.Sid == grantSid {
				changed = true
				continue
			}
			kept = append(kept, st)
		}
		if changed {
			doc.Statement = kept
			_ = g.iamStore.SetResourcePolicy(ctx, sid, keyARN, *doc)
			if g.eval != nil {
				g.eval.Invalidate(sid)
			}
		}
	}
}

// normalizeSecretsManagerARN strips the random 6-char suffix AWS Secrets Manager appends to ARNs
// (e.g. arn:aws:secretsmanager:us-east-1:111111111111:secret:db-pass-AbCdEf -> ...:secret:db-pass).
func normalizeSecretsManagerARN(arn string) string {
	const marker = ":secret:"
	idx := strings.Index(arn, marker)
	if !strings.HasPrefix(arn, "arn:aws:secretsmanager:") || idx < 0 {
		return ""
	}
	prefix := arn[:idx+len(marker)]
	rest := arn[idx+len(marker):]
	if len(rest) > 7 && rest[len(rest)-7] == '-' {
		suffix := rest[len(rest)-6:]
		isAlnum := true
		for i := 0; i < len(suffix); i++ {
			c := suffix[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
				isAlnum = false
				break
			}
		}
		if isAlnum {
			return prefix + rest[:len(rest)-7]
		}
	}
	return arn
}
