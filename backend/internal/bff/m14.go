package bff

import (
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

func jsonTargetHeaders(prefix, op string) map[string]string {
	return map[string]string{
		"Content-Type": "application/x-amz-json-1.1",
		"X-Amz-Target": prefix + "." + op,
	}
}

func cfnFormHeaders() map[string]string {
	return map[string]string{
		"Content-Type": "application/x-www-form-urlencoded",
	}
}

func cfnFormBody(action string, params map[string]string) []byte {
	v := url.Values{}
	v.Set("Action", action)
	v.Set("Version", "2010-05-15")
	for k, val := range params {
		if val != "" {
			v.Set(k, val)
		}
	}
	return []byte(v.Encode())
}

func (h *Handler) registerM14Routes() {
	// --- Glue Overview (Databases, Tables, Crawlers, Jobs) ---
	h.mux.HandleFunc("GET /api/console/glue/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		dbs := make([]map[string]any, 0)
		tables := make([]map[string]any, 0)
		crawlers := make([]map[string]any, 0)
		jobs := make([]map[string]any, 0)
		out := map[string]any{
			"databases": dbs,
			"tables":    tables,
			"crawlers":  crawlers,
			"jobs":      jobs,
			"errors":    errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		if c, b := h.callGateway(r.Context(), caller, reg, "glue", http.MethodPost, "/", jsonTargetHeaders("AWSGlue", "GetDatabases"), []byte(`{}`)); c < 400 {
			var res struct {
				DatabaseList []map[string]any `json:"DatabaseList"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.DatabaseList != nil {
				dbs = res.DatabaseList
			}
		} else {
			errs["databases"] = b
		}
		for i, d := range dbs {
			if i >= 20 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			nm, _ := d["Name"].(string)
			if nm == "" {
				continue
			}
			if c, b := h.callGateway(r.Context(), caller, reg, "glue", http.MethodPost, "/", jsonTargetHeaders("AWSGlue", "GetTables"), mustJSON(map[string]string{"DatabaseName": nm})); c < 400 {
				var res struct {
					TableList []map[string]any `json:"TableList"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				for _, tbl := range res.TableList {
					if tbl != nil {
						if _, ok := tbl["DatabaseName"]; !ok {
							tbl["DatabaseName"] = nm
						}
						tables = append(tables, tbl)
					}
				}
			} else {
				errs["tables:"+nm] = b
			}
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "glue", http.MethodPost, "/", jsonTargetHeaders("AWSGlue", "GetCrawlers"), []byte(`{}`)); c < 400 {
			var res struct {
				Crawlers []map[string]any `json:"Crawlers"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.Crawlers != nil {
				crawlers = res.Crawlers
			}
		} else {
			errs["crawlers"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "glue", http.MethodPost, "/", jsonTargetHeaders("AWSGlue", "GetJobs"), []byte(`{}`)); c < 400 {
			var res struct {
				Jobs []map[string]any `json:"Jobs"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.Jobs != nil {
				jobs = res.Jobs
			}
		} else {
			errs["jobs"] = b
		}
		out["databases"] = dbs
		out["tables"] = tables
		out["crawlers"] = crawlers
		out["jobs"] = jobs
		writeJSON(w, http.StatusOK, out)
	})

	// --- Athena Overview (WorkGroups, NamedQueries, QueryExecutions) ---
	h.mux.HandleFunc("GET /api/console/athena/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		wgs := make([]map[string]any, 0)
		named := make([]map[string]any, 0)
		execs := make([]map[string]any, 0)
		out := map[string]any{
			"work_groups":      wgs,
			"named_queries":    named,
			"query_executions": execs,
			"errors":           errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		wgFilter := strings.TrimSpace(r.URL.Query().Get("workGroup"))

		if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "ListWorkGroups"), []byte(`{}`)); c < 400 {
			var res struct {
				WorkGroups []map[string]any `json:"WorkGroups"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.WorkGroups != nil {
				wgs = res.WorkGroups
			}
		} else {
			errs["work_groups"] = b
		}

		// Collect unique workgroups to scan (filter if provided, otherwise primary + listed).
		scanWGs := []string{}
		if wgFilter != "" {
			scanWGs = append(scanWGs, wgFilter)
		} else {
			seen := map[string]bool{}
			for _, wg := range wgs {
				if nm, _ := wg["Name"].(string); nm != "" && !seen[nm] {
					seen[nm] = true
					scanWGs = append(scanWGs, nm)
				}
			}
			if len(scanWGs) == 0 {
				scanWGs = []string{"primary"}
			}
		}

		nqIDs := make([]string, 0)
		seenNQ := map[string]bool{}
		qeIDs := make([]string, 0)
		seenQE := map[string]bool{}
		for i, wgName := range scanWGs {
			if i >= 10 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			payload := mustJSON(map[string]string{"WorkGroup": wgName})
			if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "ListNamedQueries"), payload); c < 400 {
				var res struct {
					NamedQueryIds []string `json:"NamedQueryIds"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				for _, id := range res.NamedQueryIds {
					if id != "" && !seenNQ[id] {
						seenNQ[id] = true
						nqIDs = append(nqIDs, id)
					}
				}
			} else {
				errs["named_queries:"+wgName] = b
			}
			if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "ListQueryExecutions"), payload); c < 400 {
				var res struct {
					QueryExecutionIds []string `json:"QueryExecutionIds"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				for _, id := range res.QueryExecutionIds {
					if id != "" && !seenQE[id] {
						seenQE[id] = true
						qeIDs = append(qeIDs, id)
					}
				}
			} else {
				errs["query_executions:"+wgName] = b
			}
		}
		if len(nqIDs) > 50 {
			nqIDs = nqIDs[:50]
			out["truncated"] = true
		}
		if len(nqIDs) > 0 {
			if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "BatchGetNamedQuery"), mustJSON(map[string]any{"NamedQueryIds": nqIDs})); c < 400 {
				var res struct {
					NamedQueries []map[string]any `json:"NamedQueries"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				if res.NamedQueries != nil {
					named = res.NamedQueries
				}
			} else {
				errs["batch_named_queries"] = b
			}
		}
		if len(qeIDs) > 50 {
			qeIDs = qeIDs[:50]
			out["truncated"] = true
		}
		if len(qeIDs) > 0 {
			if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "BatchGetQueryExecution"), mustJSON(map[string]any{"QueryExecutionIds": qeIDs})); c < 400 {
				var res struct {
					QueryExecutions []map[string]any `json:"QueryExecutions"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				if res.QueryExecutions != nil {
					execs = res.QueryExecutions
				}
			} else {
				// Floci 2.7.0 does not implement BatchGetQueryExecution; fall back to per-ID GetQueryExecution.
				var lastErr string
				for _, qid := range qeIDs {
					if r.Context().Err() != nil {
						out["truncated"] = true
						break
					}
					gc, gb := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "GetQueryExecution"), mustJSON(map[string]string{"QueryExecutionId": qid}))
					if gc < 400 {
						var single struct {
							QueryExecution map[string]any `json:"QueryExecution"`
						}
						if json.Unmarshal([]byte(gb), &single) == nil && single.QueryExecution != nil {
							execs = append(execs, single.QueryExecution)
						}
					} else {
						lastErr = gb
					}
				}
				if len(execs) == 0 && lastErr != "" {
					errs["batch_query_executions"] = lastErr
				} else if len(execs) == 0 {
					errs["batch_query_executions"] = b
				}
			}
		}
		out["work_groups"] = wgs
		out["named_queries"] = named
		out["query_executions"] = execs
		out["engine"] = "duckdb"
		writeJSON(w, http.StatusOK, out)
	})

	// --- Athena Query Results ---
	h.mux.HandleFunc("GET /api/console/athena/results", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		qid := strings.TrimSpace(r.URL.Query().Get("id"))
		if qid == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "query execution id is required"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		var execution map[string]any
		columns := make([]string, 0)
		rows := make([][]string, 0)

		payload := mustJSON(map[string]string{"QueryExecutionId": qid})
		if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "GetQueryExecution"), payload); c < 400 {
			var res struct {
				QueryExecution map[string]any `json:"QueryExecution"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			execution = res.QueryExecution
		} else {
			errs["execution"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "athena", http.MethodPost, "/", jsonTargetHeaders("AmazonAthena", "GetQueryResults"), payload); c < 400 {
			var res struct {
				ResultSet struct {
					ResultSetMetadata struct {
						ColumnInfo []struct {
							Name string `json:"Name"`
						} `json:"ColumnInfo"`
					} `json:"ResultSetMetadata"`
					Rows []struct {
						Data []struct {
							VarCharValue string `json:"VarCharValue"`
						} `json:"Data"`
					} `json:"Rows"`
				} `json:"ResultSet"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			for _, ci := range res.ResultSet.ResultSetMetadata.ColumnInfo {
				columns = append(columns, ci.Name)
			}
			startIdx := 0
			if len(res.ResultSet.Rows) > 0 {
				if len(columns) == 0 {
					for _, cell := range res.ResultSet.Rows[0].Data {
						columns = append(columns, cell.VarCharValue)
					}
					startIdx = 1
				} else {
					// Athena includes header row as row 0 for SELECT queries.
					match := len(res.ResultSet.Rows[0].Data) == len(columns)
					for i, cell := range res.ResultSet.Rows[0].Data {
						if i < len(columns) && cell.VarCharValue != columns[i] {
							match = false
							break
						}
					}
					if match {
						startIdx = 1
					}
				}
			}
			for _, rw := range res.ResultSet.Rows[startIdx:] {
				vals := make([]string, len(rw.Data))
				for i, cell := range rw.Data {
					vals[i] = cell.VarCharValue
				}
				rows = append(rows, vals)
			}
		} else {
			errs["results"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"execution": execution,
			"columns":   columns,
			"rows":      rows,
			"errors":    errs,
		})
	})

	// --- OpenSearch Overview ---
	h.mux.HandleFunc("GET /api/console/opensearch/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		domains := make([]map[string]any, 0)
		out := map[string]any{"domains": domains, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		c, b := h.callGateway(r.Context(), caller, reg, "es", http.MethodGet, "/2021-01-01/domain", nil, nil)
		if c >= 400 {
			errs["domains"] = b
			writeJSON(w, http.StatusOK, out)
			return
		}
		var listRes struct {
			DomainNames []struct {
				DomainName string `json:"DomainName"`
			} `json:"DomainNames"`
		}
		_ = json.Unmarshal([]byte(b), &listRes)
		names := make([]string, 0, len(listRes.DomainNames))
		for _, dn := range listRes.DomainNames {
			if dn.DomainName != "" {
				names = append(names, dn.DomainName)
			}
		}
		if len(names) > 25 {
			names = names[:25]
			out["truncated"] = true
		}
		for i := 0; i < len(names); i += 5 {
			if r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			end := i + 5
			if end > len(names) {
				end = len(names)
			}
			dc, db := h.callGateway(r.Context(), caller, reg, "es", http.MethodPost, "/2021-01-01/opensearch/domain-info", map[string]string{"Content-Type": "application/json"}, mustJSON(map[string]any{"DomainNames": names[i:end]}))
			if dc < 400 {
				var desc struct {
					DomainStatusList []map[string]any `json:"DomainStatusList"`
				}
				_ = json.Unmarshal([]byte(db), &desc)
				domains = append(domains, desc.DomainStatusList...)
			} else {
				errs["domain_info"] = db
			}
		}
		out["domains"] = domains
		writeJSON(w, http.StatusOK, out)
	})

	// --- CodeCommit Overview ---
	h.mux.HandleFunc("GET /api/console/codecommit/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		repos := make([]map[string]any, 0)
		out := map[string]any{"repositories": repos, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "ListRepositories"), []byte(`{}`))
		if c >= 400 {
			errs["repositories"] = b
			writeJSON(w, http.StatusOK, out)
			return
		}
		var listRes struct {
			Repositories []struct {
				RepositoryName string `json:"repositoryName"`
			} `json:"repositories"`
		}
		_ = json.Unmarshal([]byte(b), &listRes)
		names := make([]string, 0, len(listRes.Repositories))
		for _, rp := range listRes.Repositories {
			if rp.RepositoryName != "" {
				names = append(names, rp.RepositoryName)
			}
		}
		if len(names) > 25 {
			names = names[:25]
			out["truncated"] = true
		}
		if len(names) > 0 {
			bc, bb := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "BatchGetRepositories"), mustJSON(map[string]any{"repositoryNames": names}))
			if bc < 400 {
				var res struct {
					Repositories []map[string]any `json:"repositories"`
				}
				_ = json.Unmarshal([]byte(bb), &res)
				if res.Repositories != nil {
					repos = res.Repositories
				}
			} else {
				errs["batch_get"] = bb
			}
		}
		out["repositories"] = repos
		writeJSON(w, http.StatusOK, out)
	})

	// --- CodeCommit Repository Detail (Branches, Folder, Head Commit) ---
	h.mux.HandleFunc("GET /api/console/codecommit/repo", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		repoName := strings.TrimSpace(r.URL.Query().Get("name"))
		if repoName == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "repository name is required"})
			return
		}
		reqBranch := strings.TrimSpace(r.URL.Query().Get("branch"))
		folderPath := strings.TrimSpace(r.URL.Query().Get("path"))
		if folderPath == "" {
			folderPath = "/"
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		var repo map[string]any
		branches := make([]string, 0)
		var commit map[string]any
		var folder map[string]any
		activeBranch := reqBranch

		if c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "GetRepository"), mustJSON(map[string]string{"repositoryName": repoName})); c < 400 {
			var res struct {
				RepositoryMetadata map[string]any `json:"repositoryMetadata"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			repo = res.RepositoryMetadata
		} else {
			errs["repository"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "ListBranches"), mustJSON(map[string]string{"repositoryName": repoName})); c < 400 {
			var res struct {
				Branches []string `json:"branches"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.Branches != nil {
				branches = res.Branches
			}
		} else {
			errs["branches"] = b
		}
		if activeBranch == "" {
			if repo != nil {
				if db, ok := repo["defaultBranch"].(string); ok && db != "" {
					activeBranch = db
				}
			}
			if activeBranch == "" && len(branches) > 0 {
				activeBranch = branches[0]
			}
		}
		commitID := ""
		if activeBranch != "" {
			if c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "GetBranch"), mustJSON(map[string]string{"repositoryName": repoName, "branchName": activeBranch})); c < 400 {
				var res struct {
					Branch struct {
						CommitId string `json:"commitId"`
					} `json:"branch"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				commitID = res.Branch.CommitId
			} else {
				errs["branch"] = b
			}
			folderReq := map[string]string{"repositoryName": repoName, "folderPath": folderPath}
			if commitID != "" {
				folderReq["commitSpecifier"] = commitID
			}
			if c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "GetFolder"), mustJSON(folderReq)); c < 400 {
				var res map[string]any
				_ = json.Unmarshal([]byte(b), &res)
				folder = res
			} else {
				errs["folder"] = b
			}
			if commitID != "" {
				if c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "GetCommit"), mustJSON(map[string]string{"repositoryName": repoName, "commitId": commitID})); c < 400 {
					var res struct {
						Commit map[string]any `json:"commit"`
					}
					_ = json.Unmarshal([]byte(b), &res)
					commit = res.Commit
				} else {
					errs["commit"] = b
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"repository":    repo,
			"branches":      branches,
			"active_branch": activeBranch,
			"commit":        commit,
			"folder":        folder,
			"errors":        errs,
		})
	})

	// --- CodeCommit File Viewer ---
	h.mux.HandleFunc("GET /api/console/codecommit/file", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		repoName := strings.TrimSpace(r.URL.Query().Get("name"))
		filePath := strings.TrimSpace(r.URL.Query().Get("path"))
		commit := strings.TrimSpace(r.URL.Query().Get("commit"))
		if repoName == "" || filePath == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "repository name and file path are required"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		reqBody := map[string]string{"repositoryName": repoName, "filePath": filePath}
		if commit != "" {
			reqBody["commitSpecifier"] = commit
		}
		c, b := h.callGateway(r.Context(), caller, reg, "codecommit", http.MethodPost, "/", jsonTargetHeaders("CodeCommit_20150413", "GetFile"), mustJSON(reqBody))
		if c >= 400 {
			writeJSON(w, c, map[string]any{"error": b})
			return
		}
		var fileRes map[string]any
		_ = json.Unmarshal([]byte(b), &fileRes)
		b64, _ := fileRes["fileContent"].(string)
		text, isBinary := decodeCodeCommitFileContent(b64)
		writeJSON(w, http.StatusOK, map[string]any{
			"file":      fileRes,
			"text":      text,
			"is_binary": isBinary,
			"errors":    map[string]string{},
		})
	})

	// --- CodeBuild Overview ---
	h.mux.HandleFunc("GET /api/console/codebuild/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		projects := make([]map[string]any, 0)
		builds := make([]map[string]any, 0)
		out := map[string]any{"projects": projects, "builds": builds, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		if c, b := h.callGateway(r.Context(), caller, reg, "codebuild", http.MethodPost, "/", jsonTargetHeaders("CodeBuild_20161006", "ListProjects"), []byte(`{}`)); c < 400 {
			var res struct {
				Projects []string `json:"projects"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			names := res.Projects
			if len(names) > 25 {
				names = names[:25]
				out["truncated"] = true
			}
			if len(names) > 0 {
				if bc, bb := h.callGateway(r.Context(), caller, reg, "codebuild", http.MethodPost, "/", jsonTargetHeaders("CodeBuild_20161006", "BatchGetProjects"), mustJSON(map[string]any{"names": names})); bc < 400 {
					var pr struct {
						Projects []map[string]any `json:"projects"`
					}
					_ = json.Unmarshal([]byte(bb), &pr)
					if pr.Projects != nil {
						projects = pr.Projects
					}
				} else {
					errs["batch_projects"] = bb
				}
			}
		} else {
			errs["projects"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "codebuild", http.MethodPost, "/", jsonTargetHeaders("CodeBuild_20161006", "ListBuilds"), []byte(`{}`)); c < 400 {
			var res struct {
				IDs []string `json:"ids"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			ids := res.IDs
			if len(ids) > 25 {
				ids = ids[:25]
				out["truncated"] = true
			}
			if len(ids) > 0 {
				if bc, bb := h.callGateway(r.Context(), caller, reg, "codebuild", http.MethodPost, "/", jsonTargetHeaders("CodeBuild_20161006", "BatchGetBuilds"), mustJSON(map[string]any{"ids": ids})); bc < 400 {
					var br struct {
						Builds []map[string]any `json:"builds"`
					}
					_ = json.Unmarshal([]byte(bb), &br)
					if br.Builds != nil {
						builds = br.Builds
					}
				} else {
					errs["batch_builds"] = bb
				}
			}
		} else {
			errs["builds"] = b
		}
		out["projects"] = projects
		out["builds"] = builds
		writeJSON(w, http.StatusOK, out)
	})

	// --- CodePipeline Overview ---
	h.mux.HandleFunc("GET /api/console/codepipeline/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		pipelines := make([]map[string]any, 0)
		out := map[string]any{"pipelines": pipelines, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		c, b := h.callGateway(r.Context(), caller, reg, "codepipeline", http.MethodPost, "/", jsonTargetHeaders("CodePipeline_20150709", "ListPipelines"), []byte(`{}`))
		if c >= 400 {
			errs["pipelines"] = b
			writeJSON(w, http.StatusOK, out)
			return
		}
		var listRes struct {
			Pipelines []map[string]any `json:"pipelines"`
		}
		_ = json.Unmarshal([]byte(b), &listRes)
		for i, sum := range listRes.Pipelines {
			if i >= 15 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			nm, _ := sum["name"].(string)
			if nm == "" {
				continue
			}
			entry := map[string]any{
				"summary":    sum,
				"definition": nil,
				"state":      nil,
				"executions": []map[string]any{},
			}
			namePayload := mustJSON(map[string]string{"name": nm})
			if dc, db := h.callGateway(r.Context(), caller, reg, "codepipeline", http.MethodPost, "/", jsonTargetHeaders("CodePipeline_20150709", "GetPipeline"), namePayload); dc < 400 {
				var res map[string]any
				_ = json.Unmarshal([]byte(db), &res)
				entry["definition"] = res["pipeline"]
			} else {
				errs["pipeline:"+nm] = db
			}
			if sc, sb := h.callGateway(r.Context(), caller, reg, "codepipeline", http.MethodPost, "/", jsonTargetHeaders("CodePipeline_20150709", "GetPipelineState"), namePayload); sc < 400 {
				var res map[string]any
				_ = json.Unmarshal([]byte(sb), &res)
				entry["state"] = res
			} else {
				errs["state:"+nm] = sb
			}
			if ec, eb := h.callGateway(r.Context(), caller, reg, "codepipeline", http.MethodPost, "/", jsonTargetHeaders("CodePipeline_20150709", "ListPipelineExecutions"), mustJSON(map[string]any{"pipelineName": nm, "maxResults": 10})); ec < 400 {
				var res struct {
					Summaries []map[string]any `json:"pipelineExecutionSummaries"`
				}
				_ = json.Unmarshal([]byte(eb), &res)
				if res.Summaries != nil {
					entry["executions"] = res.Summaries
				}
			} else {
				errs["executions:"+nm] = eb
			}
			pipelines = append(pipelines, entry)
		}
		out["pipelines"] = pipelines
		writeJSON(w, http.StatusOK, out)
	})

	// --- AWS Backup Overview ---
	h.mux.HandleFunc("GET /api/console/backup/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		vaults := make([]map[string]any, 0)
		plans := make([]map[string]any, 0)
		jobs := make([]map[string]any, 0)
		recoveryPoints := make([]map[string]any, 0)
		out := map[string]any{
			"vaults":          vaults,
			"plans":           plans,
			"jobs":            jobs,
			"recovery_points": recoveryPoints,
			"errors":          errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		if c, b := h.callGateway(r.Context(), caller, reg, "backup", http.MethodGet, "/backup-vaults/", nil, nil); c < 400 {
			var res struct {
				BackupVaultList []map[string]any `json:"BackupVaultList"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.BackupVaultList != nil {
				vaults = res.BackupVaultList
			}
		} else {
			errs["vaults"] = b
		}
		for i, v := range vaults {
			if i >= 10 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			vName, _ := v["BackupVaultName"].(string)
			if vName == "" {
				continue
			}
			if c, b := h.callGateway(r.Context(), caller, reg, "backup", http.MethodGet, "/backup-vaults/"+url.PathEscape(vName)+"/recovery-points/", nil, nil); c < 400 {
				var res struct {
					RecoveryPoints []map[string]any `json:"RecoveryPoints"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				for _, rp := range res.RecoveryPoints {
					if rp != nil {
						if _, ok := rp["BackupVaultName"]; !ok {
							rp["BackupVaultName"] = vName
						}
						recoveryPoints = append(recoveryPoints, rp)
					}
				}
			} else {
				errs["recovery_points:"+vName] = b
			}
		}
		var planSummaries []map[string]any
		if c, b := h.callGateway(r.Context(), caller, reg, "backup", http.MethodGet, "/backup/plans/", nil, nil); c < 400 {
			var res struct {
				BackupPlansList []map[string]any `json:"BackupPlansList"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			planSummaries = res.BackupPlansList
		} else {
			errs["plans"] = b
		}
		for i, ps := range planSummaries {
			if i >= 15 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			pid, _ := ps["BackupPlanId"].(string)
			entry := map[string]any{
				"summary":    ps,
				"detail":     nil,
				"selections": []map[string]any{},
			}
			if pid != "" {
				if dc, db := h.callGateway(r.Context(), caller, reg, "backup", http.MethodGet, "/backup/plans/"+url.PathEscape(pid)+"/", nil, nil); dc < 400 {
					var det map[string]any
					_ = json.Unmarshal([]byte(db), &det)
					entry["detail"] = det
				} else {
					errs["plan:"+pid] = db
				}
				if sc, sb := h.callGateway(r.Context(), caller, reg, "backup", http.MethodGet, "/backup/plans/"+url.PathEscape(pid)+"/selections/", nil, nil); sc < 400 {
					var sel struct {
						Selections []map[string]any `json:"BackupSelectionsList"`
					}
					_ = json.Unmarshal([]byte(sb), &sel)
					if sel.Selections != nil {
						entry["selections"] = sel.Selections
					}
				} else {
					errs["selections:"+pid] = sb
				}
			}
			plans = append(plans, entry)
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "backup", http.MethodGet, "/backup-jobs/", nil, nil); c < 400 {
			var res struct {
				BackupJobs []map[string]any `json:"BackupJobs"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.BackupJobs != nil {
				jobs = res.BackupJobs
			}
		} else {
			errs["jobs"] = b
		}
		out["vaults"] = vaults
		out["plans"] = plans
		out["jobs"] = jobs
		out["recovery_points"] = recoveryPoints
		writeJSON(w, http.StatusOK, out)
	})

	// --- EFS Overview (File Systems, Mount Targets + SGs, Access Points) ---
	h.mux.HandleFunc("GET /api/console/efs/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		fileSystems := make([]map[string]any, 0)
		mountTargets := make([]map[string]any, 0)
		accessPoints := make([]map[string]any, 0)
		out := map[string]any{
			"file_systems":  fileSystems,
			"mount_targets": mountTargets,
			"access_points": accessPoints,
			"errors":        errs,
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		if c, b := h.callGateway(r.Context(), caller, reg, "elasticfilesystem", http.MethodGet, "/2015-02-01/file-systems", nil, nil); c < 400 {
			var res struct {
				FileSystems []map[string]any `json:"FileSystems"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.FileSystems != nil {
				fileSystems = res.FileSystems
			}
		} else {
			errs["file_systems"] = b
		}
		for i, fs := range fileSystems {
			if i >= 25 || r.Context().Err() != nil {
				out["truncated"] = true
				break
			}
			fsID, _ := fs["FileSystemId"].(string)
			if fsID == "" {
				continue
			}
			if c, b := h.callGateway(r.Context(), caller, reg, "elasticfilesystem", http.MethodGet, "/2015-02-01/mount-targets?FileSystemId="+url.QueryEscape(fsID), nil, nil); c < 400 {
				var res struct {
					MountTargets []map[string]any `json:"MountTargets"`
				}
				_ = json.Unmarshal([]byte(b), &res)
				for _, mt := range res.MountTargets {
					if mt == nil {
						continue
					}
					if mtID, _ := mt["MountTargetId"].(string); mtID != "" {
						if sc, sb := h.callGateway(r.Context(), caller, reg, "elasticfilesystem", http.MethodGet, "/2015-02-01/mount-targets/"+url.PathEscape(mtID)+"/security-groups", nil, nil); sc < 400 {
							var sgr struct {
								SecurityGroups []string `json:"SecurityGroups"`
							}
							_ = json.Unmarshal([]byte(sb), &sgr)
							mt["SecurityGroups"] = sgr.SecurityGroups
						} else {
							errs["sg:"+mtID] = sb
						}
					}
					mountTargets = append(mountTargets, mt)
				}
			} else {
				errs["mount_targets:"+fsID] = b
			}
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "elasticfilesystem", http.MethodGet, "/2015-02-01/access-points", nil, nil); c < 400 {
			var res struct {
				AccessPoints []map[string]any `json:"AccessPoints"`
			}
			_ = json.Unmarshal([]byte(b), &res)
			if res.AccessPoints != nil {
				accessPoints = res.AccessPoints
			}
		} else {
			errs["access_points"] = b
		}
		out["file_systems"] = fileSystems
		out["mount_targets"] = mountTargets
		out["access_points"] = accessPoints
		writeJSON(w, http.StatusOK, out)
	})

	// --- CloudFormation Overview (Stacks) ---
	h.mux.HandleFunc("GET /api/console/cloudformation/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		errs := map[string]string{}
		stacks := make([]map[string]any, 0)
		out := map[string]any{"stacks": stacks, "errors": errs}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusOK, out)
			return
		}
		reg := h.resolveRegion(r, sess)
		includeDeleted := r.URL.Query().Get("includeDeleted") == "true"
		seen := map[string]bool{}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("DescribeStacks", nil)); c < 400 {
			list, perr := parseCFNDescribeStacksXML(b)
			if perr != nil {
				errs["stacks"] = "invalid XML response: " + perr.Error()
			}
			for _, st := range list {
				if id, _ := st["StackId"].(string); id != "" {
					seen[id] = true
				}
				stacks = append(stacks, st)
			}
		} else {
			errs["stacks"] = b
		}
		if includeDeleted {
			if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("ListStacks", nil)); c < 400 {
				list, perr := parseCFNListStacksXML(b)
				if perr != nil {
					errs["list_stacks"] = "invalid XML response: " + perr.Error()
				}
				for _, st := range list {
					if id, _ := st["StackId"].(string); id != "" && seen[id] {
						continue
					}
					stacks = append(stacks, st)
				}
			} else {
				errs["list_stacks"] = b
			}
		}
		out["stacks"] = stacks
		writeJSON(w, http.StatusOK, out)
	})

	// --- CloudFormation Stack Detail (Resources, Events, Template, Change Sets) ---
	h.mux.HandleFunc("GET /api/console/cloudformation/stack", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "stack name is required"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		var stack map[string]any
		resources := make([]map[string]any, 0)
		events := make([]map[string]any, 0)
		templateBody := ""
		changeSets := make([]map[string]any, 0)
		params := map[string]string{"StackName": name}
		truncated := false

		if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("DescribeStacks", params)); c < 400 {
			list, perr := parseCFNDescribeStacksXML(b)
			if perr != nil {
				errs["stack"] = "invalid XML response: " + perr.Error()
			} else if len(list) > 0 {
				stack = list[0]
			}
		} else {
			errs["stack"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("DescribeStackResources", params)); c < 400 {
			list, perr := parseCFNStackResourcesXML(b)
			if perr != nil {
				errs["resources"] = "invalid XML response: " + perr.Error()
			} else {
				resources = list
			}
		} else {
			errs["resources"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("DescribeStackEvents", params)); c < 400 {
			list, perr := parseCFNStackEventsXML(b)
			if perr != nil {
				errs["events"] = "invalid XML response: " + perr.Error()
			} else {
				events = list
			}
		} else {
			errs["events"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("GetTemplate", params)); c < 400 {
			tpl, perr := parseCFNGetTemplateXML(b)
			if perr != nil {
				errs["template"] = "invalid XML response: " + perr.Error()
			} else {
				templateBody = tpl
			}
		} else {
			errs["template"] = b
		}
		if c, b := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("ListChangeSets", params)); c < 400 {
			summaries, perr := parseCFNListChangeSetsXML(b)
			if perr != nil {
				errs["change_sets"] = "invalid XML response: " + perr.Error()
			}
			for i, cs := range summaries {
				if i >= 10 || r.Context().Err() != nil {
					truncated = true
					break
				}
				csID, _ := cs["ChangeSetId"].(string)
				csName, _ := cs["ChangeSetName"].(string)
				if csID != "" {
					dp := map[string]string{"ChangeSetName": csID}
					if !strings.HasPrefix(csID, "arn:") {
						dp["StackName"] = name
					}
					if dc, db := h.callGateway(r.Context(), caller, reg, "cloudformation", http.MethodPost, "/", cfnFormHeaders(), cfnFormBody("DescribeChangeSet", dp)); dc < 400 {
						parsedCS, derr := parseCFNDescribeChangeSetXML(db)
						if derr != nil {
							errs["change_set:"+csName] = "invalid XML response: " + derr.Error()
						} else {
							cs = parsedCS
						}
					} else if csName != "" {
						errs["change_set:"+csName] = db
					}
				}
				changeSets = append(changeSets, cs)
			}
		} else {
			errs["change_sets"] = b
		}
		resp := map[string]any{
			"stack":         stack,
			"resources":     resources,
			"events":        events,
			"template_body": templateBody,
			"change_sets":   changeSets,
			"errors":        errs,
		}
		if truncated {
			resp["truncated"] = true
		}
		writeJSON(w, http.StatusOK, resp)
	})
}

func decodeCodeCommitFileContent(b64 string) (string, bool) {
	if b64 == "" {
		return "", false
	}
	if len(b64) > (512*1024*4)/3+4 {
		return "", true
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", true
	}
	if len(raw) > 512*1024 {
		return "", true
	}
	if !utf8.Valid(raw) {
		return "", true
	}
	for _, b := range raw {
		if b == 0 {
			return "", true
		}
	}
	return string(raw), false
}

func parseCFNDescribeStacksXML(raw string) ([]map[string]any, error) {
	var parsed struct {
		Stacks []struct {
			StackId           string   `xml:"StackId"`
			StackName         string   `xml:"StackName"`
			StackStatus       string   `xml:"StackStatus"`
			StackStatusReason string   `xml:"StackStatusReason"`
			Description       string   `xml:"Description"`
			CreationTime      string   `xml:"CreationTime"`
			LastUpdatedTime   string   `xml:"LastUpdatedTime"`
			RoleARN           string   `xml:"RoleARN"`
			Capabilities      []string `xml:"Capabilities>member"`
			Parameters        []struct {
				ParameterKey   string `xml:"ParameterKey"`
				ParameterValue string `xml:"ParameterValue"`
			} `xml:"Parameters>member"`
			Outputs []struct {
				OutputKey   string `xml:"OutputKey"`
				OutputValue string `xml:"OutputValue"`
				Description string `xml:"Description"`
				ExportName  string `xml:"ExportName"`
			} `xml:"Outputs>member"`
		} `xml:"DescribeStacksResult>Stacks>member"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return []map[string]any{}, err
	}
	out := make([]map[string]any, 0, len(parsed.Stacks))
	for _, st := range parsed.Stacks {
		params := make([]map[string]string, 0, len(st.Parameters))
		for _, p := range st.Parameters {
			params = append(params, map[string]string{
				"ParameterKey":   p.ParameterKey,
				"ParameterValue": p.ParameterValue,
			})
		}
		outputs := make([]map[string]string, 0, len(st.Outputs))
		for _, o := range st.Outputs {
			outputs = append(outputs, map[string]string{
				"OutputKey":   o.OutputKey,
				"OutputValue": o.OutputValue,
				"Description": o.Description,
				"ExportName":  o.ExportName,
			})
		}
		caps := st.Capabilities
		if caps == nil {
			caps = []string{}
		}
		out = append(out, map[string]any{
			"StackId":           st.StackId,
			"StackName":         st.StackName,
			"StackStatus":       st.StackStatus,
			"StackStatusReason": st.StackStatusReason,
			"Description":       st.Description,
			"CreationTime":      st.CreationTime,
			"LastUpdatedTime":   st.LastUpdatedTime,
			"RoleARN":           st.RoleARN,
			"Capabilities":      caps,
			"Parameters":        params,
			"Outputs":           outputs,
		})
	}
	return out, nil
}

func parseCFNListStacksXML(raw string) ([]map[string]any, error) {
	var parsed struct {
		Summaries []struct {
			StackId             string `xml:"StackId"`
			StackName           string `xml:"StackName"`
			StackStatus         string `xml:"StackStatus"`
			StackStatusReason   string `xml:"StackStatusReason"`
			TemplateDescription string `xml:"TemplateDescription"`
			CreationTime        string `xml:"CreationTime"`
			LastUpdatedTime     string `xml:"LastUpdatedTime"`
		} `xml:"ListStacksResult>StackSummaries>member"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return []map[string]any{}, err
	}
	out := make([]map[string]any, 0, len(parsed.Summaries))
	for _, st := range parsed.Summaries {
		out = append(out, map[string]any{
			"StackId":           st.StackId,
			"StackName":         st.StackName,
			"StackStatus":       st.StackStatus,
			"StackStatusReason": st.StackStatusReason,
			"Description":       st.TemplateDescription,
			"CreationTime":      st.CreationTime,
			"LastUpdatedTime":   st.LastUpdatedTime,
			"Parameters":        []map[string]string{},
			"Outputs":           []map[string]string{},
		})
	}
	return out, nil
}

func parseCFNStackResourcesXML(raw string) ([]map[string]any, error) {
	var parsed struct {
		Resources []struct {
			LogicalResourceId    string `xml:"LogicalResourceId"`
			PhysicalResourceId   string `xml:"PhysicalResourceId"`
			ResourceType         string `xml:"ResourceType"`
			ResourceStatus       string `xml:"ResourceStatus"`
			ResourceStatusReason string `xml:"ResourceStatusReason"`
			Timestamp            string `xml:"Timestamp"`
		} `xml:"DescribeStackResourcesResult>StackResources>member"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return []map[string]any{}, err
	}
	out := make([]map[string]any, 0, len(parsed.Resources))
	for _, r := range parsed.Resources {
		out = append(out, map[string]any{
			"LogicalResourceId":    r.LogicalResourceId,
			"PhysicalResourceId":   r.PhysicalResourceId,
			"ResourceType":         r.ResourceType,
			"ResourceStatus":       r.ResourceStatus,
			"ResourceStatusReason": r.ResourceStatusReason,
			"Timestamp":            r.Timestamp,
		})
	}
	return out, nil
}

func parseCFNStackEventsXML(raw string) ([]map[string]any, error) {
	var parsed struct {
		Events []struct {
			EventId              string `xml:"EventId"`
			Timestamp            string `xml:"Timestamp"`
			LogicalResourceId    string `xml:"LogicalResourceId"`
			PhysicalResourceId   string `xml:"PhysicalResourceId"`
			ResourceType         string `xml:"ResourceType"`
			ResourceStatus       string `xml:"ResourceStatus"`
			ResourceStatusReason string `xml:"ResourceStatusReason"`
		} `xml:"DescribeStackEventsResult>StackEvents>member"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return []map[string]any{}, err
	}
	out := make([]map[string]any, 0, len(parsed.Events))
	for _, e := range parsed.Events {
		out = append(out, map[string]any{
			"EventId":              e.EventId,
			"Timestamp":            e.Timestamp,
			"LogicalResourceId":    e.LogicalResourceId,
			"PhysicalResourceId":   e.PhysicalResourceId,
			"ResourceType":         e.ResourceType,
			"ResourceStatus":       e.ResourceStatus,
			"ResourceStatusReason": e.ResourceStatusReason,
		})
	}
	return out, nil
}

func parseCFNGetTemplateXML(raw string) (string, error) {
	var parsed struct {
		TemplateBody string `xml:"GetTemplateResult>TemplateBody"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return "", err
	}
	return parsed.TemplateBody, nil
}

func parseCFNListChangeSetsXML(raw string) ([]map[string]any, error) {
	var parsed struct {
		Summaries []struct {
			ChangeSetId     string `xml:"ChangeSetId"`
			ChangeSetName   string `xml:"ChangeSetName"`
			StackId         string `xml:"StackId"`
			StackName       string `xml:"StackName"`
			Status          string `xml:"Status"`
			StatusReason    string `xml:"StatusReason"`
			ExecutionStatus string `xml:"ExecutionStatus"`
			Description     string `xml:"Description"`
			CreationTime    string `xml:"CreationTime"`
		} `xml:"ListChangeSetsResult>Summaries>member"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return []map[string]any{}, err
	}
	out := make([]map[string]any, 0, len(parsed.Summaries))
	for _, cs := range parsed.Summaries {
		out = append(out, map[string]any{
			"ChangeSetId":     cs.ChangeSetId,
			"ChangeSetName":   cs.ChangeSetName,
			"StackId":         cs.StackId,
			"StackName":       cs.StackName,
			"Status":          cs.Status,
			"StatusReason":    cs.StatusReason,
			"ExecutionStatus": cs.ExecutionStatus,
			"Description":     cs.Description,
			"CreationTime":    cs.CreationTime,
			"Changes":         []map[string]any{},
		})
	}
	return out, nil
}

func parseCFNDescribeChangeSetXML(raw string) (map[string]any, error) {
	var parsed struct {
		Res struct {
			ChangeSetId     string `xml:"ChangeSetId"`
			ChangeSetName   string `xml:"ChangeSetName"`
			StackId         string `xml:"StackId"`
			StackName       string `xml:"StackName"`
			Status          string `xml:"Status"`
			StatusReason    string `xml:"StatusReason"`
			ExecutionStatus string `xml:"ExecutionStatus"`
			Description     string `xml:"Description"`
			CreationTime    string `xml:"CreationTime"`
			Changes         []struct {
				Type           string `xml:"Type"`
				ResourceChange struct {
					Action             string `xml:"Action"`
					LogicalResourceId  string `xml:"LogicalResourceId"`
					PhysicalResourceId string `xml:"PhysicalResourceId"`
					ResourceType       string `xml:"ResourceType"`
					Replacement        string `xml:"Replacement"`
				} `xml:"ResourceChange"`
			} `xml:"Changes>member"`
		} `xml:"DescribeChangeSetResult"`
	}
	if err := xml.Unmarshal([]byte(raw), &parsed); err != nil {
		return map[string]any{}, err
	}
	changes := make([]map[string]any, 0, len(parsed.Res.Changes))
	for _, ch := range parsed.Res.Changes {
		rc := ch.ResourceChange
		changes = append(changes, map[string]any{
			"Action":             rc.Action,
			"LogicalResourceId":  rc.LogicalResourceId,
			"PhysicalResourceId": rc.PhysicalResourceId,
			"ResourceType":       rc.ResourceType,
			"Replacement":        rc.Replacement,
		})
	}
	return map[string]any{
		"ChangeSetId":     parsed.Res.ChangeSetId,
		"ChangeSetName":   parsed.Res.ChangeSetName,
		"StackId":         parsed.Res.StackId,
		"StackName":       parsed.Res.StackName,
		"Status":          parsed.Res.Status,
		"StatusReason":    parsed.Res.StatusReason,
		"ExecutionStatus": parsed.Res.ExecutionStatus,
		"Description":     parsed.Res.Description,
		"CreationTime":    parsed.Res.CreationTime,
		"Changes":         changes,
	}, nil
}
