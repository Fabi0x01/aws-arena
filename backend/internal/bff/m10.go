package bff

import (
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/url"
	"strings"
)

func (h *Handler) registerM10Routes() {
	// --- DynamoDB Table Detail ---
	h.mux.HandleFunc("GET /api/console/dynamodb/tables/{name}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		name := r.PathValue("name")
		tblReq, _ := json.Marshal(map[string]string{"TableName": name})
		code, body := h.callGateway(r.Context(), caller, reg, "dynamodb", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "DynamoDB_20120810.DescribeTable", "Content-Type": "application/x-amz-json-1.0"}, tblReq)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var desc struct {
			Table map[string]any `json:"Table"`
		}
		_ = json.Unmarshal([]byte(body), &desc)
		errs := map[string]string{}

		var ttl any
		if c, b := h.callGateway(r.Context(), caller, reg, "dynamodb", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "DynamoDB_20120810.DescribeTimeToLive", "Content-Type": "application/x-amz-json-1.0"}, tblReq); c < 400 {
			var p struct {
				TimeToLiveDescription any `json:"TimeToLiveDescription"`
			}
			if json.Unmarshal([]byte(b), &p) == nil {
				ttl = p.TimeToLiveDescription
			}
		} else {
			errs["ttl"] = b
		}
		var pitr any
		if c, b := h.callGateway(r.Context(), caller, reg, "dynamodb", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "DynamoDB_20120810.DescribeContinuousBackups", "Content-Type": "application/x-amz-json-1.0"}, tblReq); c < 400 {
			var p struct {
				ContinuousBackupsDescription any `json:"ContinuousBackupsDescription"`
			}
			if json.Unmarshal([]byte(b), &p) == nil {
				pitr = p.ContinuousBackupsDescription
			}
		} else {
			errs["pitr"] = b
		}
		backups := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "dynamodb", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "DynamoDB_20120810.ListBackups", "Content-Type": "application/x-amz-json-1.0"}, tblReq); c < 400 {
			var p struct {
				BackupSummaries []any `json:"BackupSummaries"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.BackupSummaries != nil {
				backups = p.BackupSummaries
			}
		} else {
			errs["backups"] = b
		}
		tags := []any{}
		if tableARN, ok := desc.Table["TableArn"].(string); ok && tableARN != "" {
			tagReq, _ := json.Marshal(map[string]string{"ResourceArn": tableARN})
			if c, b := h.callGateway(r.Context(), caller, reg, "dynamodb", http.MethodPost, "/",
				map[string]string{"X-Amz-Target": "DynamoDB_20120810.ListTagsOfResource", "Content-Type": "application/x-amz-json-1.0"}, tagReq); c < 400 {
				var p struct {
					Tags []any `json:"Tags"`
				}
				if json.Unmarshal([]byte(b), &p) == nil && p.Tags != nil {
					tags = p.Tags
				}
			} else {
				errs["tags"] = b
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"table":   desc.Table,
			"ttl":     ttl,
			"pitr":    pitr,
			"backups": backups,
			"tags":    tags,
			"errors":  errs,
		})
	})

	// --- SQS Queue Detail ---
	h.mux.HandleFunc("GET /api/console/sqs/queues/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		qURL := strings.TrimSpace(r.URL.Query().Get("url"))
		if qURL == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url query parameter is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		attrReq, _ := json.Marshal(map[string]any{"QueueUrl": qURL, "AttributeNames": []string{"All"}})
		code, body := h.callGateway(r.Context(), caller, reg, "sqs", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AmazonSQS.GetQueueAttributes", "Content-Type": "application/x-amz-json-1.0"}, attrReq)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var attrs struct {
			Attributes map[string]string `json:"Attributes"`
		}
		_ = json.Unmarshal([]byte(body), &attrs)
		if attrs.Attributes == nil {
			attrs.Attributes = map[string]string{}
		}
		tags := map[string]string{}
		errs := map[string]string{}
		tagReq, _ := json.Marshal(map[string]string{"QueueUrl": qURL})
		if c, b := h.callGateway(r.Context(), caller, reg, "sqs", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AmazonSQS.ListQueueTags", "Content-Type": "application/x-amz-json-1.0"}, tagReq); c < 400 {
			var p struct {
				Tags map[string]string `json:"Tags"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Tags != nil {
				tags = p.Tags
			}
		} else {
			errs["tags"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"url":        qURL,
			"attributes": attrs.Attributes,
			"tags":       tags,
			"errors":     errs,
		})
	})

	// --- SNS Topic Detail ---
	h.mux.HandleFunc("GET /api/console/sns/topics/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		arn := strings.TrimSpace(r.URL.Query().Get("arn"))
		if arn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "arn query parameter is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		form := url.Values{"Action": {"GetTopicAttributes"}, "TopicArn": {arn}}
		code, body := h.callGateway(r.Context(), caller, reg, "sns", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(form.Encode()))
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		attrs := map[string]string{}
		for _, entry := range parseXMLBlocks(body, "entry", []string{"key", "value"}) {
			if entry["key"] != "" {
				attrs[entry["key"]] = entry["value"]
			}
		}
		errs := map[string]string{}
		subs := []map[string]string{}
		sForm := url.Values{"Action": {"ListSubscriptionsByTopic"}, "TopicArn": {arn}}
		if c, b := h.callGateway(r.Context(), caller, reg, "sns", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(sForm.Encode())); c < 400 {
			subs = parseXMLBlocks(b, "member", []string{"SubscriptionArn", "Owner", "Protocol", "Endpoint", "TopicArn"})
		} else {
			errs["subscriptions"] = b
		}
		tags := []map[string]string{}
		tForm := url.Values{"Action": {"ListTagsForResource"}, "ResourceArn": {arn}}
		if c, b := h.callGateway(r.Context(), caller, reg, "sns", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte(tForm.Encode())); c < 400 {
			tags = parseXMLBlocks(b, "member", []string{"Key", "Value"})
		} else {
			errs["tags"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"arn":           arn,
			"attributes":    attrs,
			"subscriptions": subs,
			"tags":          tags,
			"errors":        errs,
		})
	})

	// --- EventBridge Rule Targets ---
	h.mux.HandleFunc("GET /api/console/events/rules/{name}/targets", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		name := r.PathValue("name")
		payload := map[string]string{"Rule": name}
		if bus := strings.TrimSpace(r.URL.Query().Get("bus")); bus != "" {
			payload["EventBusName"] = bus
		}
		raw, _ := json.Marshal(payload)
		code, body := h.callGateway(r.Context(), caller, reg, "events", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSEvents.ListTargetsByRule", "Content-Type": "application/x-amz-json-1.1"}, raw)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var parsed struct {
			Targets []any `json:"Targets"`
		}
		_ = json.Unmarshal([]byte(body), &parsed)
		if parsed.Targets == nil {
			parsed.Targets = []any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"targets": parsed.Targets})
	})

	// --- EventBridge Scheduler Overview ---
	h.mux.HandleFunc("GET /api/console/scheduler/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		groups := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "scheduler", http.MethodGet, "/schedule-groups", nil, nil); c < 400 {
			var p struct {
				ScheduleGroups []any `json:"ScheduleGroups"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.ScheduleGroups != nil {
				groups = p.ScheduleGroups
			}
		} else {
			errs["groups"] = b
		}
		schedules := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "scheduler", http.MethodGet, "/schedules", nil, nil); c < 400 {
			var p struct {
				Schedules []any `json:"Schedules"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Schedules != nil {
				schedules = p.Schedules
			}
		} else {
			errs["schedules"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"groups":    groups,
			"schedules": schedules,
			"errors":    errs,
		})
	})

	// --- Step Functions State Machine Detail ---
	h.mux.HandleFunc("GET /api/console/states/machines/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		arn := strings.TrimSpace(r.URL.Query().Get("arn"))
		if arn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "arn query parameter is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		raw, _ := json.Marshal(map[string]string{"stateMachineArn": arn})
		code, body := h.callGateway(r.Context(), caller, reg, "states", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSStepFunctions.DescribeStateMachine", "Content-Type": "application/x-amz-json-1.0"}, raw)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var sm map[string]any
		_ = json.Unmarshal([]byte(body), &sm)
		errs := map[string]string{}
		executions := []any{}
		if c, b := h.callGateway(r.Context(), caller, reg, "states", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSStepFunctions.ListExecutions", "Content-Type": "application/x-amz-json-1.0"}, raw); c < 400 {
			var p struct {
				Executions []any `json:"executions"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Executions != nil {
				executions = p.Executions
			}
		} else {
			errs["executions"] = b
		}
		tags := []any{}
		tagRaw, _ := json.Marshal(map[string]string{"resourceArn": arn})
		if c, b := h.callGateway(r.Context(), caller, reg, "states", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSStepFunctions.ListTagsForResource", "Content-Type": "application/x-amz-json-1.0"}, tagRaw); c < 400 {
			var p struct {
				Tags []any `json:"tags"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Tags != nil {
				tags = p.Tags
			}
		} else {
			errs["tags"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"state_machine": sm,
			"executions":    executions,
			"tags":          tags,
			"errors":        errs,
		})
	})

	// --- Step Functions Execution History ---
	h.mux.HandleFunc("GET /api/console/states/executions/history", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		arn := strings.TrimSpace(r.URL.Query().Get("arn"))
		if arn == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "arn query parameter is required"})
			return
		}
		reg := h.resolveRegion(r, sess)
		raw, _ := json.Marshal(map[string]string{"executionArn": arn})
		code, body := h.callGateway(r.Context(), caller, reg, "states", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSStepFunctions.DescribeExecution", "Content-Type": "application/x-amz-json-1.0"}, raw)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var exec map[string]any
		_ = json.Unmarshal([]byte(body), &exec)
		events := []any{}
		errs := map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "states", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "AWSStepFunctions.GetExecutionHistory", "Content-Type": "application/x-amz-json-1.0"}, raw); c < 400 {
			var p struct {
				Events []any `json:"events"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Events != nil {
				events = p.Events
			}
		} else {
			errs["history"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"execution": exec,
			"events":    events,
			"errors":    errs,
		})
	})

	// --- Kinesis Stream Detail ---
	h.mux.HandleFunc("GET /api/console/kinesis/streams/{name}/detail", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		name := r.PathValue("name")
		raw, _ := json.Marshal(map[string]string{"StreamName": name})
		code, body := h.callGateway(r.Context(), caller, reg, "kinesis", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "Kinesis_20131202.DescribeStream", "Content-Type": "application/x-amz-json-1.1"}, raw)
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var desc struct {
			StreamDescription map[string]any `json:"StreamDescription"`
		}
		_ = json.Unmarshal([]byte(body), &desc)
		tags := []any{}
		errs := map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "kinesis", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "Kinesis_20131202.ListTagsForStream", "Content-Type": "application/x-amz-json-1.1"}, raw); c < 400 {
			var p struct {
				Tags []any `json:"Tags"`
			}
			if json.Unmarshal([]byte(b), &p) == nil && p.Tags != nil {
				tags = p.Tags
			}
		} else {
			errs["tags"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"stream": desc.StreamDescription,
			"tags":   tags,
			"errors": errs,
		})
	})

	// --- Firehose Overview ---
	h.mux.HandleFunc("GET /api/console/firehose/overview", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		code, body := h.callGateway(r.Context(), caller, reg, "firehose", http.MethodPost, "/",
			map[string]string{"X-Amz-Target": "Firehose_20150804.ListDeliveryStreams", "Content-Type": "application/x-amz-json-1.1"}, []byte("{}"))
		if code >= 400 {
			writeJSON(w, code, map[string]string{"error": body})
			return
		}
		var list struct {
			DeliveryStreamNames []string `json:"DeliveryStreamNames"`
		}
		_ = json.Unmarshal([]byte(body), &list)
		if list.DeliveryStreamNames == nil {
			list.DeliveryStreamNames = []string{}
		}
		details := []any{}
		errs := map[string]string{}
		limit := len(list.DeliveryStreamNames)
		truncated := false
		if limit > 20 {
			limit = 20
			truncated = true
		}
		for _, dn := range list.DeliveryStreamNames[:limit] {
			raw, _ := json.Marshal(map[string]string{"DeliveryStreamName": dn})
			if c, b := h.callGateway(r.Context(), caller, reg, "firehose", http.MethodPost, "/",
				map[string]string{"X-Amz-Target": "Firehose_20150804.DescribeDeliveryStream", "Content-Type": "application/x-amz-json-1.1"}, raw); c < 400 {
				var p struct {
					DeliveryStreamDescription any `json:"DeliveryStreamDescription"`
				}
				if json.Unmarshal([]byte(b), &p) == nil && p.DeliveryStreamDescription != nil {
					details = append(details, p.DeliveryStreamDescription)
				}
			} else {
				errs[dn] = b
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"stream_names": list.DeliveryStreamNames,
			"streams":      details,
			"truncated":    truncated,
			"errors":       errs,
		})
	})

	// --- RDS Extras ---
	h.mux.HandleFunc("GET /api/console/rds/extras", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		snapshots := []map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "rds", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeDBSnapshots")); c < 400 {
			snapshots = parseXMLBlocks(b, "DBSnapshot", []string{"DBSnapshotIdentifier", "DBInstanceIdentifier", "Engine", "Status", "SnapshotCreateTime"})
		} else {
			errs["snapshots"] = b
		}
		subnetGroups := []map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "rds", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeDBSubnetGroups")); c < 400 {
			subnetGroups = parseXMLBlocks(b, "DBSubnetGroup", []string{"DBSubnetGroupName", "DBSubnetGroupDescription", "VpcId", "SubnetGroupStatus"})
		} else {
			errs["subnet_groups"] = b
		}
		paramGroups := []map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "rds", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeDBParameterGroups")); c < 400 {
			paramGroups = parseXMLBlocks(b, "DBParameterGroup", []string{"DBParameterGroupName", "DBParameterGroupFamily", "Description"})
		} else {
			errs["parameter_groups"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"snapshots":        snapshots,
			"subnet_groups":    subnetGroups,
			"parameter_groups": paramGroups,
			"errors":           errs,
		})
	})

	// --- ElastiCache Extras ---
	h.mux.HandleFunc("GET /api/console/elasticache/extras", func(w http.ResponseWriter, r *http.Request) {
		sess := h.deps.Sessions.Active()
		if sess == nil {
			writeJSON(w, http.StatusGone, map[string]string{"error": "session_expired"})
			return
		}
		caller := h.resolveCaller(r, sess.ID)
		if h.deps.Gateway == nil || caller == nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gateway unavailable"})
			return
		}
		reg := h.resolveRegion(r, sess)
		errs := map[string]string{}
		repGroups := []map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "elasticache", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeReplicationGroups")); c < 400 {
			repGroups = parseReplicationGroupsXML(b)
		} else {
			errs["replication_groups"] = b
		}
		snapshots := []map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "elasticache", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeSnapshots")); c < 400 {
			snapshots = parseXMLBlocks(b, "Snapshot", []string{"SnapshotName", "CacheClusterId", "Engine", "SnapshotStatus"})
		} else {
			errs["snapshots"] = b
		}
		subnetGroups := []map[string]string{}
		if c, b := h.callGateway(r.Context(), caller, reg, "elasticache", http.MethodPost, "/",
			map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, []byte("Action=DescribeCacheSubnetGroups")); c < 400 {
			subnetGroups = parseXMLBlocks(b, "CacheSubnetGroup", []string{"CacheSubnetGroupName", "CacheSubnetGroupDescription", "VpcId"})
		} else {
			errs["subnet_groups"] = b
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"replication_groups": repGroups,
			"snapshots":          snapshots,
			"subnet_groups":      subnetGroups,
			"errors":             errs,
		})
	})
}

func parseReplicationGroupsXML(xmlBody string) []map[string]string {
	var parsed struct {
		Groups []struct {
			ID          string `xml:"ReplicationGroupId"`
			Description string `xml:"Description"`
			Status      string `xml:"Status"`
			NodeGroups  []struct {
				PrimaryEndpoint struct {
					Address string `xml:"Address"`
					Port    string `xml:"Port"`
				} `xml:"PrimaryEndpoint"`
			} `xml:"NodeGroups>NodeGroup"`
		} `xml:"DescribeReplicationGroupsResult>ReplicationGroupsList>ReplicationGroup"`
		AltGroups []struct {
			ID          string `xml:"ReplicationGroupId"`
			Description string `xml:"Description"`
			Status      string `xml:"Status"`
			NodeGroups  []struct {
				PrimaryEndpoint struct {
					Address string `xml:"Address"`
					Port    string `xml:"Port"`
				} `xml:"PrimaryEndpoint"`
			} `xml:"NodeGroups>NodeGroup"`
		} `xml:"ReplicationGroup"`
	}
	if err := xml.Unmarshal([]byte(xmlBody), &parsed); err != nil {
		return parseXMLBlocks(xmlBody, "ReplicationGroup", []string{"ReplicationGroupId", "Description", "Status"})
	}
	src := parsed.Groups
	if len(src) == 0 {
		src = parsed.AltGroups
	}
	out := make([]map[string]string, 0, len(src))
	for _, g := range src {
		item := map[string]string{
			"ReplicationGroupId": g.ID,
			"Description":        g.Description,
			"Status":             g.Status,
		}
		for _, ng := range g.NodeGroups {
			if ng.PrimaryEndpoint.Address != "" {
				ep := ng.PrimaryEndpoint.Address
				if ng.PrimaryEndpoint.Port != "" {
					ep += ":" + ng.PrimaryEndpoint.Port
				}
				item["PrimaryEndpoint"] = ep
				break
			}
		}
		out = append(out, item)
	}
	return out
}
