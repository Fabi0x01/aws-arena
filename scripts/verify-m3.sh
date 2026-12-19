#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GW="http://127.0.0.1:4566"
API="http://127.0.0.1:8080/api/arena"

cleanup_core() {
  curl -sf -X DELETE "$API/sessions/current" >/dev/null 2>&1 || true
  rm -rf /tmp/verify-m3-*
  docker rm -f aws-arena-core >/dev/null 2>&1 || true
}
trap cleanup_core EXIT

echo "[verify-m3] Step 1: Build images & start aws-arena-core"
"$ROOT/setup.sh" --yes

for i in $(seq 1 30); do
  if curl -sf "$API/scenarios" >/dev/null 2>&1; then
    break
  fi
  sleep 0.5
done
SCEN_COUNT="$(curl -sf "$API/scenarios" | python3 -c 'import sys,json; print(len(json.load(sys.stdin)["scenarios"]))')"
echo "  Loaded scenarios: $SCEN_COUNT"
if [ "$SCEN_COUNT" -lt 10 ]; then
  echo "Expected at least 10 scenarios (3 M1 + 3 M2 + 4 M3), got $SCEN_COUNT" >&2
  exit 1
fi

start_session() {
  local scen="$1"
  local resp
  resp="$(curl -sf -X POST "$API/sessions" -H 'Content-Type: application/json' -d "{\"scenario_id\":\"$scen\",\"replace\":true}")"
  local env_line
  env_line="$(echo "$resp" | python3 -c 'import sys,json; print(json.load(sys.stdin)["cli_env"])')"
  unset AWS_SESSION_TOKEN
  eval "$env_line"
}

assert_check() {
  local scen="$1"
  local expect="$2"
  local chk_json
  chk_json="$(curl -sf -X POST "$API/sessions/current/check")"
  local got
  got="$(echo "$chk_json" | python3 -c 'import sys,json; print(json.load(sys.stdin)["all_passed"])')"
  if [ "$got" != "$expect" ]; then
    echo "Scenario $scen: expected all_passed=$expect, got $got -> $chk_json" >&2
    exit 1
  fi
}

echo "[verify-m3] Step 2: Live multi-language Lambda + CloudWatch Logs"
start_session ""
ROLE_ARN="$(aws --endpoint-url "$GW" iam create-role \
  --role-name VerifyLambdaRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query Role.Arn --output text)"

mkdir -p /tmp/verify-m3-py /tmp/verify-m3-node
cat > /tmp/verify-m3-py/index.py <<'PYEOF'
def handler(event, context):
    return {"lang": "python", "echo": event.get("msg", "")}
PYEOF
(cd /tmp/verify-m3-py && python3 -c 'import zipfile; z=zipfile.ZipFile("/tmp/verify-m3-py.zip","w"); z.write("index.py"); z.close()')

cat > /tmp/verify-m3-node/index.mjs <<'JSEOF'
export const handler = async (event) => ({ lang: "node", echo: event.msg || "" });
JSEOF
(cd /tmp/verify-m3-node && python3 -c 'import zipfile; z=zipfile.ZipFile("/tmp/verify-m3-node.zip","w"); z.write("index.mjs"); z.close()')

aws --endpoint-url "$GW" lambda create-function \
  --function-name verify-py \
  --runtime python3.12 \
  --handler index.handler \
  --role "$ROLE_ARN" \
  --zip-file fileb:///tmp/verify-m3-py.zip >/dev/null

aws --endpoint-url "$GW" lambda invoke \
  --function-name verify-py \
  --cli-binary-format raw-in-base64-out \
  --payload '{"msg":"hi-py"}' /tmp/verify-m3-py-out.json >/dev/null
grep -q '"python"' /tmp/verify-m3-py-out.json
grep -q '"hi-py"' /tmp/verify-m3-py-out.json
# Second invoke reuses warm container.
aws --endpoint-url "$GW" lambda invoke \
  --function-name verify-py \
  --cli-binary-format raw-in-base64-out \
  --payload '{"msg":"warm"}' /tmp/verify-m3-py-out2.json >/dev/null
grep -q '"warm"' /tmp/verify-m3-py-out2.json
echo "  [OK] Python 3.12 Lambda invoked (cold + warm reuse)"

aws --endpoint-url "$GW" lambda create-function \
  --function-name verify-node \
  --runtime nodejs22.x \
  --handler index.handler \
  --role "$ROLE_ARN" \
  --zip-file fileb:///tmp/verify-m3-node.zip >/dev/null
aws --endpoint-url "$GW" lambda invoke \
  --function-name verify-node \
  --cli-binary-format raw-in-base64-out \
  --payload '{"msg":"hi-node"}' /tmp/verify-m3-node-out.json >/dev/null
grep -q '"node"' /tmp/verify-m3-node-out.json
echo "  [OK] Node.js 22 Lambda invoked"

echo "[verify-m3] Step 3: Live M3 AWS services via Go Gateway"
# DynamoDB
aws --endpoint-url "$GW" dynamodb create-table \
  --table-name verify-items \
  --attribute-definitions AttributeName=id,AttributeType=S \
  --key-schema AttributeName=id,KeyType=HASH \
  --billing-mode PAY_PER_REQUEST >/dev/null
for i in $(seq 1 20); do
  ST="$(aws --endpoint-url "$GW" dynamodb describe-table --table-name verify-items --query Table.TableStatus --output text)"
  [ "$ST" = "ACTIVE" ] && break
  sleep 0.5
done
aws --endpoint-url "$GW" dynamodb put-item --table-name verify-items --item '{"id":{"S":"k1"},"v":{"S":"ok"}}' >/dev/null
aws --endpoint-url "$GW" dynamodb get-item --table-name verify-items --key '{"id":{"S":"k1"}}' | grep -q '"ok"'
echo "  [OK] DynamoDB"

# SQS + SNS + EventBridge + Step Functions
QURL="$(aws --endpoint-url "$GW" sqs create-queue --queue-name verify-q --query QueueUrl --output text)"
aws --endpoint-url "$GW" sqs send-message --queue-url "$QURL" --message-body "hello-sqs" >/dev/null
aws --endpoint-url "$GW" sqs receive-message --queue-url "$QURL" | grep -q "hello-sqs"
aws --endpoint-url "$GW" sns create-topic --name verify-topic >/dev/null
aws --endpoint-url "$GW" events put-rule --name verify-rule --schedule-expression "rate(5 minutes)" >/dev/null
aws --endpoint-url "$GW" stepfunctions list-state-machines >/dev/null
echo "  [OK] SQS, SNS, EventBridge, Step Functions"

# Kinesis
aws --endpoint-url "$GW" kinesis create-stream --stream-name verify-stream --shard-count 1 >/dev/null
for i in $(seq 1 20); do
  ST="$(aws --endpoint-url "$GW" kinesis describe-stream --stream-name verify-stream --query StreamDescription.StreamStatus --output text)"
  [ "$ST" = "ACTIVE" ] && break
  sleep 0.5
done
echo "  [OK] Kinesis"

# API Gateway v1/v2 + Cognito + CloudFront edge cache
aws --endpoint-url "$GW" apigateway create-rest-api --name verify-rest >/dev/null
aws --endpoint-url "$GW" apigatewayv2 create-api --name verify-http --protocol-type HTTP >/dev/null
aws --endpoint-url "$GW" cognito-idp create-user-pool --pool-name verify-pool >/dev/null
aws --endpoint-url "$GW" s3 mb s3://verify-cf-origin >/dev/null
echo "edge-hello" > /tmp/verify-m3-index.html
aws --endpoint-url "$GW" s3 cp /tmp/verify-m3-index.html s3://verify-cf-origin/index.html >/dev/null
DIST_ID="$(aws --endpoint-url "$GW" cloudfront create-distribution \
  --origin-domain-name verify-cf-origin.s3.us-east-1.amazonaws.com \
  --default-root-object index.html \
  --query Distribution.Id --output text)"
DIST_HOST="$(echo "$DIST_ID" | tr '[:upper:]' '[:lower:]').cf.ingress.localhost:8080"
HDR1="$(curl -sSi -H "Host: $DIST_HOST" "http://127.0.0.1:8080/index.html")"
echo "$HDR1" | grep -qi "X-Cache: Miss from cloudfront"
echo "$HDR1" | grep -q "edge-hello"
HDR2="$(curl -sSi -H "Host: $DIST_HOST" "http://127.0.0.1:8080/index.html")"
echo "$HDR2" | grep -qi "X-Cache: Hit from cloudfront"
echo "  [OK] APIGW v1/v2, Cognito, CloudFront (X-Cache Miss -> Hit)"

# ELBv2
VPC_ID="$(aws --endpoint-url "$GW" ec2 create-vpc --cidr-block 10.90.0.0/16 --query Vpc.VpcId --output text)"
SUB_ID="$(aws --endpoint-url "$GW" ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.90.1.0/24 --query Subnet.SubnetId --output text)"
SG_ID="$(aws --endpoint-url "$GW" ec2 create-security-group --vpc-id "$VPC_ID" --group-name verify-elb-sg --description "test" --query GroupId --output text)"
LB_ARN="$(aws --endpoint-url "$GW" elbv2 create-load-balancer --name verify-alb --subnets "$SUB_ID" --security-groups "$SG_ID" --query 'LoadBalancers[0].LoadBalancerArn' --output text)"
TG_ARN="$(aws --endpoint-url "$GW" elbv2 create-target-group --name verify-tg --protocol HTTP --port 80 --vpc-id "$VPC_ID" --query 'TargetGroups[0].TargetGroupArn' --output text)"
aws --endpoint-url "$GW" elbv2 create-listener --load-balancer-arn "$LB_ARN" --protocol HTTP --port 80 --default-actions "Type=forward,TargetGroupArn=$TG_ARN" >/dev/null
echo "  [OK] ELBv2"

# RDS + ElastiCache + Secrets Manager + SSM + CloudWatch + CloudTrail
aws --endpoint-url "$GW" rds create-db-instance --db-instance-identifier verify-pg --db-instance-class db.t3.micro --engine postgres --master-username postgres --master-user-password arena-pass-1 >/dev/null
aws --endpoint-url "$GW" elasticache create-cache-cluster --cache-cluster-id verify-redis --engine redis --cache-node-type cache.t3.micro --num-cache-nodes 1 >/dev/null
aws --endpoint-url "$GW" secretsmanager create-secret --name verify/secret --secret-string '{"k":"v"}' >/dev/null
aws --endpoint-url "$GW" secretsmanager get-secret-value --secret-id verify/secret --query SecretString --output text | grep -q '"v"'
aws --endpoint-url "$GW" ssm put-parameter --name /verify/param --value arena-val --type String >/dev/null
aws --endpoint-url "$GW" ssm get-parameter --name /verify/param | grep -q 'arena-val'
aws --endpoint-url "$GW" cloudwatch put-metric-data --namespace Arena --metric-name Heartbeat --value 1 >/dev/null
sleep 1
aws --endpoint-url "$GW" logs describe-log-groups | grep -q "/aws/lambda/verify-py"
aws --endpoint-url "$GW" cloudtrail lookup-events --lookup-attributes AttributeKey=EventName,AttributeValue=CreateSecret | grep -q "CreateSecret"
echo "  [OK] RDS, ElastiCache, Secrets Manager, SSM, CloudWatch Logs/Metrics, CloudTrail LookupEvents"

echo "[verify-m3] Step 4: Verify all 4 M3 scenarios (setup -> FAIL -> AWS CLI fix -> PASS)"

# 4a. m3-lambda-vpc-vpce-s3
start_session "m3-lambda-vpc-vpce-s3"
assert_check "m3-lambda-vpc-vpce-s3" "False"
VPC_ID="$(aws --endpoint-url "$GW" ec2 describe-vpcs --query "Vpcs[0].VpcId" --output text)"
RTB_ID="$(aws --endpoint-url "$GW" ec2 describe-route-tables --query "RouteTables[?Associations[?SubnetId]].RouteTableId | [0]" --output text)"
aws --endpoint-url "$GW" ec2 create-vpc-endpoint \
  --vpc-id "$VPC_ID" \
  --service-name com.amazonaws.us-east-1.s3 \
  --vpc-endpoint-type Gateway \
  --route-table-ids "$RTB_ID" >/dev/null
sleep 1
assert_check "m3-lambda-vpc-vpce-s3" "True"
echo "  [OK] m3-lambda-vpc-vpce-s3: FAIL -> CLI fix -> PASS"

# 4b. m3-alb-unhealthy-target-sg
start_session "m3-alb-unhealthy-target-sg"
assert_check "m3-alb-unhealthy-target-sg" "False"
SG_ID="$(aws --endpoint-url "$GW" ec2 describe-security-groups --query "SecurityGroups[?GroupName=='web-m3-sg'].GroupId | [0]" --output text)"
aws --endpoint-url "$GW" ec2 authorize-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 8080 --cidr 0.0.0.0/0 >/dev/null
sleep 3
assert_check "m3-alb-unhealthy-target-sg" "True"
echo "  [OK] m3-alb-unhealthy-target-sg: FAIL -> CLI fix -> PASS"

# 4c. m3-sqs-lambda-trigger-iam
start_session "m3-sqs-lambda-trigger-iam"
assert_check "m3-sqs-lambda-trigger-iam" "False"
aws --endpoint-url "$GW" iam put-role-policy \
  --role-name SqsWorkerRole \
  --policy-name AllowSQSConsume \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["sqs:ReceiveMessage","sqs:DeleteMessage","sqs:GetQueueAttributes"],"Resource":"arn:aws:sqs:us-east-1:111111111111:m3-jobs"}]}' >/dev/null
assert_check "m3-sqs-lambda-trigger-iam" "True"
echo "  [OK] m3-sqs-lambda-trigger-iam: FAIL -> CLI fix -> PASS"

# 4d. m3-rds-secrets-ssm-audit
start_session "m3-rds-secrets-ssm-audit"
assert_check "m3-rds-secrets-ssm-audit" "False"
VPC_ID="$(aws --endpoint-url "$GW" ec2 describe-vpcs --query "Vpcs[0].VpcId" --output text)"
SUB_ID="$(aws --endpoint-url "$GW" ec2 describe-subnets --query "Subnets[0].SubnetId" --output text)"
for svc in ssm ssmmessages ec2messages; do
  aws --endpoint-url "$GW" ec2 create-vpc-endpoint \
    --vpc-id "$VPC_ID" \
    --service-name "com.amazonaws.us-east-1.${svc}" \
    --vpc-endpoint-type Interface \
    --subnet-ids "$SUB_ID" \
    --private-dns-enabled >/dev/null
done
assert_check "m3-rds-secrets-ssm-audit" "True"
echo "  [OK] m3-rds-secrets-ssm-audit: FAIL -> CLI fix -> PASS"

echo "[verify-m3] Step 5: Stop session & verify 0 leaked aws-arena.session Docker resources"
curl -sf -X DELETE "$API/sessions/current" >/dev/null
docker rm -f aws-arena-core >/dev/null 2>&1 || true

LEAK_C="$(docker ps -a --filter label=aws-arena.session -q | wc -l | tr -d ' ')"
LEAK_N="$(docker network ls --filter label=aws-arena.session -q | wc -l | tr -d ' ')"
LEAK_V="$(docker volume ls --filter label=aws-arena.session -q | wc -l | tr -d ' ')"
echo "  Leftover labeled resources: containers=$LEAK_C networks=$LEAK_N volumes=$LEAK_V"
if [ "$LEAK_C" != "0" ] || [ "$LEAK_N" != "0" ] || [ "$LEAK_V" != "0" ]; then
  echo "Leaked session Docker resources detected!" >&2
  exit 1
fi
echo "[verify-m3] ALL MILESTONE 3 CHECKS PASSED"
