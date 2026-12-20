package lambda

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

func (s *Store) PublishVersion(ctx context.Context, sessionID, accountID, region, fnName string, fn FunctionConfig, zipBytes []byte) (*FunctionConfig, error) {
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var maxV int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM lambda_versions WHERE session_id=? AND account_id=? AND region=? AND function_name=?`,
		sessionID, accountID, region, fnName,
	).Scan(&maxV); err != nil {
		return nil, err
	}
	nextV := maxV + 1
	fn.Version = fmt.Sprintf("%d", nextV)
	fn.FunctionArn = fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s:%d", region, accountID, fnName, nextV)
	fn.LastModified = time.Now().UTC().Format(time.RFC3339)
	raw, err := json.Marshal(fn)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lambda_versions (session_id, account_id, region, function_name, version, data_json, code_zip, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, accountID, region, fnName, nextV, string(raw), zipBytes, fn.LastModified,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &fn, nil
}

func (s *Store) GetVersion(ctx context.Context, sessionID, accountID, region, fnName string, ver int) (*FunctionConfig, []byte, error) {
	var raw string
	var zipBytes []byte
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, code_zip FROM lambda_versions WHERE session_id=? AND account_id=? AND region=? AND function_name=? AND version=?`,
		sessionID, accountID, region, fnName, ver,
	).Scan(&raw, &zipBytes)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var fn FunctionConfig
	if err := json.Unmarshal([]byte(raw), &fn); err != nil {
		return nil, nil, err
	}
	return &fn, zipBytes, nil
}

func (s *Store) ListVersions(ctx context.Context, sessionID, accountID, region, fnName string) ([]FunctionConfig, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM lambda_versions WHERE session_id=? AND account_id=? AND region=? AND function_name=? ORDER BY version ASC`,
		sessionID, accountID, region, fnName,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []FunctionConfig{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var fn FunctionConfig
		if json.Unmarshal([]byte(raw), &fn) == nil {
			out = append(out, fn)
		}
	}
	return out, rows.Err()
}

func (s *Store) PutAlias(ctx context.Context, sessionID, accountID, region, fnName string, a AliasConfig) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO lambda_aliases (session_id, account_id, region, function_name, name, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, region, function_name, name) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sessionID, accountID, region, fnName, a.Name, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) GetAlias(ctx context.Context, sessionID, accountID, region, fnName, aliasName string) (*AliasConfig, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM lambda_aliases WHERE session_id=? AND account_id=? AND region=? AND function_name=? AND name=?`,
		sessionID, accountID, region, fnName, aliasName,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var a AliasConfig
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) ListAliases(ctx context.Context, sessionID, accountID, region, fnName string) ([]AliasConfig, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM lambda_aliases WHERE session_id=? AND account_id=? AND region=? AND function_name=? ORDER BY name`,
		sessionID, accountID, region, fnName,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AliasConfig{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var a AliasConfig
		if json.Unmarshal([]byte(raw), &a) == nil {
			out = append(out, a)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeleteAlias(ctx context.Context, sessionID, accountID, region, fnName, aliasName string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM lambda_aliases WHERE session_id=? AND account_id=? AND region=? AND function_name=? AND name=?`,
		sessionID, accountID, region, fnName, aliasName,
	)
	return err
}

func (s *Store) PutFunctionUrl(ctx context.Context, sessionID, accountID, region, fnName string, cfg FunctionUrlConfig) error {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO lambda_urls (session_id, account_id, region, function_name, url_id, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, region, function_name) DO UPDATE SET url_id=excluded.url_id, data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sessionID, accountID, region, fnName, cfg.URLID, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) GetFunctionUrl(ctx context.Context, sessionID, accountID, region, fnName string) (*FunctionUrlConfig, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM lambda_urls WHERE session_id=? AND account_id=? AND region=? AND function_name=?`,
		sessionID, accountID, region, fnName,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg FunctionUrlConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *Store) GetFunctionUrlByID(ctx context.Context, sessionID, urlID string) (*FunctionUrlConfig, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM lambda_urls WHERE session_id=? AND url_id=?`,
		sessionID, urlID,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg FunctionUrlConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *Store) DeleteFunctionUrl(ctx context.Context, sessionID, accountID, region, fnName string) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM lambda_urls WHERE session_id=? AND account_id=? AND region=? AND function_name=?`,
		sessionID, accountID, region, fnName,
	)
	return err
}

func (s *Store) PublishLayerVersion(ctx context.Context, sessionID, accountID, region, layerName string, lv LayerVersion, zipBytes []byte) (*LayerVersion, error) {
	tx, err := s.db.DB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var maxV int
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version), 0) FROM lambda_layers WHERE session_id=? AND account_id=? AND region=? AND layer_name=?`,
		sessionID, accountID, region, layerName,
	).Scan(&maxV); err != nil {
		return nil, err
	}
	nextV := maxV + 1
	lv.LayerName = layerName
	lv.Version = nextV
	lv.LayerArn = fmt.Sprintf("arn:aws:lambda:%s:%s:layer:%s", region, accountID, layerName)
	lv.LayerVersionArn = fmt.Sprintf("%s:%d", lv.LayerArn, nextV)
	lv.CreatedDate = time.Now().UTC().Format(time.RFC3339)
	raw, err := json.Marshal(lv)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO lambda_layers (session_id, account_id, region, layer_name, version, data_json, code_zip, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, accountID, region, layerName, nextV, string(raw), zipBytes, lv.CreatedDate,
	); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &lv, nil
}

func (s *Store) ListLayerVersions(ctx context.Context, sessionID, accountID, region, layerName string) ([]LayerVersion, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM lambda_layers WHERE session_id=? AND account_id=? AND region=? AND layer_name=? ORDER BY version DESC`,
		sessionID, accountID, region, layerName,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []LayerVersion{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var lv LayerVersion
		if json.Unmarshal([]byte(raw), &lv) == nil {
			out = append(out, lv)
		}
	}
	return out, rows.Err()
}

func (s *Store) ListLayers(ctx context.Context, sessionID, accountID, region string) ([]LayerVersion, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT layer_name, data_json FROM lambda_layers WHERE session_id=? AND account_id=? AND region=? ORDER BY layer_name ASC, version DESC`,
		sessionID, accountID, region,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]bool{}
	out := []LayerVersion{}
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, err
		}
		if seen[name] {
			continue
		}
		var lv LayerVersion
		if json.Unmarshal([]byte(raw), &lv) == nil {
			seen[name] = true
			out = append(out, lv)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetLayerVersion(ctx context.Context, sessionID, accountID, region, layerName string, version int) (*LayerVersion, error) {
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM lambda_layers WHERE session_id=? AND account_id=? AND region=? AND layer_name=? AND version=?`,
		sessionID, accountID, region, layerName, version,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var lv LayerVersion
	if err := json.Unmarshal([]byte(raw), &lv); err != nil {
		return nil, err
	}
	return &lv, nil
}

func (s *Store) DeleteLayerVersion(ctx context.Context, sessionID, accountID, region, layerName string, version int) error {
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM lambda_layers WHERE session_id=? AND account_id=? AND region=? AND layer_name=? AND version=?`,
		sessionID, accountID, region, layerName, version,
	)
	return err
}

func (s *Store) PutTags(ctx context.Context, sessionID, resourceARN string, tags map[string]string) error {
	for k, v := range tags {
		if k == "" {
			continue
		}
		if _, err := s.db.DB().ExecContext(ctx,
			`INSERT INTO lambda_tags (session_id, resource_arn, key, value) VALUES (?, ?, ?, ?)
			 ON CONFLICT(session_id, resource_arn, key) DO UPDATE SET value=excluded.value`,
			sessionID, resourceARN, k, v,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteTags(ctx context.Context, sessionID, resourceARN string, keys []string) error {
	for _, k := range keys {
		if _, err := s.db.DB().ExecContext(ctx, `DELETE FROM lambda_tags WHERE session_id=? AND resource_arn=? AND key=?`, sessionID, resourceARN, k); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ListTags(ctx context.Context, sessionID, resourceARN string) (map[string]string, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx, `SELECT key, value FROM lambda_tags WHERE session_id=? AND resource_arn=? ORDER BY key`, sessionID, resourceARN)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

func (s *Store) GetLayerVersionZip(ctx context.Context, sessionID, accountID, region, layerName string, version int) (*LayerVersion, []byte, error) {
	var raw string
	var zipBytes []byte
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json, code_zip FROM lambda_layers WHERE session_id=? AND account_id=? AND region=? AND layer_name=? AND version=?`,
		sessionID, accountID, region, layerName, version,
	).Scan(&raw, &zipBytes)
	if err == sql.ErrNoRows {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var lv LayerVersion
	if err := json.Unmarshal([]byte(raw), &lv); err != nil {
		return nil, nil, err
	}
	return &lv, zipBytes, nil
}

func parseLayerVersionARN(arn string) (reg, acct, layerName string, ver int, ok bool) {
	parts := strings.Split(arn, ":")
	if len(parts) < 8 || parts[0] != "arn" || parts[2] != "lambda" || parts[5] != "layer" {
		return "", "", "", 0, false
	}
	v, err := strconv.Atoi(parts[7])
	if err != nil || v <= 0 {
		return "", "", "", 0, false
	}
	return parts[3], parts[4], parts[6], v, true
}

func (s *Store) GetLayerVersionByARN(ctx context.Context, sessionID, expectedAccountID, expectedRegion, arn string) (*LayerVersion, []byte, error) {
	reg, acct, layerName, ver, ok := parseLayerVersionARN(arn)
	if !ok {
		return nil, nil, fmt.Errorf("invalid layer version ARN: %s", arn)
	}
	if (expectedAccountID != "" && acct != expectedAccountID) || (expectedRegion != "" && reg != expectedRegion) {
		return nil, nil, fmt.Errorf("cross-account or cross-region layer denied: %s", arn)
	}
	return s.GetLayerVersionZip(ctx, sessionID, acct, reg, layerName, ver)
}

func (s *Store) PutEventInvokeConfig(ctx context.Context, sessionID, accountID, region, fnName, qualifier string, cfg EventInvokeConfig) error {
	if qualifier == "" {
		qualifier = "$LATEST"
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	_, err = s.db.DB().ExecContext(ctx,
		`INSERT INTO lambda_event_invoke_configs (session_id, account_id, region, function_name, qualifier, data_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, account_id, region, function_name, qualifier) DO UPDATE SET data_json=excluded.data_json, updated_at=excluded.updated_at`,
		sessionID, accountID, region, fnName, qualifier, string(raw), time.Now().UTC().Format(time.RFC3339),
	)
	return err
}

func (s *Store) GetEventInvokeConfig(ctx context.Context, sessionID, accountID, region, fnName, qualifier string) (*EventInvokeConfig, error) {
	if qualifier == "" {
		qualifier = "$LATEST"
	}
	var raw string
	err := s.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM lambda_event_invoke_configs WHERE session_id=? AND account_id=? AND region=? AND function_name=? AND qualifier=?`,
		sessionID, accountID, region, fnName, qualifier,
	).Scan(&raw)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg EventInvokeConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *Store) DeleteEventInvokeConfig(ctx context.Context, sessionID, accountID, region, fnName, qualifier string) error {
	if qualifier == "" {
		qualifier = "$LATEST"
	}
	_, err := s.db.DB().ExecContext(ctx,
		`DELETE FROM lambda_event_invoke_configs WHERE session_id=? AND account_id=? AND region=? AND function_name=? AND qualifier=?`,
		sessionID, accountID, region, fnName, qualifier,
	)
	return err
}

func (s *Store) ListEventInvokeConfigs(ctx context.Context, sessionID, accountID, region, fnName string) ([]EventInvokeConfig, error) {
	rows, err := s.db.ReadDB().QueryContext(ctx,
		`SELECT data_json FROM lambda_event_invoke_configs WHERE session_id=? AND account_id=? AND region=? AND function_name=? ORDER BY qualifier`,
		sessionID, accountID, region, fnName,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventInvokeConfig{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var cfg EventInvokeConfig
		if json.Unmarshal([]byte(raw), &cfg) == nil {
			out = append(out, cfg)
		}
	}
	return out, rows.Err()
}

func (s *Store) deleteFunctionChildren(ctx context.Context, sessionID, accountID, region, fnName, fnARN string) {
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM lambda_versions WHERE session_id=? AND account_id=? AND region=? AND function_name=?`, sessionID, accountID, region, fnName)
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM lambda_aliases WHERE session_id=? AND account_id=? AND region=? AND function_name=?`, sessionID, accountID, region, fnName)
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM lambda_urls WHERE session_id=? AND account_id=? AND region=? AND function_name=?`, sessionID, accountID, region, fnName)
	_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM lambda_event_invoke_configs WHERE session_id=? AND account_id=? AND region=? AND function_name=?`, sessionID, accountID, region, fnName)
	if fnARN != "" {
		_, _ = s.db.DB().ExecContext(ctx, `DELETE FROM lambda_tags WHERE session_id=? AND resource_arn=?`, sessionID, fnARN)
	}
}
