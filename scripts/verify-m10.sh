#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"
TMP_DIR="$(mktemp -d)"
umask 077

cleanup() {
  rm -rf "$TMP_DIR" >/dev/null 2>&1 || true
  curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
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

echo "[verify-m10] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes
for i in $(seq 1 30); do
  curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1 && break
  sleep 1
done

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1","us-west-2"]}' \
  "$PORTAL/api/arena/sessions")
SID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["session"]["id"])' <<<"$START_JSON")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
while IFS= read -r kv; do
  case "$kv" in AWS_*=*) export "${kv%%=*}=${kv#*=}" ;; esac
done < <(python3 -c 'import shlex,sys; [print(t) for t in shlex.split(sys.stdin.read()) if t.startswith("AWS_") and "=" in t]' <<<"$CLI_ENV")
CONSOLE="http://${SID}.console.localhost:8080"
echo "[verify-m10] Active session: $SID"

# Helper: url-encode in python
urlencode() {
  python3 -c 'import urllib.parse,sys; print(urllib.parse.quote(sys.argv[1], safe=""))' "$1"
}

# --- 1. DynamoDB (GSI, Put/Update/BatchWrite/BatchGet, TTL, PITR, Backup, Tags) ---
echo "[verify-m10] Testing DynamoDB M10 parity..."
TABLE_ARN=$(aws --endpoint-url "$GW" --region us-east-1 dynamodb create-table \
  --table-name m10-orders \
  --attribute-definitions AttributeName=pk,AttributeType=S AttributeName=sk,AttributeType=S AttributeName=status,AttributeType=S \
  --key-schema AttributeName=pk,KeyType=HASH AttributeName=sk,KeyType=RANGE \
  --global-secondary-indexes '[{"IndexName":"status-idx","KeySchema":[{"AttributeName":"status","KeyType":"HASH"}],"Projection":{"ProjectionType":"ALL"}}]' \
  --billing-mode PAY_PER_REQUEST \
  --query 'TableDescription.TableArn' --output text)
aws --endpoint-url "$GW" --region us-east-1 dynamodb wait table-exists --table-name m10-orders
aws --endpoint-url "$GW" --region us-east-1 dynamodb put-item --table-name m10-orders \
  --item '{"pk":{"S":"o1"},"sk":{"S":"v1"},"status":{"S":"NEW"}}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 dynamodb update-item --table-name m10-orders \
  --key '{"pk":{"S":"o1"},"sk":{"S":"v1"}}' \
  --update-expression 'SET #s = :s' \
  --expression-attribute-names '{"#s":"status"}' \
  --expression-attribute-values '{":s":{"S":"PAID"}}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 dynamodb batch-write-item --request-items '{
  "m10-orders": [
    {"PutRequest":{"Item":{"pk":{"S":"o2"},"sk":{"S":"v1"},"status":{"S":"NEW"}}}},
    {"PutRequest":{"Item":{"pk":{"S":"o3"},"sk":{"S":"v1"},"status":{"S":"NEW"}}}}
  ]
}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 dynamodb batch-get-item --request-items '{
  "m10-orders": {"Keys":[{"pk":{"S":"o1"},"sk":{"S":"v1"}},{"pk":{"S":"o2"},"sk":{"S":"v1"}}]}
}' --query 'length(Responses."m10-orders")' --output text | grep -q "2"
aws --endpoint-url "$GW" --region us-east-1 dynamodb update-time-to-live --table-name m10-orders \
  --time-to-live-specification Enabled=true,AttributeName=expiresAt >/dev/null
aws --endpoint-url "$GW" --region us-east-1 dynamodb update-continuous-backups --table-name m10-orders \
  --point-in-time-recovery-specification PointInTimeRecoveryEnabled=true >/dev/null
aws --endpoint-url "$GW" --region us-east-1 dynamodb create-backup --table-name m10-orders --backup-name m10-bak >/dev/null
aws --endpoint-url "$GW" --region us-east-1 dynamodb tag-resource --resource-arn "$TABLE_ARN" --tags Key=env,Value=m10 >/dev/null
echo "  [OK] DynamoDB verified"

# --- 2. SQS (DLQ, FIFO, RedrivePolicy, Send/Recv/ChangeVisibility, Tags, Purge) ---
echo "[verify-m10] Testing SQS M10 parity..."
DLQ_URL=$(aws --endpoint-url "$GW" --region us-east-1 sqs create-queue --queue-name m10-dlq --query 'QueueUrl' --output text)
DLQ_ARN=$(aws --endpoint-url "$GW" --region us-east-1 sqs get-queue-attributes --queue-url "$DLQ_URL" --attribute-names QueueArn --query 'Attributes.QueueArn' --output text)
Q_URL=$(aws --endpoint-url "$GW" --region us-east-1 sqs create-queue --queue-name m10-main --query 'QueueUrl' --output text)
SQS_ATTRS=$(python3 -c 'import json,sys; print(json.dumps({"RedrivePolicy": json.dumps({"deadLetterTargetArn": sys.argv[1], "maxReceiveCount": 3})}))' "$DLQ_ARN")
aws --endpoint-url "$GW" --region us-east-1 sqs set-queue-attributes --queue-url "$Q_URL" --attributes "$SQS_ATTRS" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 sqs create-queue --queue-name m10-orders.fifo --attributes FifoQueue=true,ContentBasedDeduplication=true >/dev/null
aws --endpoint-url "$GW" --region us-east-1 sqs send-message --queue-url "$Q_URL" --message-body '{"job":"m10"}' >/dev/null
RH=$(aws --endpoint-url "$GW" --region us-east-1 sqs receive-message --queue-url "$Q_URL" --max-number-of-messages 1 --query 'Messages[0].ReceiptHandle' --output text)
test -n "$RH" && test "$RH" != "None" || { echo "FAIL: SQS ReceiptHandle missing" >&2; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 sqs change-message-visibility --queue-url "$Q_URL" --receipt-handle "$RH" --visibility-timeout 10 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 sqs tag-queue --queue-url "$Q_URL" --tags env=m10 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 sqs purge-queue --queue-url "$Q_URL" >/dev/null
echo "  [OK] SQS verified"

# --- 3. SNS (Topic, SQS Sub, FilterPolicy, List, Tags, Unsubscribe) ---
echo "[verify-m10] Testing SNS M10 parity..."
TOPIC_ARN=$(aws --endpoint-url "$GW" --region us-east-1 sns create-topic --name m10-alerts --query 'TopicArn' --output text)
Q_ARN=$(aws --endpoint-url "$GW" --region us-east-1 sqs get-queue-attributes --queue-url "$Q_URL" --attribute-names QueueArn --query 'Attributes.QueueArn' --output text)
SUB_ARN=$(aws --endpoint-url "$GW" --region us-east-1 sns subscribe --topic-arn "$TOPIC_ARN" --protocol sqs --notification-endpoint "$Q_ARN" --attributes '{"FilterPolicy":"{\"severity\":[\"high\"]}"}' --query 'SubscriptionArn' --output text)
aws --endpoint-url "$GW" --region us-east-1 sns list-subscriptions-by-topic --topic-arn "$TOPIC_ARN" --query 'Subscriptions[0].Protocol' --output text | grep -q "sqs"
aws --endpoint-url "$GW" --region us-east-1 sns tag-resource --resource-arn "$TOPIC_ARN" --tags Key=env,Value=m10 >/dev/null
SUB_ARN2=$(aws --endpoint-url "$GW" --region us-east-1 sns subscribe --topic-arn "$TOPIC_ARN" --protocol email --notification-endpoint ops@example.com --query 'SubscriptionArn' --output text)
case "$SUB_ARN2" in
  arn:*) aws --endpoint-url "$GW" --region us-east-1 sns unsubscribe --subscription-arn "$SUB_ARN2" >/dev/null ;;
esac
echo "  [OK] SNS verified"

# --- 4. EventBridge + Scheduler ---
echo "[verify-m10] Testing EventBridge & Scheduler M10 parity..."
aws --endpoint-url "$GW" --region us-east-1 events create-event-bus --name m10-bus >/dev/null
aws --endpoint-url "$GW" --region us-east-1 events put-rule --name m10-rule --event-bus-name m10-bus --event-pattern '{"source":["arena.test"]}' --state ENABLED >/dev/null
aws --endpoint-url "$GW" --region us-east-1 events put-targets --rule m10-rule --event-bus-name m10-bus --targets "Id=t1,Arn=$Q_ARN" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 events list-targets-by-rule --rule m10-rule --event-bus-name m10-bus --query 'Targets[0].Id' --output text | grep -q "t1"
aws --endpoint-url "$GW" --region us-east-1 events disable-rule --name m10-rule --event-bus-name m10-bus >/dev/null
aws --endpoint-url "$GW" --region us-east-1 events enable-rule --name m10-rule --event-bus-name m10-bus >/dev/null

SCHED_ROLE_ARN=$(aws --endpoint-url "$GW" iam create-role --role-name M10SchedRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"scheduler.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
aws --endpoint-url "$GW" --region us-east-1 scheduler create-schedule-group --name m10-grp >/dev/null
aws --endpoint-url "$GW" --region us-east-1 scheduler create-schedule --name m10-sched --group-name m10-grp \
  --schedule-expression 'rate(1 hour)' --flexible-time-window Mode=OFF \
  --target "{\"Arn\":\"$Q_ARN\",\"RoleArn\":\"$SCHED_ROLE_ARN\"}" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 scheduler list-schedules --group-name m10-grp --query 'Schedules[0].Name' --output text | grep -q "m10-sched"
aws --endpoint-url "$GW" --region us-east-1 scheduler delete-schedule --name m10-sched --group-name m10-grp >/dev/null
echo "  [OK] EventBridge & Scheduler verified"

# --- 5. Step Functions ---
echo "[verify-m10] Testing Step Functions M10 parity..."
ROLE_ARN=$(aws --endpoint-url "$GW" iam create-role --role-name M10SfnRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"states.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
ASL='{"StartAt":"Validate","States":{"Validate":{"Type":"Pass","Next":"Check"},"Check":{"Type":"Choice","Choices":[{"Variable":"$.ok","BooleanEquals":true,"Next":"Done"}],"Default":"FailState"},"Done":{"Type":"Succeed"},"FailState":{"Type":"Fail"}}}'
SM_ARN=$(aws --endpoint-url "$GW" --region us-east-1 stepfunctions create-state-machine --name m10-flow --definition "$ASL" --role-arn "$ROLE_ARN" --query 'stateMachineArn' --output text)
aws --endpoint-url "$GW" --region us-east-1 stepfunctions describe-state-machine --state-machine-arn "$SM_ARN" --query 'name' --output text | grep -q "m10-flow"
aws --endpoint-url "$GW" --region us-east-1 stepfunctions update-state-machine --state-machine-arn "$SM_ARN" --definition "$ASL" >/dev/null
EXEC_ARN=$(aws --endpoint-url "$GW" --region us-east-1 stepfunctions start-execution --state-machine-arn "$SM_ARN" --input '{"ok":true}' --query 'executionArn' --output text)
EXEC_STATUS=""
for i in $(seq 1 15); do
  EXEC_STATUS=$(aws --endpoint-url "$GW" --region us-east-1 stepfunctions describe-execution --execution-arn "$EXEC_ARN" --query 'status' --output text)
  [ "$EXEC_STATUS" = "SUCCEEDED" ] && break
  sleep 1
done
test "$EXEC_STATUS" = "SUCCEEDED" || { echo "FAIL: Step Functions execution did not reach SUCCEEDED (got $EXEC_STATUS)" >&2; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 stepfunctions get-execution-history --execution-arn "$EXEC_ARN" --query 'length(events)' --output text | grep -qv '^0$'
aws --endpoint-url "$GW" --region us-east-1 stepfunctions list-executions --state-machine-arn "$SM_ARN" --query 'executions[0].executionArn' --output text | grep -q "$EXEC_ARN"
aws --endpoint-url "$GW" --region us-east-1 stepfunctions tag-resource --resource-arn "$SM_ARN" --tags key=env,value=m10 >/dev/null
echo "  [OK] Step Functions verified"

# --- 6. Kinesis + Firehose ---
echo "[verify-m10] Testing Kinesis & Firehose M10 parity..."
aws --endpoint-url "$GW" --region us-east-1 kinesis create-stream --stream-name m10-stream --shard-count 1 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kinesis wait stream-exists --stream-name m10-stream
aws --endpoint-url "$GW" --region us-east-1 kinesis put-records --stream-name m10-stream \
  --records '[{"Data":"aGVsbG8=","PartitionKey":"pk1"},{"Data":"d29ybGQ=","PartitionKey":"pk2"}]' --query 'FailedRecordCount' --output text | grep -q "^0$"
aws --endpoint-url "$GW" --region us-east-1 kinesis update-shard-count --stream-name m10-stream --target-shard-count 2 --scaling-type UNIFORM_SCALING >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kinesis add-tags-to-stream --stream-name m10-stream --tags env=m10 >/dev/null

aws --endpoint-url "$GW" --region us-east-1 s3api create-bucket --bucket m10-fh-dest >/dev/null
FH_ROLE_ARN=$(aws --endpoint-url "$GW" iam create-role --role-name M10FirehoseRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"firehose.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
aws --endpoint-url "$GW" --region us-east-1 firehose create-delivery-stream --delivery-stream-name m10-fh \
  --delivery-stream-type DirectPut \
  --s3-destination-configuration "BucketARN=arn:aws:s3:::m10-fh-dest,RoleARN=$FH_ROLE_ARN" >/dev/null
FH_ST=""
for i in $(seq 1 20); do
  FH_ST=$(aws --endpoint-url "$GW" --region us-east-1 firehose describe-delivery-stream --delivery-stream-name m10-fh --query 'DeliveryStreamDescription.DeliveryStreamStatus' --output text)
  [ "$FH_ST" = "ACTIVE" ] && break
  sleep 1
done
test "$FH_ST" = "ACTIVE" || { echo "FAIL: Firehose m10-fh did not reach ACTIVE (got $FH_ST)" >&2; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 firehose put-record --delivery-stream-name m10-fh --record '{"Data":"bTEwLWZpcmVob3NlCg=="}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 firehose list-delivery-streams --query 'DeliveryStreamNames[0]' --output text | grep -q "m10-fh"
echo "  [OK] Kinesis & Firehose verified"

# --- 7. RDS & ElastiCache ---
echo "[verify-m10] Testing RDS & ElastiCache M10 parity..."
aws --endpoint-url "$GW" --region us-east-1 rds describe-db-snapshots >/dev/null
aws --endpoint-url "$GW" --region us-east-1 rds create-db-parameter-group --db-parameter-group-name m10-pg15 --db-parameter-group-family postgres15 --description "m10 test" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 rds delete-db-parameter-group --db-parameter-group-name m10-pg15 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elasticache describe-replication-groups >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elasticache describe-snapshots >/dev/null
echo "  [OK] RDS & ElastiCache verified"

# --- 8. All 11 M10 BFF endpoints (strict errors=={} and non-empty data checks) ---
echo "[verify-m10] Verifying all 11 M10 BFF endpoints..."
RESOLVE_ARGS=(--resolve "${SID}.console.localhost:8080:127.0.0.1")
check_bff() {
  local label="$1" url="$2" expr="$3"
  local body
  body=$(curl -fsS "${RESOLVE_ARGS[@]}" "$url")
  python3 -c '
import json, sys
label, expr = sys.argv[1], sys.argv[2]
data = json.loads(sys.stdin.read())
errs = data.get("errors")
if errs not in (None, {}):
    raise SystemExit(f"FAIL [{label}]: non-empty errors={errs}")
if not eval(expr, {"d": data}):
    raise SystemExit(f"FAIL [{label}]: assertion {expr} failed on {json.dumps(data)[:400]}")
' "$label" "$expr" <<<"$body"
}
check_bff "dynamodb-detail" "$CONSOLE/api/console/dynamodb/tables/m10-orders/detail?region=us-east-1" \
  'any(g.get("IndexName") == "status-idx" for g in d.get("table", {}).get("GlobalSecondaryIndexes", [])) and len(d.get("backups", [])) >= 1 and len(d.get("tags", [])) >= 1'
check_bff "sqs-detail" "$CONSOLE/api/console/sqs/queues/detail?url=$(urlencode "$Q_URL")&region=us-east-1" \
  '"QueueArn" in d.get("attributes", {}) and d.get("tags", {}).get("env") == "m10"'
check_bff "sns-detail" "$CONSOLE/api/console/sns/topics/detail?arn=$(urlencode "$TOPIC_ARN")&region=us-east-1" \
  'any(s.get("Protocol") == "sqs" for s in d.get("subscriptions", [])) and any(t.get("Key") == "env" and t.get("Value") == "m10" for t in d.get("tags", []))'
check_bff "events-targets" "$CONSOLE/api/console/events/rules/m10-rule/targets?bus=m10-bus&region=us-east-1" \
  'any(t.get("Id") == "t1" for t in d.get("targets", []))'
check_bff "scheduler-overview" "$CONSOLE/api/console/scheduler/overview?region=us-east-1" \
  'any(g.get("Name") == "m10-grp" for g in d.get("groups", []))'
check_bff "sfn-detail" "$CONSOLE/api/console/states/machines/detail?arn=$(urlencode "$SM_ARN")&region=us-east-1" \
  'd.get("state_machine", {}).get("name") == "m10-flow" and len(d.get("executions", [])) >= 1'
check_bff "sfn-history" "$CONSOLE/api/console/states/executions/history?arn=$(urlencode "$EXEC_ARN")&region=us-east-1" \
  'len(d.get("events", [])) >= 1'
check_bff "kinesis-detail" "$CONSOLE/api/console/kinesis/streams/m10-stream/detail?region=us-east-1" \
  'len(d.get("stream", {}).get("Shards", [])) >= 1'
check_bff "firehose-overview" "$CONSOLE/api/console/firehose/overview?region=us-east-1" \
  'any(s.get("DeliveryStreamName") == "m10-fh" for s in d.get("streams", [])) and d.get("truncated") is False'
check_bff "rds-extras" "$CONSOLE/api/console/rds/extras?region=us-east-1" \
  'isinstance(d.get("snapshots"), list) and isinstance(d.get("parameter_groups"), list)'
check_bff "elasticache-extras" "$CONSOLE/api/console/elasticache/extras?region=us-east-1" \
  'isinstance(d.get("replication_groups"), list) and isinstance(d.get("snapshots"), list)'
echo "  [OK] All 11 M10 BFF endpoints verified"

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
sleep 1
assert_zero_leaks "post-verify-m10"
echo "verify-m10 PASSED!"
