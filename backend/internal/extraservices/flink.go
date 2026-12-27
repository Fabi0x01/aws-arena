package extraservices

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/Fabi0x01/aws-arena/backend/internal/gateway"
	"github.com/Fabi0x01/aws-arena/backend/internal/sts"
)

const (
	kindFlinkApp  = "flink_app"
	kindFlinkSnap = "flink_snap"
	kindFlinkTags = "flink_tags"
)

func (s *Service) handleFlink(w http.ResponseWriter, r *http.Request, p *gateway.ParsedRequest, c *sts.CallerIdentity) bool {
	ctx, sid, acct, reg := r.Context(), c.SessionID, c.AccountID, p.Region
	if reg == "" {
		reg = "us-east-1"
	}
	var req map[string]any
	_ = json.Unmarshal(p.RawBody, &req)
	str := func(k string) string {
		v, _ := req[k].(string)
		return v
	}
	now := float64(time.Now().UTC().Unix())

	switch p.Operation {
	case "CreateApplication":
		name := str("ApplicationName")
		if name == "" {
			writeErr(w, http.StatusBadRequest, "InvalidArgumentException", "ApplicationName is required")
			return true
		}
		rt := str("RuntimeEnvironment")
		if rt == "" {
			rt = "FLINK-1_20"
		}
		arn := fmt.Sprintf("arn:aws:kinesisanalytics:%s:%s:application/%s", reg, acct, name)
		app := map[string]any{
			"ApplicationARN":                      arn,
			"ApplicationName":                     name,
			"ApplicationDescription":              str("ApplicationDescription"),
			"RuntimeEnvironment":                  rt,
			"ServiceExecutionRole":                str("ServiceExecutionRole"),
			"ApplicationStatus":                   "READY",
			"ApplicationVersionId":                1,
			"CreateTimestamp":                     now,
			"LastUpdateTimestamp":                 now,
			"ApplicationConfigurationDescription": req["ApplicationConfiguration"],
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindFlinkApp, name, app)
		writeJSON11(w, http.StatusOK, map[string]any{"ApplicationDetail": app})
		return true

	case "DescribeApplication":
		var app map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindFlinkApp, str("ApplicationName"), &app); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Application not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ApplicationDetail": app})
		return true

	case "UpdateApplication":
		name := str("ApplicationName")
		var app map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindFlinkApp, name, &app); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Application not found")
			return true
		}
		ver := 1
		if vf, ok := app["ApplicationVersionId"].(float64); ok {
			ver = int(vf)
		}
		app["ApplicationVersionId"] = ver + 1
		app["LastUpdateTimestamp"] = now
		if cfg, ok := req["ApplicationConfigurationUpdate"]; ok && cfg != nil {
			app["ApplicationConfigurationDescription"] = cfg
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindFlinkApp, name, app)
		writeJSON11(w, http.StatusOK, map[string]any{"ApplicationDetail": app})
		return true

	case "DeleteApplication":
		_ = s.store.Delete(ctx, sid, acct, reg, kindFlinkApp, str("ApplicationName"))
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "ListApplications":
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindFlinkApp)
		summaries := make([]map[string]any, 0, len(all))
		for _, app := range all {
			summaries = append(summaries, map[string]any{
				"ApplicationName":      app["ApplicationName"],
				"ApplicationARN":       app["ApplicationARN"],
				"ApplicationStatus":    app["ApplicationStatus"],
				"ApplicationVersionId": app["ApplicationVersionId"],
				"RuntimeEnvironment":   app["RuntimeEnvironment"],
			})
		}
		writeJSON11(w, http.StatusOK, map[string]any{"ApplicationSummaries": summaries})
		return true

	case "StartApplication", "StopApplication":
		name := str("ApplicationName")
		var app map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindFlinkApp, name, &app); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Application not found")
			return true
		}
		if p.Operation == "StartApplication" {
			app["ApplicationStatus"] = "RUNNING"
		} else {
			app["ApplicationStatus"] = "READY"
		}
		app["LastUpdateTimestamp"] = now
		_ = s.store.Put(ctx, sid, acct, reg, kindFlinkApp, name, app)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "CreateApplicationSnapshot":
		appName := str("ApplicationName")
		snapName := str("SnapshotName")
		snap := map[string]any{
			"SnapshotName":              snapName,
			"SnapshotStatus":            "READY",
			"ApplicationVersionId":      1,
			"SnapshotCreationTimestamp": now,
			"ApplicationName":           appName,
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindFlinkSnap, appName+"|"+snapName, snap)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "DescribeApplicationSnapshot":
		var snap map[string]any
		if ok, _ := s.store.Get(ctx, sid, acct, reg, kindFlinkSnap, str("ApplicationName")+"|"+str("SnapshotName"), &snap); !ok {
			writeErr(w, http.StatusNotFound, "ResourceNotFoundException", "Snapshot not found")
			return true
		}
		writeJSON11(w, http.StatusOK, map[string]any{"SnapshotDetails": snap})
		return true

	case "ListApplicationSnapshots":
		appName := str("ApplicationName")
		all, _ := ListTyped[map[string]any](ctx, s.store, sid, acct, reg, kindFlinkSnap)
		out := make([]map[string]any, 0)
		for _, sn := range all {
			if appName == "" || sn["ApplicationName"] == appName {
				out = append(out, sn)
			}
		}
		writeJSON11(w, http.StatusOK, map[string]any{"SnapshotSummaries": out})
		return true

	case "DeleteApplicationSnapshot":
		_ = s.store.Delete(ctx, sid, acct, reg, kindFlinkSnap, str("ApplicationName")+"|"+str("SnapshotName"))
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "TagResource":
		arn := str("ResourceARN")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindFlinkTags, arn, &tags)
		if rawTags, ok := req["Tags"].([]any); ok {
			for _, it := range rawTags {
				if m, ok := it.(map[string]any); ok {
					k, _ := m["Key"].(string)
					v, _ := m["Value"].(string)
					if k != "" {
						tags[k] = v
					}
				}
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindFlinkTags, arn, tags)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "UntagResource":
		arn := str("ResourceARN")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindFlinkTags, arn, &tags)
		if rawKeys, ok := req["TagKeys"].([]any); ok {
			for _, it := range rawKeys {
				if k, ok := it.(string); ok {
					delete(tags, k)
				}
			}
		}
		_ = s.store.Put(ctx, sid, acct, reg, kindFlinkTags, arn, tags)
		writeJSON11(w, http.StatusOK, map[string]any{})
		return true

	case "ListTagsForResource":
		arn := str("ResourceARN")
		tags := map[string]string{}
		_, _ = s.store.Get(ctx, sid, acct, reg, kindFlinkTags, arn, &tags)
		out := make([]map[string]string, 0, len(tags))
		for k, v := range tags {
			out = append(out, map[string]string{"Key": k, "Value": v})
		}
		writeJSON11(w, http.StatusOK, map[string]any{"Tags": out})
		return true
	}
	return false
}
