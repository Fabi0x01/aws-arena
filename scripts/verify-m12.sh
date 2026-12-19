#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"
TMP_DIR="$(mktemp -d)"
umask 077

cleanup() {
  rm -rf "$TMP_DIR" >/dev/null 2>&1 || true
  curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
}
trap cleanup EXIT

assert_zero_leaks() {
  local label="$1"
  local ctrs nets vols kinds
  ctrs=$(docker ps -aq --filter label=aws-arena.session | wc -l | tr -d ' ')
  nets=$(docker network ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
  vols=$(docker volume ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
  kinds=$(kind get clusters 2>/dev/null | grep -c '^arena-' || true)
  echo "[$label] containers=$ctrs networks=$nets volumes=$vols kind_clusters=$kinds"
  if [ "$ctrs" != "0" ] || [ "$nets" != "0" ] || [ "$vols" != "0" ] || [ "$kinds" != "0" ]; then
    echo "FAIL: resource leak detected at $label" >&2
    exit 1
  fi
}

echo "[verify-m12] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes
for i in $(seq 1 30); do
  curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null

curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1","us-west-2"]}' \
  "$PORTAL/api/arena/sessions")
SID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["session"]["id"])' <<<"$START_JSON")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
while IFS= read -r kv; do
  case "$kv" in AWS_*=*) export "${kv%%=*}=${kv#*=}" ;; esac
done < <(python3 -c 'import shlex,sys; [print(t) for t in shlex.split(sys.stdin.read()) if t.startswith("AWS_") and "=" in t]' <<<"$CLI_ENV")
CONSOLE="http://${SID}.console.localhost:8080"
RESOLVE_ARGS=(--resolve "${SID}.console.localhost:8080:127.0.0.1")
echo "[verify-m12] Active session: $SID"

# --- 1. CloudWatch Logs ---
echo "[verify-m12] Testing CloudWatch Logs..."
aws --endpoint-url "$GW" --region us-east-1 logs create-log-group --log-group-name /m12/app >/dev/null
aws --endpoint-url "$GW" --region us-east-1 logs put-retention-policy --log-group-name /m12/app --retention-in-days 7 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 logs create-log-stream --log-group-name /m12/app --log-stream-name s1 >/dev/null
NOW_MS=$(( $(date +%s) * 1000 ))
aws --endpoint-url "$GW" --region us-east-1 logs put-log-events --log-group-name /m12/app --log-stream-name s1 \
  --log-events "timestamp=$NOW_MS,message=ERROR failed db conn" "timestamp=$((NOW_MS+1000)),message=INFO ok" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 logs filter-log-events --log-group-name /m12/app --filter-pattern ERROR \
  --query 'events[0].message' --output text | grep -q "ERROR failed db conn"
aws --endpoint-url "$GW" --region us-east-1 logs put-metric-filter --log-group-name /m12/app --filter-name err-count \
  --filter-pattern ERROR --metric-transformations metricName=Errors,metricNamespace=M12,metricValue=1 >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/logs/metric-filters?logGroupName=%2Fm12%2Fapp&region=us-east-1" | grep -q "err-count"
curl -fsS "${RESOLVE_ARGS[@]}" -X POST -H 'Content-Type: application/json' \
  -d '{"logGroupName":"/m12/app","queryString":"fields @timestamp, @message | limit 5","minutes":60,"region":"us-east-1"}' \
  "$CONSOLE/api/console/logs/insights-query" | grep -q "ERROR failed db conn"
curl -fsS "${RESOLVE_ARGS[@]}" -X POST -H 'Content-Type: application/json' \
  -d '{"logGroupName":"/m12/app","filterPattern":"ERROR","limit":10,"region":"us-east-1"}' \
  "$CONSOLE/api/console/logs/filter" | grep -q "ERROR failed db conn"
echo "  [OK] CloudWatch Logs verified"

# --- 2. CloudWatch Metrics, Alarms & Dashboards ---
echo "[verify-m12] Testing CloudWatch Metrics/Alarms/Dashboards..."
aws --endpoint-url "$GW" --region us-east-1 cloudwatch put-metric-data --namespace M12/App --metric-name Latency --value 42.5 --unit Milliseconds >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudwatch put-metric-alarm --alarm-name m12-high-lat \
  --namespace M12/App --metric-name Latency --statistic Average --period 60 --evaluation-periods 1 \
  --threshold 50 --comparison-operator GreaterThanThreshold >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudwatch set-alarm-state --alarm-name m12-high-lat --state-value ALARM --state-reason "verify-m12" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudwatch put-dashboard --dashboard-name m12-dash \
  --dashboard-body '{"widgets":[{"type":"metric","x":0,"y":0,"width":12,"height":6,"properties":{"metrics":[["M12/App","Latency"]],"region":"us-east-1","title":"Latency"}}]}' >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudwatch/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "unexpected errors: %r" % (d.get("errors"),)
assert any(a.get("AlarmName") == "m12-high-lat" and a.get("StateValue") == "ALARM" for a in d.get("alarms", [])), "missing ALARM state"
assert any(x.get("DashboardName") == "m12-dash" for x in d.get("dashboards", [])), "missing dashboard"
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudwatch/metric-stats?namespace=M12%2FApp&metricName=Latency&stat=Average&period=60&minutes=60&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert len(d.get("datapoints", [])) >= 1, "expected >=1 metric datapoint"
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudwatch/dashboard?name=m12-dash&region=us-east-1" | grep -q "M12/App"
echo "  [OK] CloudWatch verified"

# --- 3. CloudTrail ---
echo "[verify-m12] Testing CloudTrail..."
aws --endpoint-url "$GW" --region us-east-1 s3api create-bucket --bucket m12-audit-bucket >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api put-bucket-policy --bucket m12-audit-bucket \
  --policy '{"Version":"2012-10-17","Statement":[{"Sid":"AuditAcl","Effect":"Allow","Principal":{"Service":["cloudtrail.amazonaws.com","config.amazonaws.com"]},"Action":"s3:GetBucketAcl","Resource":"arn:aws:s3:::m12-audit-bucket"},{"Sid":"CloudTrailPut","Effect":"Allow","Principal":{"Service":"cloudtrail.amazonaws.com"},"Action":"s3:PutObject","Resource":"arn:aws:s3:::m12-audit-bucket/AWSLogs/111111111111/*","Condition":{"StringEquals":{"aws:SourceAccount":"111111111111"}}},{"Sid":"ConfigPut","Effect":"Allow","Principal":{"Service":"config.amazonaws.com"},"Action":"s3:PutObject","Resource":"arn:aws:s3:::m12-audit-bucket/*"}]}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudtrail create-trail --name m12-trail --s3-bucket-name m12-audit-bucket >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudtrail update-trail --name m12-trail --is-multi-region-trail --enable-log-file-validation >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudtrail start-logging --name m12-trail >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudtrail put-event-selectors --trail-name m12-trail --event-selectors '[{"ReadWriteType":"All","IncludeManagementEvents":true}]' >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudtrail/trail-detail?name=m12-trail&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "unexpected errors: %r" % (d.get("errors"),)
assert d.get("status", {}).get("IsLogging") is True, "trail not logging"
assert len(d.get("event_selectors", [])) >= 1, "missing event selectors"
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudtrail/events?service=logs&status=allowed&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert len(d.get("events", [])) >= 1, "expected filtered audit events"
'
echo "  [OK] CloudTrail verified"

# --- 4. AWS Config (tests role_sync.go mirroring M12ConfigRole + iam:PassRole) ---
echo "[verify-m12] Testing AWS Config..."
CFG_ROLE=$(aws --endpoint-url "$GW" iam create-role --role-name M12ConfigRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"config.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
aws --endpoint-url "$GW" --region us-east-1 configservice put-configuration-recorder \
  --configuration-recorder "name=default,roleARN=$CFG_ROLE" \
  --recording-group allSupported=true,includeGlobalResourceTypes=true >/dev/null
aws --endpoint-url "$GW" --region us-east-1 configservice put-delivery-channel \
  --delivery-channel "name=default,s3BucketName=m12-audit-bucket" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 configservice start-configuration-recorder --configuration-recorder-name default >/dev/null
aws --endpoint-url "$GW" --region us-east-1 configservice put-config-rule \
  --config-rule '{"ConfigRuleName":"s3-public-read","Source":{"Owner":"AWS","SourceIdentifier":"S3_BUCKET_PUBLIC_READ_PROHIBITED"}}' >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/config/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "unexpected errors: %r" % (d.get("errors"),)
assert any(s.get("recording") is True for s in d.get("recorder_statuses", [])), "recorder not recording"
assert any(r.get("ConfigRuleName") == "s3-public-read" for r in d.get("rules", [])), "missing config rule"
'
echo "  [OK] AWS Config verified"

# --- 5. Amazon GuardDuty ---
echo "[verify-m12] Testing Amazon GuardDuty..."
DET_ID=$(aws --endpoint-url "$GW" --region us-east-1 guardduty create-detector --enable --query 'DetectorId' --output text)
aws --endpoint-url "$GW" --region us-east-1 guardduty update-detector --detector-id "$DET_ID" --finding-publishing-frequency FIFTEEN_MINUTES >/dev/null
aws --endpoint-url "$GW" --region us-east-1 guardduty create-sample-findings --detector-id "$DET_ID" --finding-types "UnauthorizedAccess:EC2/SSHBruteForce" >/dev/null
FID=$(aws --endpoint-url "$GW" --region us-east-1 guardduty list-findings --detector-id "$DET_ID" --query 'FindingIds[0]' --output text)
aws --endpoint-url "$GW" --region us-east-1 guardduty archive-findings --detector-id "$DET_ID" --finding-ids "$FID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 guardduty unarchive-findings --detector-id "$DET_ID" --finding-ids "$FID" >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/guardduty/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "unexpected errors: %r" % (d.get("errors"),)
assert len(d.get("detectors", [])) >= 1, "missing detector"
assert len(d.get("findings", [])) >= 1, "missing finding"
'
echo "  [OK] GuardDuty verified"

# --- 6. AWS X-Ray ---
echo "[verify-m12] Testing AWS X-Ray..."
NOW_S=$(date +%s)
HEX_T=$(printf "%08x" "$NOW_S")
TRACE_ID="1-${HEX_T}-0123456789abcdef01234567"
SEG1="{\"name\":\"frontend\",\"id\":\"1111111111111111\",\"trace_id\":\"${TRACE_ID}\",\"start_time\":${NOW_S}.1,\"end_time\":${NOW_S}.4,\"http\":{\"request\":{\"method\":\"GET\",\"url\":\"http://app/api\"},\"response\":{\"status\":200}},\"subsegments\":[{\"id\":\"2222222222222222\",\"name\":\"orders-api\",\"start_time\":${NOW_S}.15,\"end_time\":${NOW_S}.35,\"namespace\":\"remote\"}]}"
SEG2="{\"name\":\"orders-api\",\"id\":\"3333333333333333\",\"parent_id\":\"2222222222222222\",\"trace_id\":\"${TRACE_ID}\",\"start_time\":${NOW_S}.16,\"end_time\":${NOW_S}.34,\"http\":{\"request\":{\"method\":\"POST\",\"url\":\"http://orders/create\"},\"response\":{\"status\":200}}}"
aws --endpoint-url "$GW" --region us-east-1 xray put-trace-segments --trace-segment-documents "$SEG1" "$SEG2" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 xray create-group --group-name m12-faults --filter-expression "fault = true" >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/xray/overview?minutes=60&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "unexpected errors: %r" % (d.get("errors"),)
assert len(d.get("service_graph", [])) >= 2, "expected >=2 service graph nodes"
assert any(g.get("GroupName") == "m12-faults" for g in d.get("groups", [])), "missing xray group"
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/xray/trace?id=${TRACE_ID}&region=us-east-1" | grep -q "orders-api"
echo "  [OK] X-Ray verified"

curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
sleep 1
assert_zero_leaks "post-verify-m12"
echo "verify-m12 PASSED!"
