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

echo "[verify-m9] Building and starting aws-arena-core..."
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
echo "[verify-m9] Active session: $SID"

# --- 1. Lambda M9 Parity (Versions, Aliases, Concurrency 429, Function URLs, Layers, Tags, Kinesis ESM) ---
echo "[verify-m9] Testing Lambda M9 parity..."
ROLE_ARN=$(aws --endpoint-url "$GW" iam create-role --role-name M9LambdaRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)

cat > "$TMP_DIR/index.py" <<'PY'
def handler(event, context):
    return {"statusCode": 200, "body": "m9-v1"}
PY
python3 -c "import zipfile,sys; z=zipfile.ZipFile('$TMP_DIR/fn1.zip','w'); z.write('$TMP_DIR/index.py','index.py'); z.close()"

FN_ARN=$(aws --endpoint-url "$GW" --region us-east-1 lambda create-function \
  --function-name m9-hello --runtime python3.12 --handler index.handler \
  --role "$ROLE_ARN" --zip-file "fileb://$TMP_DIR/fn1.zip" --query 'FunctionArn' --output text)

V1=$(aws --endpoint-url "$GW" --region us-east-1 lambda publish-version --function-name m9-hello --description "v1" --query 'Version' --output text)
test "$V1" = "1" || { echo "FAIL: expected version 1, got $V1" >&2; exit 1; }

cat > "$TMP_DIR/index.py" <<'PY'
def handler(event, context):
    return {"statusCode": 200, "body": "m9-v2"}
PY
python3 -c "import zipfile; z=zipfile.ZipFile('$TMP_DIR/fn2.zip','w'); z.write('$TMP_DIR/index.py','index.py'); z.close()"
aws --endpoint-url "$GW" --region us-east-1 lambda update-function-code --function-name m9-hello --zip-file "fileb://$TMP_DIR/fn2.zip" >/dev/null
V2=$(aws --endpoint-url "$GW" --region us-east-1 lambda publish-version --function-name m9-hello --description "v2" --query 'Version' --output text)
test "$V2" = "2" || { echo "FAIL: expected version 2, got $V2" >&2; exit 1; }

aws --endpoint-url "$GW" --region us-east-1 lambda create-alias --function-name m9-hello --name prod --function-version 1 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 lambda update-alias --function-name m9-hello --name prod --function-version 2 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 lambda invoke --function-name m9-hello --qualifier prod --payload '{}' "$TMP_DIR/inv.json" >/dev/null
grep -q "m9-v2" "$TMP_DIR/inv.json" || { echo "FAIL: alias prod invoke unexpected: $(cat "$TMP_DIR/inv.json")" >&2; exit 1; }

# Function URL NONE live curl
URL_JSON=$(aws --endpoint-url "$GW" --region us-east-1 lambda create-function-url-config --function-name m9-hello --auth-type NONE --cors '{"AllowOrigins":["*"],"AllowMethods":["GET","POST"]}')
FN_URL=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["FunctionUrl"])' <<<"$URL_JSON")
URL_HOST=$(python3 -c 'from urllib.parse import urlparse; import sys; print(urlparse(sys.stdin.read().strip()).hostname)' <<<"$FN_URL")
URL_BODY=$(curl -fsS --resolve "${URL_HOST}:8080:127.0.0.1" "$FN_URL")
echo "$URL_BODY" | grep -q "m9-v2" || { echo "FAIL: Function URL NONE returned: $URL_BODY" >&2; exit 1; }

# Function URL AWS_IAM rejects unsigned request with 403
aws --endpoint-url "$GW" --region us-east-1 lambda update-function-url-config --function-name m9-hello --auth-type AWS_IAM >/dev/null
IAM_CODE=$(curl -sS -o /dev/null -w '%{http_code}' --resolve "${URL_HOST}:8080:127.0.0.1" "$FN_URL")
test "$IAM_CODE" = "403" || { echo "FAIL: expected 403 for unsigned AWS_IAM Function URL, got $IAM_CODE" >&2; exit 1; }

# Concurrency = 0 throttles with 429
aws --endpoint-url "$GW" --region us-east-1 lambda put-function-concurrency --function-name m9-hello --reserved-concurrent-executions 0 >/dev/null
THROTTLE_OUT=$(aws --endpoint-url "$GW" --region us-east-1 lambda invoke --function-name m9-hello --payload '{}' "$TMP_DIR/thr.json" 2>&1 || true)
echo "$THROTTLE_OUT" | grep -qiE "TooManyRequests|Rate Exceeded" || { echo "FAIL: expected throttling error, got: $THROTTLE_OUT" >&2; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 lambda delete-function-concurrency --function-name m9-hello >/dev/null

# Layers + Tags + Kinesis ESM
aws --endpoint-url "$GW" --region us-east-1 lambda publish-layer-version --layer-name m9-utils --compatible-runtimes python3.12 --zip-file "fileb://$TMP_DIR/fn1.zip" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 lambda list-layers --query 'Layers[0].LayerName' --output text | grep -q "m9-utils"
aws --endpoint-url "$GW" --region us-east-1 lambda tag-resource --resource "$FN_ARN" --tags env=m9,team=edge >/dev/null
aws --endpoint-url "$GW" --region us-east-1 lambda list-tags --resource "$FN_ARN" --query 'Tags.env' --output text | grep -q "m9"
aws --endpoint-url "$GW" --region us-east-1 lambda untag-resource --resource "$FN_ARN" --tag-keys team >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kinesis create-stream --stream-name m9-stream --shard-count 1 >/dev/null
STREAM_ARN=$(aws --endpoint-url "$GW" --region us-east-1 kinesis describe-stream --stream-name m9-stream --query 'StreamDescription.StreamARN' --output text)
aws --endpoint-url "$GW" --region us-east-1 lambda create-event-source-mapping --function-name m9-hello --event-source-arn "$STREAM_ARN" --batch-size 5 >/dev/null
echo "  [OK] Lambda M9 parity verified"

# --- 2. ELBv2 M9 Parity ---
echo "[verify-m9] Testing ELBv2 M9 parity..."
VPC_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.9.0.0/16 --query 'Vpc.VpcId' --output text)
SUB1=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.9.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
SUB2=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.9.2.0/24 --availability-zone us-east-1b --query 'Subnet.SubnetId' --output text)
SG1=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m9-sg1 --description "sg1" --vpc-id "$VPC_ID" --query 'GroupId' --output text)
SG2=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m9-sg2 --description "sg2" --vpc-id "$VPC_ID" --query 'GroupId' --output text)

LB_ARN=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 create-load-balancer --name m9-alb --subnets "$SUB1" --security-groups "$SG1" --query 'LoadBalancers[0].LoadBalancerArn' --output text)
TG_ARN=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 create-target-group --name m9-tg --protocol HTTP --port 80 --vpc-id "$VPC_ID" --query 'TargetGroups[0].TargetGroupArn' --output text)
LS_ARN=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 create-listener --load-balancer-arn "$LB_ARN" --protocol HTTP --port 80 --default-actions "Type=forward,TargetGroupArn=$TG_ARN" --query 'Listeners[0].ListenerArn' --output text)
RL_ARN=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 create-rule --listener-arn "$LS_ARN" --priority 10 --conditions 'Field=path-pattern,Values=/v1/*' --actions "Type=forward,TargetGroupArn=$TG_ARN" --query 'Rules[0].RuleArn' --output text)

aws --endpoint-url "$GW" --region us-east-1 elbv2 modify-load-balancer-attributes --load-balancer-arn "$LB_ARN" --attributes Key=idle_timeout.timeout_seconds,Value=120 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 describe-load-balancer-attributes --load-balancer-arn "$LB_ARN" --query 'Attributes[?Key==`idle_timeout.timeout_seconds`].Value | [0]' --output text | grep -q "120"
aws --endpoint-url "$GW" --region us-east-1 elbv2 modify-target-group --target-group-arn "$TG_ARN" --health-check-path /healthz --health-check-interval-seconds 15 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 modify-target-group-attributes --target-group-arn "$TG_ARN" --attributes Key=deregistration_delay.timeout_seconds,Value=30 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 modify-listener --listener-arn "$LS_ARN" --port 8081 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 modify-rule --rule-arn "$RL_ARN" --conditions 'Field=path-pattern,Values=/v2/*' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 set-security-groups --load-balancer-arn "$LB_ARN" --security-groups "$SG2" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 set-subnets --load-balancer-arn "$LB_ARN" --subnets "$SUB1" "$SUB2" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 add-tags --resource-arns "$LB_ARN" "$TG_ARN" --tags Key=Tier,Value=M9 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 elbv2 describe-tags --resource-arns "$LB_ARN" --query 'TagDescriptions[0].Tags[0].Value' --output text | grep -q "M9"
aws --endpoint-url "$GW" --region us-east-1 elbv2 remove-tags --resource-arns "$LB_ARN" --tag-keys Tier >/dev/null
echo "  [OK] ELBv2 M9 parity verified"

# --- 3. API Gateway v1 & v2 ---
echo "[verify-m9] Testing API Gateway v1 & v2..."
REST_ID=$(aws --endpoint-url "$GW" --region us-east-1 apigateway create-rest-api --name m9-rest --query 'id' --output text)
ROOT_RES=$(aws --endpoint-url "$GW" --region us-east-1 apigateway get-resources --rest-api-id "$REST_ID" --query 'items[0].id' --output text)
SUB_RES=$(aws --endpoint-url "$GW" --region us-east-1 apigateway create-resource --rest-api-id "$REST_ID" --parent-id "$ROOT_RES" --path-part ping --query 'id' --output text)
aws --endpoint-url "$GW" --region us-east-1 apigateway put-method --rest-api-id "$REST_ID" --resource-id "$SUB_RES" --http-method GET --authorization-type NONE >/dev/null
aws --endpoint-url "$GW" --region us-east-1 apigateway put-integration --rest-api-id "$REST_ID" --resource-id "$SUB_RES" --http-method GET --type MOCK --request-templates '{"application/json":"{\"statusCode\":200}"}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 apigateway put-method-response --rest-api-id "$REST_ID" --resource-id "$SUB_RES" --http-method GET --status-code 200 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 apigateway put-integration-response --rest-api-id "$REST_ID" --resource-id "$SUB_RES" --http-method GET --status-code 200 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 apigateway test-invoke-method --rest-api-id "$REST_ID" --resource-id "$SUB_RES" --http-method GET --query 'status' --output text | grep -q "200"
DEP_ID=$(aws --endpoint-url "$GW" --region us-east-1 apigateway create-deployment --rest-api-id "$REST_ID" --query 'id' --output text)
aws --endpoint-url "$GW" --region us-east-1 apigateway create-stage --rest-api-id "$REST_ID" --stage-name prod --deployment-id "$DEP_ID" >/dev/null
KEY_ID=$(aws --endpoint-url "$GW" --region us-east-1 apigateway create-api-key --name m9-key --enabled --query 'id' --output text)
PLAN_ID=$(aws --endpoint-url "$GW" --region us-east-1 apigateway create-usage-plan --name m9-plan --query 'id' --output text)
aws --endpoint-url "$GW" --region us-east-1 apigateway create-usage-plan-key --usage-plan-id "$PLAN_ID" --key-id "$KEY_ID" --key-type API_KEY >/dev/null

HTTP_ID=$(aws --endpoint-url "$GW" --region us-east-1 apigatewayv2 create-api --name m9-http --protocol-type HTTP --query 'ApiId' --output text)
aws --endpoint-url "$GW" --region us-east-1 apigatewayv2 create-integration --api-id "$HTTP_ID" --integration-type HTTP_PROXY --integration-method GET --integration-uri https://example.com --payload-format-version 1.0 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 apigatewayv2 create-route --api-id "$HTTP_ID" --route-key 'GET /hello' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 apigatewayv2 create-stage --api-id "$HTTP_ID" --stage-name prod --auto-deploy >/dev/null
echo "  [OK] API Gateway v1 & v2 verified"

# --- 4. Cognito ---
echo "[verify-m9] Testing Cognito..."
POOL_ID=$(aws --endpoint-url "$GW" --region us-east-1 cognito-idp create-user-pool --pool-name m9-pool --query 'UserPool.Id' --output text)
CLIENT_ID=$(aws --endpoint-url "$GW" --region us-east-1 cognito-idp create-user-pool-client --user-pool-id "$POOL_ID" --client-name web --explicit-auth-flows ALLOW_ADMIN_USER_PASSWORD_AUTH --query 'UserPoolClient.ClientId' --output text)
aws --endpoint-url "$GW" --region us-east-1 cognito-idp admin-create-user --user-pool-id "$POOL_ID" --username alice --message-action SUPPRESS >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cognito-idp admin-set-user-password --user-pool-id "$POOL_ID" --username alice --password 'ArenaPass123!' --permanent >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cognito-idp create-group --user-pool-id "$POOL_ID" --group-name admins >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cognito-idp admin-add-user-to-group --user-pool-id "$POOL_ID" --username alice --group-name admins >/dev/null
ID_TOKEN=$(aws --endpoint-url "$GW" --region us-east-1 cognito-idp admin-initiate-auth --user-pool-id "$POOL_ID" --client-id "$CLIENT_ID" --auth-flow ADMIN_USER_PASSWORD_AUTH --auth-parameters USERNAME=alice,PASSWORD='ArenaPass123!' --query 'AuthenticationResult.IdToken' --output text)
test -n "$ID_TOKEN" && test "$ID_TOKEN" != "None" || { echo "FAIL: Cognito IdToken missing" >&2; exit 1; }
echo "  [OK] Cognito verified"

# --- 5. CloudFront (Miss -> Hit -> Invalidate -> Miss + OAC w/ ETag) ---
echo "[verify-m9] Testing CloudFront cache invalidation & OAC..."
aws --endpoint-url "$GW" --region us-east-1 s3api create-bucket --bucket m9-cf-origin >/dev/null
echo "hello-cf-m9" > "$TMP_DIR/index.html"
aws --endpoint-url "$GW" --region us-east-1 s3api put-object --bucket m9-cf-origin --key index.html --body "$TMP_DIR/index.html" >/dev/null

DIST_JSON=$(aws --endpoint-url "$GW" cloudfront create-distribution --distribution-config '{"CallerReference":"m9-cf-1","Comment":"m9-cdn","Enabled":true,"Origins":{"Quantity":1,"Items":[{"Id":"o1","DomainName":"m9-cf-origin.s3.us-east-1.amazonaws.com","CustomOriginConfig":{"HTTPPort":80,"HTTPSPort":443,"OriginProtocolPolicy":"http-only"}}]},"DefaultCacheBehavior":{"TargetOriginId":"o1","ViewerProtocolPolicy":"allow-all","ForwardedValues":{"QueryString":false,"Cookies":{"Forward":"none"}},"MinTTL":0}}')
DIST_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Distribution"]["Id"])' <<<"$DIST_JSON")
DIST_HOST="$(echo "$DIST_ID" | tr '[:upper:]' '[:lower:]').cf.ingress.localhost:8080"

CF_HDR1=$(curl -sS -D - -o "$TMP_DIR/cf1.txt" -H "Host: ${DIST_HOST}" "http://127.0.0.1:8080/index.html")
echo "$CF_HDR1" | grep -iq "X-Cache: Miss" || { echo "FAIL: expected first CF request Miss, got: $CF_HDR1" >&2; exit 1; }
grep -q "hello-cf-m9" "$TMP_DIR/cf1.txt" || { echo "FAIL: unexpected CF body: $(cat "$TMP_DIR/cf1.txt")" >&2; exit 1; }

CF_HDR2=$(curl -sS -D - -o /dev/null -H "Host: ${DIST_HOST}" "http://127.0.0.1:8080/index.html")
echo "$CF_HDR2" | grep -iq "X-Cache: Hit" || { echo "FAIL: expected second CF request Hit, got: $CF_HDR2" >&2; exit 1; }

aws --endpoint-url "$GW" cloudfront create-invalidation --distribution-id "$DIST_ID" --paths '/*' >/dev/null
CF_HDR3=$(curl -sS -D - -o /dev/null -H "Host: ${DIST_HOST}" "http://127.0.0.1:8080/index.html")
echo "$CF_HDR3" | grep -iq "X-Cache: Miss" || { echo "FAIL: expected CF request Miss after invalidation, got: $CF_HDR3" >&2; exit 1; }

OAC_JSON=$(aws --endpoint-url "$GW" cloudfront create-origin-access-control --origin-access-control-config Name=m9-oac,Description=m9,SigningProtocol=sigv4,SigningBehavior=always,OriginAccessControlOriginType=s3)
OAC_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["OriginAccessControl"]["Id"])' <<<"$OAC_JSON")
OAC_ETAG=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["ETag"])' <<<"$OAC_JSON")
aws --endpoint-url "$GW" cloudfront list-origin-access-controls --query 'OriginAccessControlList.Items[].Name' --output text | grep -q "m9-oac"
aws --endpoint-url "$GW" cloudfront delete-origin-access-control --id "$OAC_ID" --if-match "$OAC_ETAG" >/dev/null
echo "  [OK] CloudFront cache invalidation & OAC verified"

# --- 6. All 5 M9 BFF endpoints ---
echo "[verify-m9] Verifying M9 BFF endpoints..."
curl -fsS --resolve "${SID}.console.localhost:8080:127.0.0.1" "$CONSOLE/api/console/lambda/layers?region=us-east-1" | grep -q "m9-utils"
curl -fsS --resolve "${SID}.console.localhost:8080:127.0.0.1" "$CONSOLE/api/console/lambda/functions/m9-hello/detail?region=us-east-1" | grep -q '"prod"'
curl -fsS --resolve "${SID}.console.localhost:8080:127.0.0.1" "$CONSOLE/api/console/apigateway/rest/${REST_ID}/detail?region=us-east-1" | grep -q '"prod"'
curl -fsS --resolve "${SID}.console.localhost:8080:127.0.0.1" "$CONSOLE/api/console/apigateway/http/${HTTP_ID}/detail?region=us-east-1" | grep -q '/hello'
curl -fsS --resolve "${SID}.console.localhost:8080:127.0.0.1" "$CONSOLE/api/console/cloudfront/distributions/${DIST_ID}/detail" | grep -q '"etag"'
curl -fsS --resolve "${SID}.console.localhost:8080:127.0.0.1" "$CONSOLE/api/console/cognito/pools/${POOL_ID}/detail?region=us-east-1" | grep -q '"alice"'
echo "  [OK] All M9 BFF endpoints verified"

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
sleep 1
assert_zero_leaks "post-verify-m9"
echo "verify-m9 PASSED!"
