package rds

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"

	_ "modernc.org/sqlite"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

type dataAPITx struct {
	ID          string
	SessionID   string
	ResourceArn string
	Database    string
	Tx          *sql.Tx
}

type dataAPIParam struct {
	Name  string `json:"name"`
	Value struct {
		StringValue  *string  `json:"stringValue"`
		LongValue    *int64   `json:"longValue"`
		DoubleValue  *float64 `json:"doubleValue"`
		BooleanValue *bool    `json:"booleanValue"`
		IsNull       *bool    `json:"isNull"`
	} `json:"value"`
}

var dataAPIParamRe = regexp.MustCompile(`:([a-zA-Z_][a-zA-Z0-9_]*)`)

func writeDataAPIJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeDataAPIErr(w http.ResponseWriter, code int, errType, msg string) {
	w.Header().Set("X-Amzn-Errortype", errType)
	writeDataAPIJSON(w, code, map[string]string{
		"message": msg,
	})
}

func randTxID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return "tx-" + hex.EncodeToString(b)
}

func formatDataAPIParamLiteral(p dataAPIParam) string {
	if p.Value.IsNull != nil && *p.Value.IsNull {
		return "NULL"
	}
	if p.Value.StringValue != nil {
		return "'" + strings.ReplaceAll(*p.Value.StringValue, "'", "''") + "'"
	}
	if p.Value.LongValue != nil {
		return strconv.FormatInt(*p.Value.LongValue, 10)
	}
	if p.Value.DoubleValue != nil {
		return strconv.FormatFloat(*p.Value.DoubleValue, 'f', -1, 64)
	}
	if p.Value.BooleanValue != nil {
		if *p.Value.BooleanValue {
			return "TRUE"
		}
		return "FALSE"
	}
	return "NULL"
}

func substituteDataAPIParams(query string, params []dataAPIParam) string {
	if len(params) == 0 {
		return query
	}
	vals := make(map[string]string, len(params))
	for _, p := range params {
		if p.Name != "" {
			vals[p.Name] = formatDataAPIParamLiteral(p)
		}
	}
	return dataAPIParamRe.ReplaceAllStringFunc(query, func(m string) string {
		name := m[1:]
		if v, ok := vals[name]; ok {
			return v
		}
		return m
	})
}

func isSelectLikeSQL(q string) bool {
	u := strings.ToUpper(strings.TrimSpace(q))
	for _, p := range []string{"SELECT", "SHOW", "DESCRIBE", "DESC ", "EXPLAIN", "PRAGMA", "VALUES", "WITH "} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return strings.Contains(u, " RETURNING ")
}

var dataAPIEmbedSeq atomic.Uint64

func (s *Service) getDataAPIEmbedDB(sid, resourceArn string) (*sql.DB, error) {
	key := sid + "|" + resourceArn
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	if s.embedDBs == nil {
		s.embedDBs = make(map[string]*sql.DB)
	}
	if dbh, ok := s.embedDBs[key]; ok {
		return dbh, nil
	}
	dsn := fmt.Sprintf("file:rdsdata_%d?mode=memory&cache=shared&_busy_timeout=2000", dataAPIEmbedSeq.Add(1))
	dbh, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	dbh.SetMaxOpenConns(4)
	s.embedDBs[key] = dbh
	return dbh, nil
}

func (s *Service) closeDataAPIResourcesForSession(sid string) {
	s.dataMu.Lock()
	defer s.dataMu.Unlock()
	prefix := sid + "|"
	for k, dbh := range s.embedDBs {
		if strings.HasPrefix(k, prefix) {
			_ = dbh.Close()
			delete(s.embedDBs, k)
		}
	}
	for id, tx := range s.txs {
		if tx.SessionID == sid {
			if tx.Tx != nil {
				_ = tx.Tx.Rollback()
			}
			delete(s.txs, id)
		}
	}
}

func (s *Service) resolveDataAPITarget(ctx context.Context, sid, acct, reg, resourceArn string) (*DBInstance, bool) {
	resourceArn = strings.TrimSpace(resourceArn)
	if resourceArn == "" {
		return nil, false
	}
	if raws, err := s.store.ListRaw(ctx, sid, acct, reg, "instance"); err == nil {
		for _, raw := range raws {
			var inst DBInstance
			if json.Unmarshal([]byte(raw), &inst) == nil {
				if inst.DBInstanceArn == resourceArn || inst.DBInstanceIdentifier == resourceArn {
					cp := inst
					return &cp, true
				}
			}
		}
	}
	if raws, err := s.store.ListRaw(ctx, sid, acct, reg, "cluster"); err == nil {
		for _, raw := range raws {
			var cl DBCluster
			if json.Unmarshal([]byte(raw), &cl) == nil {
				if cl.DBClusterArn == resourceArn || cl.DBClusterIdentifier == resourceArn {
					if len(cl.Members) > 0 {
						var inst DBInstance
						if ok, _ := s.store.Get(ctx, sid, acct, reg, "instance", cl.Members[0], &inst); ok {
							return &inst, true
						}
					}
					return nil, true
				}
			}
		}
	}
	return nil, false
}

func (s *Service) execDataAPISQL(ctx context.Context, sid, resourceArn, dbName string, inst *DBInstance, activeTx *sql.Tx, query string, params []dataAPIParam) (cols []string, rows [][]string, updated int64, err error) {
	sqlText := substituteDataAPIParams(query, params)
	if s.docker != nil && !isFakeDocker(s.docker) && inst != nil && inst.ContainerID != "" {
		user := inst.MasterUsername
		if user == "" {
			user = "postgres"
		}
		targetDB := dbName
		if targetDB == "" {
			targetDB = inst.DBName
		}
		if targetDB == "" {
			targetDB = "appdb"
		}
		e := strings.ToLower(inst.Engine)
		var cmd []string
		if strings.Contains(e, "mysql") || strings.Contains(e, "mariadb") {
			bin := "mysql"
			if strings.Contains(e, "mariadb") {
				bin = "mariadb"
			}
			pass := inst.MasterUserPassword
			if pass == "" {
				pass = "arena-rds-pass"
			}
			cmd = []string{bin, "-u" + user, "-p" + pass, "-D", targetDB, "--batch", "-e", sqlText}
		} else {
			cmd = []string{"psql", "-U", user, "-d", targetDB, "-A", "-F", "\t", "--pset", "footer=off", "-c", sqlText}
		}
		stdout, stderr, code, execErr := s.docker.Exec(ctx, inst.ContainerID, cmd)
		if execErr != nil || code != 0 {
			return nil, nil, 0, fmt.Errorf("SQL error (code=%d): %s %v", code, strings.TrimSpace(stderr), execErr)
		}
		trimmed := strings.TrimSpace(stdout)
		if isSelectLikeSQL(sqlText) && trimmed != "" {
			lines := strings.Split(trimmed, "\n")
			cols = strings.Split(lines[0], "\t")
			for _, ln := range lines[1:] {
				rows = append(rows, strings.Split(ln, "\t"))
			}
			return cols, rows, 0, nil
		}
		return nil, nil, 1, nil
	}

	if activeTx != nil {
		if isSelectLikeSQL(sqlText) {
			resRows, qErr := activeTx.QueryContext(ctx, sqlText)
			if qErr != nil {
				return nil, nil, 0, qErr
			}
			defer resRows.Close()
			return scanSQLRows(resRows)
		}
		execRes, execErr := activeTx.ExecContext(ctx, sqlText)
		if execErr != nil {
			return nil, nil, 0, execErr
		}
		n, _ := execRes.RowsAffected()
		return nil, nil, n, nil
	}
	dbh, err := s.getDataAPIEmbedDB(sid, resourceArn)
	if err != nil {
		return nil, nil, 0, err
	}
	if isSelectLikeSQL(sqlText) {
		resRows, qErr := dbh.QueryContext(ctx, sqlText)
		if qErr != nil {
			return nil, nil, 0, qErr
		}
		defer resRows.Close()
		return scanSQLRows(resRows)
	}
	execRes, execErr := dbh.ExecContext(ctx, sqlText)
	if execErr != nil {
		return nil, nil, 0, execErr
	}
	n, _ := execRes.RowsAffected()
	return nil, nil, n, nil
}

func scanSQLRows(resRows *sql.Rows) (cols []string, rows [][]string, updated int64, err error) {
	cols, err = resRows.Columns()
	if err != nil {
		return nil, nil, 0, err
	}
	for resRows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if scanErr := resRows.Scan(ptrs...); scanErr != nil {
			return nil, nil, 0, scanErr
		}
		rowStr := make([]string, len(cols))
		for i, v := range vals {
			if v == nil {
				rowStr[i] = ""
			} else if b, ok := v.([]byte); ok {
				rowStr[i] = string(b)
			} else {
				rowStr[i] = fmt.Sprint(v)
			}
		}
		rows = append(rows, rowStr)
	}
	return cols, rows, 0, resRows.Err()
}

func (s *Service) handleDataAPI(w http.ResponseWriter, r *http.Request, parsed *gateway.ParsedRequest, caller *sts.CallerIdentity) bool {
	ctx := r.Context()
	sid, acct, reg := caller.SessionID, caller.AccountID, parsed.Region
	if reg == "" {
		reg = "us-east-1"
	}

	switch parsed.Operation {
	case "ExecuteStatement":
		var req struct {
			ResourceArn   string         `json:"resourceArn"`
			Database      string         `json:"database"`
			Sql           string         `json:"sql"`
			TransactionId string         `json:"transactionId"`
			Parameters    []dataAPIParam `json:"parameters"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", err.Error())
			return true
		}
		if strings.TrimSpace(req.ResourceArn) == "" || strings.TrimSpace(req.Sql) == "" {
			writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", "resourceArn and sql are required")
			return true
		}
		inst, found := s.resolveDataAPITarget(ctx, sid, acct, reg, req.ResourceArn)
		if !found {
			writeDataAPIErr(w, http.StatusNotFound, "NotFoundException", "Resource not found: "+req.ResourceArn)
			return true
		}
		var activeTx *sql.Tx
		if req.TransactionId != "" {
			s.dataMu.Lock()
			txObj, ok := s.txs[req.TransactionId]
			s.dataMu.Unlock()
			if !ok {
				writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", "Invalid transaction ID: "+req.TransactionId)
				return true
			}
			activeTx = txObj.Tx
		}
		cols, rows, updated, err := s.execDataAPISQL(ctx, sid, req.ResourceArn, req.Database, inst, activeTx, req.Sql, req.Parameters)
		if err != nil {
			writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", err.Error())
			return true
		}
		meta := make([]map[string]any, 0, len(cols))
		for _, c := range cols {
			meta = append(meta, map[string]any{"name": c, "label": c, "typeName": "varchar"})
		}
		records := make([][]map[string]string, 0, len(rows))
		for _, row := range rows {
			rCells := make([]map[string]string, 0, len(row))
			for _, cell := range row {
				rCells = append(rCells, map[string]string{"stringValue": cell})
			}
			records = append(records, rCells)
		}
		writeDataAPIJSON(w, http.StatusOK, map[string]any{
			"columnMetadata":         meta,
			"records":                records,
			"numberOfRecordsUpdated": updated,
		})
		return true

	case "BatchExecuteStatement":
		var req struct {
			ResourceArn   string           `json:"resourceArn"`
			Database      string           `json:"database"`
			Sql           string           `json:"sql"`
			TransactionId string           `json:"transactionId"`
			ParameterSets [][]dataAPIParam `json:"parameterSets"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", err.Error())
			return true
		}
		inst, found := s.resolveDataAPITarget(ctx, sid, acct, reg, req.ResourceArn)
		if !found {
			writeDataAPIErr(w, http.StatusNotFound, "NotFoundException", "Resource not found: "+req.ResourceArn)
			return true
		}
		var activeTx *sql.Tx
		if req.TransactionId != "" {
			s.dataMu.Lock()
			txObj, ok := s.txs[req.TransactionId]
			s.dataMu.Unlock()
			if !ok {
				writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", "Invalid transaction ID: "+req.TransactionId)
				return true
			}
			activeTx = txObj.Tx
		}
		results := make([]map[string]any, 0, len(req.ParameterSets))
		for _, ps := range req.ParameterSets {
			if _, _, _, err := s.execDataAPISQL(ctx, sid, req.ResourceArn, req.Database, inst, activeTx, req.Sql, ps); err != nil {
				writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", err.Error())
				return true
			}
			results = append(results, map[string]any{"generatedFields": []any{}})
		}
		writeDataAPIJSON(w, http.StatusOK, map[string]any{"updateResults": results})
		return true

	case "BeginTransaction":
		var req struct {
			ResourceArn string `json:"resourceArn"`
			Database    string `json:"database"`
		}
		if err := json.Unmarshal(parsed.RawBody, &req); err != nil {
			writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", err.Error())
			return true
		}
		inst, found := s.resolveDataAPITarget(ctx, sid, acct, reg, req.ResourceArn)
		if !found {
			writeDataAPIErr(w, http.StatusNotFound, "NotFoundException", "Resource not found: "+req.ResourceArn)
			return true
		}
		var realTx *sql.Tx
		if s.docker == nil || isFakeDocker(s.docker) || inst == nil || inst.ContainerID == "" {
			if dbh, err := s.getDataAPIEmbedDB(sid, req.ResourceArn); err == nil {
				if t, bErr := dbh.BeginTx(ctx, nil); bErr == nil {
					realTx = t
				}
			}
		}
		txID := randTxID()
		s.dataMu.Lock()
		if s.txs == nil {
			s.txs = make(map[string]*dataAPITx)
		}
		s.txs[txID] = &dataAPITx{ID: txID, SessionID: sid, ResourceArn: req.ResourceArn, Database: req.Database, Tx: realTx}
		s.dataMu.Unlock()
		writeDataAPIJSON(w, http.StatusOK, map[string]any{"transactionId": txID})
		return true

	case "CommitTransaction":
		var req struct {
			TransactionId string `json:"transactionId"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		s.dataMu.Lock()
		txObj, ok := s.txs[req.TransactionId]
		if ok {
			delete(s.txs, req.TransactionId)
		}
		s.dataMu.Unlock()
		if !ok {
			writeDataAPIErr(w, http.StatusNotFound, "NotFoundException", "Transaction not found: "+req.TransactionId)
			return true
		}
		if txObj.Tx != nil {
			if err := txObj.Tx.Commit(); err != nil {
				writeDataAPIErr(w, http.StatusBadRequest, "BadRequestException", err.Error())
				return true
			}
		}
		writeDataAPIJSON(w, http.StatusOK, map[string]any{"transactionStatus": "Transaction Committed"})
		return true

	case "RollbackTransaction":
		var req struct {
			TransactionId string `json:"transactionId"`
		}
		_ = json.Unmarshal(parsed.RawBody, &req)
		s.dataMu.Lock()
		txObj, ok := s.txs[req.TransactionId]
		if ok {
			delete(s.txs, req.TransactionId)
		}
		s.dataMu.Unlock()
		if !ok {
			writeDataAPIErr(w, http.StatusNotFound, "NotFoundException", "Transaction not found: "+req.TransactionId)
			return true
		}
		if txObj.Tx != nil {
			_ = txObj.Tx.Rollback()
		}
		writeDataAPIJSON(w, http.StatusOK, map[string]any{"transactionStatus": "Rollback Complete"})
		return true
	}
	return false
}
