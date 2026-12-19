#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cleanup_core() {
  docker rm -f aws-arena-core >/dev/null 2>&1 || true
}
trap cleanup_core EXIT

echo "[verify-m1] Step 1: Build runtime & core images"
"$ROOT/setup.sh" --yes

echo "[verify-m1] Step 2: Run doctor --verify-emulator"
docker run --rm \
  --network aws-arena-mgmt \
  -v /var/run/docker.sock:/var/run/docker.sock \
  aws-arena/core:local doctor --verify-emulator

echo "[verify-m1] Step 3: Start Free Sandbox and verify host AWS CLI v2 calls"
RESP="$(curl -sf -X POST http://127.0.0.1:8080/api/arena/sessions \
  -H 'Content-Type: application/json' \
  -d '{"scenario_id":"","replace":true}')"
SID="$(echo "$RESP" | python3 -c 'import sys,json; print(json.load(sys.stdin)["session"]["id"])')"
CLI_ENV="$(echo "$RESP" | python3 -c 'import sys,json; print(json.load(sys.stdin)["cli_env"])')"
eval "$CLI_ENV"
echo "  Active session: $SID"

aws --endpoint-url http://127.0.0.1:4566 sts get-caller-identity
aws --endpoint-url http://127.0.0.1:4566 s3 mb s3://verify-m1-bucket
echo "hello-arena" > /tmp/verify-m1.txt
aws --endpoint-url http://127.0.0.1:4566 s3 cp /tmp/verify-m1.txt s3://verify-m1-bucket/hello.txt
aws --endpoint-url http://127.0.0.1:4566 s3 cp s3://verify-m1-bucket/hello.txt /tmp/verify-m1-out.txt
diff -q /tmp/verify-m1.txt /tmp/verify-m1-out.txt
rm -f /tmp/verify-m1.txt /tmp/verify-m1-out.txt
aws --endpoint-url http://127.0.0.1:4566 kms create-key >/dev/null
aws --endpoint-url http://127.0.0.1:4566 ec2 create-vpc --cidr-block 10.42.0.0/16 >/dev/null

echo "[verify-m1] Step 4: Verify stale console session URL returns HTTP 410"
STALE_CODE="$(curl -s -o /dev/null -w '%{http_code}' -H "Host: old-stale-99.console.localhost:8080" http://127.0.0.1:8080/api/console/home)"
if [ "$STALE_CODE" != "410" ]; then
  echo "Expected HTTP 410 for stale console URL, got $STALE_CODE" >&2
  exit 1
fi
echo "  [OK] Stale console URL returned 410 Gone"

start_scenario() {
  local scen="$1"
  local resp
  resp="$(curl -sf -X POST http://127.0.0.1:8080/api/arena/sessions \
    -H 'Content-Type: application/json' \
    -d "{\"scenario_id\":\"$scen\",\"replace\":true}")"
  local cli_env
  cli_env="$(echo "$resp" | python3 -c 'import sys,json; print(json.load(sys.stdin)["cli_env"])')"
  eval "$cli_env"
}

assert_check() {
  local scen="$1"
  local expect="$2"
  local chk_json
  chk_json="$(curl -sf -X POST http://127.0.0.1:8080/api/arena/sessions/current/check)"
  local got
  got="$(echo "$chk_json" | python3 -c 'import sys,json; print(json.load(sys.stdin)["all_passed"])')"
  if [ "$got" != "$expect" ]; then
    echo "Scenario $scen: expected all_passed=$expect, got $got -> $chk_json" >&2
    exit 1
  fi
}

echo "[verify-m1] Step 5: Verify all 3 M1 scenarios (setup -> FAIL -> CLI fix -> PASS)"

# 5a. m1-broken-nacl-sg-web
start_scenario "m1-broken-nacl-sg-web"
assert_check "m1-broken-nacl-sg-web" "False"
SG_ID="$(aws --endpoint-url http://127.0.0.1:4566 ec2 describe-security-groups --query "SecurityGroups[?GroupName=='web-sg'].GroupId | [0]" --output text)"
NACL_ID="$(aws --endpoint-url http://127.0.0.1:4566 ec2 describe-network-acls --query "NetworkAcls[?IsDefault==\`false\`].NetworkAclId | [0]" --output text)"
aws --endpoint-url http://127.0.0.1:4566 ec2 authorize-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 80 --cidr 0.0.0.0/0 >/dev/null
aws --endpoint-url http://127.0.0.1:4566 ec2 create-network-acl-entry --network-acl-id "$NACL_ID" --rule-number 100 --protocol 6 --rule-action allow --egress --cidr-block 0.0.0.0/0 --port-range From=1024,To=65535 >/dev/null
assert_check "m1-broken-nacl-sg-web" "True"
echo "  [OK] m1-broken-nacl-sg-web: FAIL -> CLI fix -> PASS"

# 5b. m1-private-s3-vpce
start_scenario "m1-private-s3-vpce"
assert_check "m1-private-s3-vpce" "False"
VPC_ID="$(aws --endpoint-url http://127.0.0.1:4566 ec2 describe-vpcs --query "Vpcs[0].VpcId" --output text)"
RTB_ID="$(aws --endpoint-url http://127.0.0.1:4566 ec2 describe-route-tables --query "RouteTables[?Associations[?SubnetId]].RouteTableId | [0]" --output text)"
aws --endpoint-url http://127.0.0.1:4566 ec2 create-vpc-endpoint \
  --vpc-id "$VPC_ID" \
  --service-name com.amazonaws.us-east-1.s3 \
  --vpc-endpoint-type Gateway \
  --route-table-ids "$RTB_ID" \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::arena-private-artifacts/*"}]}' >/dev/null
assert_check "m1-private-s3-vpce" "True"
echo "  [OK] m1-private-s3-vpce: FAIL -> CLI fix -> PASS"

# 5c. m1-iam-explicit-deny
start_scenario "m1-iam-explicit-deny"
assert_check "m1-iam-explicit-deny" "False"
KEY_ID="$(aws --endpoint-url http://127.0.0.1:4566 kms list-keys --query "Keys[0].KeyId" --output text)"
aws --endpoint-url http://127.0.0.1:4566 iam put-role-policy \
  --role-name DataReaderRole \
  --policy-name BrokenPolicy \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject","kms:Decrypt"],"Resource":"*"}]}' >/dev/null
aws --endpoint-url http://127.0.0.1:4566 kms put-key-policy \
  --key-id "$KEY_ID" \
  --policy-name default \
  --policy '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111111111111:role/DataReaderRole"},"Action":"kms:Decrypt","Resource":"*"},{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111111111111:role/ArenaAdmin"},"Action":"kms:*","Resource":"*"}]}' >/dev/null
assert_check "m1-iam-explicit-deny" "True"
echo "  [OK] m1-iam-explicit-deny: FAIL -> CLI fix -> PASS"

echo "[verify-m1] Step 6: Stop session & verify 0 leaked aws-arena.session Docker resources"
curl -sf -X DELETE http://127.0.0.1:8080/api/arena/sessions/current >/dev/null
docker rm -f aws-arena-core >/dev/null 2>&1 || true

LEAK_C="$(docker ps -a --filter label=aws-arena.session -q | wc -l | tr -d ' ')"
LEAK_N="$(docker network ls --filter label=aws-arena.session -q | wc -l | tr -d ' ')"
LEAK_V="$(docker volume ls --filter label=aws-arena.session -q | wc -l | tr -d ' ')"
echo "  Leftover labeled resources: containers=$LEAK_C networks=$LEAK_N volumes=$LEAK_V"
if [ "$LEAK_C" != "0" ] || [ "$LEAK_N" != "0" ] || [ "$LEAK_V" != "0" ]; then
  echo "Leaked session Docker resources detected!" >&2
  exit 1
fi
echo "[verify-m1] ALL MILESTONE 1 CHECKS PASSED"
