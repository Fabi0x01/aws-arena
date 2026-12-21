package resgroups

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Fabi0x01/aws-arena/backend/internal/db"
	"github.com/Fabi0x01/aws-arena/backend/internal/iam"
)

type Aggregator struct {
	db   *db.Store
	eval *iam.Evaluator
}

func NewAggregator(d *db.Store, eval *iam.Evaluator) *Aggregator {
	return &Aggregator{db: d, eval: eval}
}

func extractTagsMap(v any) map[string]string {
	out := map[string]string{}
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok {
				out[k] = s
			}
		}
	case map[string]string:
		for k, val := range t {
			out[k] = val
		}
	case []any:
		for _, item := range t {
			if m, ok := item.(map[string]any); ok {
				k, _ := m["Key"].(string)
				if k == "" {
					k, _ = m["key"].(string)
				}
				val, _ := m["Value"].(string)
				if val == "" {
					val, _ = m["value"].(string)
				}
				if k != "" {
					out[k] = val
				}
			}
		}
	}
	return out
}

func resourceTypeFromARN(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 6 {
		return "unknown"
	}
	svc := parts[2]
	res := parts[5]
	if svc == "s3" {
		return "s3:bucket"
	}
	if idx := strings.IndexAny(res, "/:"); idx > 0 {
		return svc + ":" + res[:idx]
	}
	return svc + ":" + res
}

func ec2KindToResType(kind string) string {
	switch kind {
	case "natgw":
		return "natgateway"
	case "igw":
		return "internet-gateway"
	case "rtb":
		return "route-table"
	case "sg":
		return "security-group"
	case "nacl":
		return "network-acl"
	case "tgw":
		return "transit-gateway"
	case "tgw_attach":
		return "transit-gateway-attachment"
	case "tgw_rtb":
		return "transit-gateway-route-table"
	case "lt", "launch_template":
		return "launch-template"
	case "vpce":
		return "vpc-endpoint"
	default:
		return kind
	}
}

func arnAccountID(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 6 {
		return ""
	}
	return parts[4]
}

func firstStringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func arnMatches(m map[string]any, targetARN string) bool {
	if targetARN == "" {
		return false
	}
	for _, k := range []string{
		"arn", "Arn",
		"LoadBalancerArn", "TargetGroupArn",
		"clusterArn", "ClusterArn",
		"serviceArn", "ServiceArn",
		"taskArn", "TaskArn",
		"taskDefinitionArn", "TaskDefinitionArn",
		"repositoryArn", "RepositoryArn",
		"nodegroupArn", "addonArn",
	} {
		if s, ok := m[k].(string); ok && s == targetARN {
			return true
		}
	}
	return false
}

func mergeResource(byARN map[string]*TaggedResource, r TaggedResource) {
	if r.ARN == "" {
		return
	}
	if r.Tags == nil {
		r.Tags = map[string]string{}
	}
	if existing, ok := byARN[r.ARN]; ok {
		for k, v := range r.Tags {
			existing.Tags[k] = v
		}
		return
	}
	byARN[r.ARN] = &r
}

// ListAll returns all tagged and discoverable resources across the 8 Go stores + overlay.
func (a *Aggregator) ListAll(ctx context.Context, sid, acct string) ([]TaggedResource, error) {
	byARN := map[string]*TaggedResource{}

	// 1. ec2_resources
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, kind, id, data_json FROM ec2_resources WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, reg, kind, id, raw string
			if rows.Scan(&aID, &reg, &kind, &id, &raw) != nil {
				continue
			}
			var m map[string]any
			if json.Unmarshal([]byte(raw), &m) != nil {
				continue
			}
			rt := ec2KindToResType(kind)
			arn := fmt.Sprintf("arn:aws:ec2:%s:%s:%s/%s", reg, aID, rt, id)
			tags := extractTagsMap(m["Tags"])
			if len(tags) == 0 {
				tags = extractTagsMap(m["tags"])
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "ec2:" + rt, AccountID: aID, Region: reg, Tags: tags})
		}
		rows.Close()
	}

	// 2. iam_principals
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, arn, kind, data_json FROM iam_principals WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, arn, kind, raw string
			if rows.Scan(&aID, &arn, &kind, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			tags := extractTagsMap(m["tags"])
			if len(tags) == 0 {
				tags = extractTagsMap(m["Tags"])
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "iam:" + kind, AccountID: aID, Region: "us-east-1", Tags: tags})
		}
		rows.Close()
	}

	// 3. lambda_functions + lambda_tags
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, name, data_json FROM lambda_functions WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, reg, name, raw string
			if rows.Scan(&aID, &reg, &name, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			arn, _ := m["FunctionArn"].(string)
			if arn == "" {
				arn = fmt.Sprintf("arn:aws:lambda:%s:%s:function:%s", reg, aID, name)
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "lambda:function", AccountID: aID, Region: reg, Tags: map[string]string{}})
		}
		rows.Close()
	}
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT resource_arn, key, value FROM lambda_tags WHERE session_id=?`, sid); err == nil {
		for rows.Next() {
			var arn, k, v string
			if rows.Scan(&arn, &k, &v) != nil {
				continue
			}
			if acct != "" && !strings.Contains(arn, ":"+acct+":") {
				continue
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: resourceTypeFromARN(arn), AccountID: acct, Tags: map[string]string{k: v}})
		}
		rows.Close()
	}

	// 4. elbv2_resources
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, kind, id, data_json FROM elbv2_resources WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, reg, kind, id, raw string
			if rows.Scan(&aID, &reg, &kind, &id, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			arn := firstStringField(m, "arn", "LoadBalancerArn", "TargetGroupArn")
			if arn == "" {
				continue
			}
			tags := extractTagsMap(m["tags"])
			if len(tags) == 0 {
				tags = extractTagsMap(m["Tags"])
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "elasticloadbalancing:" + kind, AccountID: aID, Region: reg, Tags: tags})
		}
		rows.Close()
	}

	// 5. ecr_repositories
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, name, data_json FROM ecr_repositories WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, reg, name, raw string
			if rows.Scan(&aID, &reg, &name, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			arn := firstStringField(m, "repositoryArn", "RepositoryArn")
			if arn == "" {
				arn = fmt.Sprintf("arn:aws:ecr:%s:%s:repository/%s", reg, aID, name)
			}
			tags := extractTagsMap(m["_tags"])
			if len(tags) == 0 {
				tags = extractTagsMap(m["tags"])
			}
			if len(tags) == 0 {
				tags = extractTagsMap(m["Tags"])
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "ecr:repository", AccountID: aID, Region: reg, Tags: tags})
		}
		rows.Close()
	}

	// 6. ecs_resources
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, kind, id, data_json FROM ecs_resources WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, reg, kind, id, raw string
			if rows.Scan(&aID, &reg, &kind, &id, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			arn := firstStringField(m, "clusterArn", "serviceArn", "taskArn", "taskDefinitionArn", "ClusterArn", "ServiceArn", "TaskArn")
			if arn == "" {
				arn = fmt.Sprintf("arn:aws:ecs:%s:%s:%s/%s", reg, aID, kind, id)
			}
			tags := extractTagsMap(m["tags"])
			if len(tags) == 0 {
				tags = extractTagsMap(m["Tags"])
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "ecs:" + kind, AccountID: aID, Region: reg, Tags: tags})
		}
		rows.Close()
	}

	// 7. eks_resources
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT account_id, region, kind, id, data_json FROM eks_resources WHERE session_id=? AND (?='' OR account_id=?)`,
		sid, acct, acct); err == nil {
		for rows.Next() {
			var aID, reg, kind, id, raw string
			if rows.Scan(&aID, &reg, &kind, &id, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			arn := firstStringField(m, "arn", "nodegroupArn", "addonArn", "Arn")
			if arn == "" {
				arn = fmt.Sprintf("arn:aws:eks:%s:%s:%s/%s", reg, aID, kind, id)
			}
			tags := extractTagsMap(m["tags"])
			if len(tags) == 0 {
				tags = extractTagsMap(m["Tags"])
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "eks:" + kind, AccountID: aID, Region: reg, Tags: tags})
		}
		rows.Close()
	}

	// 8. org_entities + org_tags
	orgTagsByID := map[string]map[string]string{}
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT resource_id, key, value FROM org_tags WHERE session_id=?`, sid); err == nil {
		for rows.Next() {
			var rid, k, v string
			if rows.Scan(&rid, &k, &v) == nil {
				if orgTagsByID[rid] == nil {
					orgTagsByID[rid] = map[string]string{}
				}
				orgTagsByID[rid][k] = v
			}
		}
		rows.Close()
	}
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT kind, id, data_json FROM org_entities WHERE session_id=? AND kind IN ('account','ou')`, sid); err == nil {
		for rows.Next() {
			var kind, id, raw string
			if rows.Scan(&kind, &id, &raw) != nil {
				continue
			}
			var m map[string]any
			_ = json.Unmarshal([]byte(raw), &m)
			arn := firstStringField(m, "Arn", "arn")
			if arn == "" {
				continue
			}
			ownerAcct := arnAccountID(arn)
			if acct != "" && ownerAcct != "" && ownerAcct != acct {
				continue
			}
			mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: "organizations:" + kind, AccountID: ownerAcct, Region: "us-east-1", Tags: orgTagsByID[id]})
		}
		rows.Close()
	}

	// 9. resource_tags_overlay
	if rows, err := a.db.ReadDB().QueryContext(ctx,
		`SELECT resource_arn, key, value FROM resource_tags_overlay WHERE session_id=?`, sid); err == nil {
		for rows.Next() {
			var arn, k, v string
			if rows.Scan(&arn, &k, &v) == nil {
				ownerAcct := arnAccountID(arn)
				if acct != "" && ownerAcct != "" && ownerAcct != acct {
					continue
				}
				mergeResource(byARN, TaggedResource{ARN: arn, ResourceType: resourceTypeFromARN(arn), AccountID: ownerAcct, Tags: map[string]string{k: v}})
			}
		}
		rows.Close()
	}

	out := make([]TaggedResource, 0, len(byARN))
	for _, r := range byARN {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ARN < out[j].ARN })
	return out, nil
}

// TagARN dispatches write-through tag updates to the owning Go store (or overlay fallback).
func (a *Aggregator) TagARN(ctx context.Context, sid, callerAcct, arn string, tags map[string]string) error {
	if len(tags) == 0 {
		return nil
	}
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) < 6 {
		return NewStore(a.db).PutOverlayTags(ctx, sid, arn, tags)
	}
	if callerAcct != "" && parts[4] != "" && parts[4] != callerAcct {
		return fmt.Errorf("cross-account tagging denied for ARN %s (caller %s)", arn, callerAcct)
	}
	svc := parts[2]
	res := parts[5]

	switch svc {
	case "ec2":
		if idx := strings.Index(res, "/"); idx > 0 {
			id := res[idx+1:]
			return a.mutateEC2Tags(ctx, sid, callerAcct, id, tags, nil)
		}
	case "iam":
		if err := a.mutateIAMTags(ctx, sid, callerAcct, arn, tags, nil); err == nil {
			if a.eval != nil {
				a.eval.Invalidate(sid)
			}
			return nil
		}
	case "lambda":
		for k, v := range tags {
			_, _ = a.db.WriteDB().ExecContext(ctx,
				`INSERT INTO lambda_tags (session_id, resource_arn, key, value) VALUES (?, ?, ?, ?)
				 ON CONFLICT(session_id, resource_arn, key) DO UPDATE SET value=excluded.value`,
				sid, arn, k, v)
		}
		return nil
	case "organizations":
		if idx := strings.LastIndex(res, "/"); idx >= 0 {
			rid := res[idx+1:]
			for k, v := range tags {
				_, _ = a.db.WriteDB().ExecContext(ctx,
					`INSERT INTO org_tags (session_id, resource_id, key, value) VALUES (?, ?, ?, ?)
					 ON CONFLICT(session_id, resource_id, key) DO UPDATE SET value=excluded.value`,
					sid, rid, k, v)
			}
			return nil
		}
	case "ecs":
		if err := a.mutateArrayTags(ctx, sid, callerAcct, "ecs_resources", "tags", arn, tags, nil); err == nil {
			return nil
		}
	case "eks":
		if err := a.mutateMapTags(ctx, sid, callerAcct, "eks_resources", "tags", arn, tags, nil); err == nil {
			return nil
		}
	case "ecr":
		if err := a.mutateMapTags(ctx, sid, callerAcct, "ecr_repositories", "_tags", arn, tags, nil); err == nil {
			return nil
		}
	case "elasticloadbalancing":
		if err := a.mutateMapTags(ctx, sid, callerAcct, "elbv2_resources", "tags", arn, tags, nil); err == nil {
			return nil
		}
	}
	return NewStore(a.db).PutOverlayTags(ctx, sid, arn, tags)
}

func (a *Aggregator) UntagARN(ctx context.Context, sid, callerAcct, arn string, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) >= 6 {
		if callerAcct != "" && parts[4] != "" && parts[4] != callerAcct {
			return fmt.Errorf("cross-account untagging denied for ARN %s (caller %s)", arn, callerAcct)
		}
		svc := parts[2]
		res := parts[5]
		switch svc {
		case "ec2":
			if idx := strings.Index(res, "/"); idx > 0 {
				_ = a.mutateEC2Tags(ctx, sid, callerAcct, res[idx+1:], nil, keys)
			}
		case "iam":
			if err := a.mutateIAMTags(ctx, sid, callerAcct, arn, nil, keys); err == nil && a.eval != nil {
				a.eval.Invalidate(sid)
			}
		case "lambda":
			for _, k := range keys {
				_, _ = a.db.WriteDB().ExecContext(ctx, `DELETE FROM lambda_tags WHERE session_id=? AND resource_arn=? AND key=?`, sid, arn, k)
			}
		case "organizations":
			if idx := strings.LastIndex(res, "/"); idx >= 0 {
				rid := res[idx+1:]
				for _, k := range keys {
					_, _ = a.db.WriteDB().ExecContext(ctx, `DELETE FROM org_tags WHERE session_id=? AND resource_id=? AND key=?`, sid, rid, k)
				}
			}
		case "ecs":
			_ = a.mutateArrayTags(ctx, sid, callerAcct, "ecs_resources", "tags", arn, nil, keys)
		case "eks":
			_ = a.mutateMapTags(ctx, sid, callerAcct, "eks_resources", "tags", arn, nil, keys)
		case "ecr":
			_ = a.mutateMapTags(ctx, sid, callerAcct, "ecr_repositories", "_tags", arn, nil, keys)
		case "elasticloadbalancing":
			_ = a.mutateMapTags(ctx, sid, callerAcct, "elbv2_resources", "tags", arn, nil, keys)
		}
	}
	return NewStore(a.db).DeleteOverlayTags(ctx, sid, arn, keys)
}

func (a *Aggregator) mutateEC2Tags(ctx context.Context, sid, callerAcct, id string, add map[string]string, del []string) error {
	var kind, raw string
	err := a.db.ReadDB().QueryRowContext(ctx,
		`SELECT kind, data_json FROM ec2_resources WHERE session_id=? AND (?='' OR account_id=?) AND id=? LIMIT 1`, sid, callerAcct, callerAcct, id).Scan(&kind, &raw)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return err
	}
	tags := extractTagsMap(m["Tags"])
	if len(tags) == 0 {
		tags = extractTagsMap(m["tags"])
	}
	for k, v := range add {
		tags[k] = v
	}
	for _, k := range del {
		delete(tags, k)
	}
	m["tags"] = tags
	delete(m, "Tags")
	updated, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = a.db.WriteDB().ExecContext(ctx,
		`UPDATE ec2_resources SET data_json=? WHERE session_id=? AND (?='' OR account_id=?) AND kind=? AND id=?`, string(updated), sid, callerAcct, callerAcct, kind, id)
	return err
}

func (a *Aggregator) mutateIAMTags(ctx context.Context, sid, callerAcct, arn string, add map[string]string, del []string) error {
	var raw string
	err := a.db.ReadDB().QueryRowContext(ctx,
		`SELECT data_json FROM iam_principals WHERE session_id=? AND (?='' OR account_id=?) AND arn=?`, sid, callerAcct, callerAcct, arn).Scan(&raw)
	if err != nil {
		return err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return err
	}
	tags := extractTagsMap(m["tags"])
	if len(tags) == 0 {
		tags = extractTagsMap(m["Tags"])
	}
	for k, v := range add {
		tags[k] = v
	}
	for _, k := range del {
		delete(tags, k)
	}
	m["tags"] = tags
	delete(m, "Tags")
	updated, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = a.db.WriteDB().ExecContext(ctx,
		`UPDATE iam_principals SET data_json=? WHERE session_id=? AND (?='' OR account_id=?) AND arn=?`, string(updated), sid, callerAcct, callerAcct, arn)
	return err
}

func (a *Aggregator) mutateMapTags(ctx context.Context, sid, callerAcct, table, field, arn string, add map[string]string, del []string) error {
	rows, err := a.db.ReadDB().QueryContext(ctx, fmt.Sprintf(`SELECT rowid, data_json FROM %s WHERE session_id=? AND (?='' OR account_id=?)`, table), sid, callerAcct, callerAcct)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rid int64
		var raw string
		if rows.Scan(&rid, &raw) != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil {
			continue
		}
		if !arnMatches(m, arn) {
			continue
		}
		tags := extractTagsMap(m[field])
		if len(tags) == 0 && field != "Tags" {
			tags = extractTagsMap(m["Tags"])
		}
		for k, v := range add {
			tags[k] = v
		}
		for _, k := range del {
			delete(tags, k)
		}
		m[field] = tags
		updated, err := json.Marshal(m)
		if err != nil {
			return err
		}
		_, err = a.db.WriteDB().ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET data_json=? WHERE rowid=?`, table), string(updated), rid)
		return err
	}
	return fmt.Errorf("not found")
}

func (a *Aggregator) mutateArrayTags(ctx context.Context, sid, callerAcct, table, field, arn string, add map[string]string, del []string) error {
	rows, err := a.db.ReadDB().QueryContext(ctx, fmt.Sprintf(`SELECT rowid, data_json FROM %s WHERE session_id=? AND (?='' OR account_id=?)`, table), sid, callerAcct, callerAcct)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var rid int64
		var raw string
		if rows.Scan(&rid, &raw) != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) != nil {
			continue
		}
		if !arnMatches(m, arn) {
			continue
		}
		tags := extractTagsMap(m[field])
		if len(tags) == 0 && field != "Tags" {
			tags = extractTagsMap(m["Tags"])
		}
		for k, v := range add {
			tags[k] = v
		}
		for _, k := range del {
			delete(tags, k)
		}
		arr := make([]map[string]string, 0, len(tags))
		for k, v := range tags {
			arr = append(arr, map[string]string{"key": k, "value": v})
		}
		m[field] = arr
		updated, err := json.Marshal(m)
		if err != nil {
			return err
		}
		_, err = a.db.WriteDB().ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET data_json=? WHERE rowid=?`, table), string(updated), rid)
		return err
	}
	return fmt.Errorf("not found")
}

func FilterResources(all []TaggedResource, typeFilters []string, tagFilters []TagFilter, requireTags bool) []TaggedResource {
	typeSet := map[string]bool{}
	for _, tf := range typeFilters {
		norm := strings.ToLower(strings.TrimSpace(tf))
		if norm == "" || norm == "aws::allsupported" {
			continue
		}
		// Convert CloudFormation style AWS::EC2::VPC -> ec2:vpc
		norm = strings.TrimPrefix(norm, "aws::")
		norm = strings.ReplaceAll(norm, "::", ":")
		typeSet[norm] = true
	}

	out := make([]TaggedResource, 0)
	for _, r := range all {
		if requireTags && len(r.Tags) == 0 && len(tagFilters) == 0 {
			continue
		}
		if len(typeSet) > 0 {
			rt := strings.ToLower(r.ResourceType)
			svcPrefix := strings.SplitN(rt, ":", 2)[0]
			if !typeSet[rt] && !typeSet[svcPrefix] {
				continue
			}
		}
		ok := true
		for _, tf := range tagFilters {
			val, exists := r.Tags[tf.Key]
			if !exists {
				ok = false
				break
			}
			if len(tf.Values) > 0 {
				matched := false
				for _, want := range tf.Values {
					if val == want {
						matched = true
						break
					}
				}
				if !matched {
					ok = false
					break
				}
			}
		}
		if ok {
			out = append(out, r)
		}
	}
	return out
}
