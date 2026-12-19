#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GW="http://127.0.0.1:4566"
API="http://127.0.0.1:8080/api/arena"

cleanup_core() {
  rm -f /tmp/verify-m2.txt /tmp/verify-m2-cookies.txt
  docker rm -f aws-arena-core >/dev/null 2>&1 || true
}
trap cleanup_core EXIT

echo "[verify-m2] Step 1: Build images & start aws-arena-core"
"$ROOT/setup.sh" --yes

for i in $(seq 1 30); do
  if curl -sf "$API/scenarios" >/dev/null 2>&1; then
    break
  fi
  sleep 0.5
done
SCEN_COUNT="$(curl -sf "$API/scenarios" | python3 -c 'import sys,json; print(len(json.load(sys.stdin)["scenarios"]))')"
echo "  Loaded scenarios: $SCEN_COUNT"
if [ "$SCEN_COUNT" -lt 6 ]; then
  echo "Expected at least 6 scenarios (3 M1 + 3 M2), got $SCEN_COUNT" >&2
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
  MGMT_AK="$AWS_ACCESS_KEY_ID"
  MGMT_SK="$AWS_SECRET_ACCESS_KEY"
}

use_mgmt() {
  export AWS_ACCESS_KEY_ID="$MGMT_AK"
  export AWS_SECRET_ACCESS_KEY="$MGMT_SK"
  unset AWS_SESSION_TOKEN
}

assume_member() {
  local acct_id="$1"
  local role_name="${2:-OrganizationAccountAccessRole}"
  use_mgmt
  local creds
  creds="$(aws --endpoint-url "$GW" sts assume-role \
    --role-arn "arn:aws:iam::${acct_id}:role/${role_name}" \
    --role-session-name "verify-m2")"
  export AWS_ACCESS_KEY_ID="$(echo "$creds" | python3 -c 'import sys,json; print(json.load(sys.stdin)["Credentials"]["AccessKeyId"])')"
  export AWS_SECRET_ACCESS_KEY="$(echo "$creds" | python3 -c 'import sys,json; print(json.load(sys.stdin)["Credentials"]["SecretAccessKey"])')"
  export AWS_SESSION_TOKEN="$(echo "$creds" | python3 -c 'import sys,json; print(json.load(sys.stdin)["Credentials"]["SessionToken"])')"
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

echo "[verify-m2] Step 2: Live multi-account Organizations + lazy member emulator + OU SCP enforcement"
start_session ""
aws --endpoint-url "$GW" organizations create-organization --feature-set ALL >/dev/null
ROOT_ID="$(aws --endpoint-url "$GW" organizations list-roots --query 'Roots[0].Id' --output text)"
OU_ID="$(aws --endpoint-url "$GW" organizations create-organizational-unit --parent-id "$ROOT_ID" --name Production --query 'OrganizationalUnit.Id' --output text)"
MEMBER_ID="$(aws --endpoint-url "$GW" organizations create-account --account-name Workload --email workload@arena.local --query 'CreateAccountStatus.AccountId' --output text)"
aws --endpoint-url "$GW" organizations move-account --account-id "$MEMBER_ID" --source-parent-id "$ROOT_ID" --destination-parent-id "$OU_ID" >/dev/null
SCP_ID="$(aws --endpoint-url "$GW" organizations create-policy \
  --name DenyS3Write \
  --description "Block S3 writes" \
  --type SERVICE_CONTROL_POLICY \
  --content '{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:PutObject","Resource":"*"}]}' \
  --query 'Policy.PolicySummary.Id' --output text)"
aws --endpoint-url "$GW" organizations attach-policy --policy-id "$SCP_ID" --target-id "$OU_ID" >/dev/null

# Assume into member account -> verify isolated account ID & lazy emulator S3 bucket creation.
assume_member "$MEMBER_ID"
GOT_ACCT="$(aws --endpoint-url "$GW" sts get-caller-identity --query Account --output text)"
if [ "$GOT_ACCT" != "$MEMBER_ID" ]; then
  echo "Expected assumed account $MEMBER_ID, got $GOT_ACCT" >&2
  exit 1
fi
aws --endpoint-url "$GW" s3 mb s3://member-isolated-bucket >/dev/null
echo "member-data" > /tmp/verify-m2.txt
if aws --endpoint-url "$GW" s3 cp /tmp/verify-m2.txt s3://member-isolated-bucket/blocked.txt >/dev/null 2>&1; then
  echo "Expected member s3:PutObject to be DENIED by OU SCP!" >&2
  exit 1
fi
echo "  [OK] OU SCP blocked member s3:PutObject"

# Management account must NOT see member bucket AND bypasses SCP for s3:PutObject.
use_mgmt
if aws --endpoint-url "$GW" s3 ls | grep -q "member-isolated-bucket"; then
  echo "Account isolation breach: Management Account sees member-isolated-bucket!" >&2
  exit 1
fi
aws --endpoint-url "$GW" s3 mb s3://mgmt-bypass-bucket >/dev/null
aws --endpoint-url "$GW" s3 cp /tmp/verify-m2.txt s3://mgmt-bypass-bucket/ok.txt >/dev/null
echo "  [OK] Management Account isolated & bypassed SCP"

# Detach SCP -> member s3:PutObject now succeeds!
aws --endpoint-url "$GW" organizations detach-policy --policy-id "$SCP_ID" --target-id "$OU_ID" >/dev/null
assume_member "$MEMBER_ID"
aws --endpoint-url "$GW" s3 cp /tmp/verify-m2.txt s3://member-isolated-bucket/allowed.txt >/dev/null
rm -f /tmp/verify-m2.txt
echo "  [OK] Member s3:PutObject succeeded after detaching SCP"

# Verify Console BFF switch-role (via Gateway) forwards ASIA session token to /api/console/s3/buckets.
CUR_SID="$(curl -sf "$API/sessions/current" | python3 -c 'import sys,json; print(json.load(sys.stdin)["session"]["id"])')"
curl -sf -c /tmp/verify-m2-cookies.txt -H "Host: ${CUR_SID}.console.localhost:8080" -H 'Content-Type: application/json' \
  -X POST "http://127.0.0.1:8080/api/console/switch-role" \
  -d "{\"role_arn\":\"arn:aws:iam::${MEMBER_ID}:role/OrganizationAccountAccessRole\",\"session_name\":\"bff-check\"}" >/dev/null
BFF_S3="$(curl -sf -b /tmp/verify-m2-cookies.txt -H "Host: ${CUR_SID}.console.localhost:8080" "http://127.0.0.1:8080/api/console/s3/buckets")"
if ! echo "$BFF_S3" | grep -q "member-isolated-bucket"; then
  echo "Expected BFF /api/console/s3/buckets with ASIA cookie to see member-isolated-bucket, got: $BFF_S3" >&2
  exit 1
fi
rm -f /tmp/verify-m2-cookies.txt
echo "  [OK] Console BFF switch-role + ASIA X-Amz-Security-Token forwarded to S3"

echo "[verify-m2] Step 3: Verify all 3 M2 scenarios (setup -> FAIL -> AWS CLI fix -> PASS)"

# 3a. m2-scp-locks-out-workload
start_session "m2-scp-locks-out-workload"
assert_check "m2-scp-locks-out-workload" "False"
POL_ID="$(aws --endpoint-url "$GW" organizations list-policies --filter SERVICE_CONTROL_POLICY --query "Policies[?Name=='DenyS3AndTerminate'].Id | [0]" --output text)"
aws --endpoint-url "$GW" organizations update-policy --policy-id "$POL_ID" --content '{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":["ec2:TerminateInstances"],"Resource":"*"}]}' >/dev/null
assert_check "m2-scp-locks-out-workload" "True"
echo "  [OK] m2-scp-locks-out-workload: FAIL -> CLI fix -> PASS"

# 3b. m2-cross-account-assume-role
start_session "m2-cross-account-assume-role"
assert_check "m2-cross-account-assume-role" "False"
SEC_ID="$(aws --endpoint-url "$GW" organizations list-accounts --query "Accounts[?Name=='Security'].Id | [0]" --output text)"
# Verify :root trust allows Management Account ArenaAdmin to assume AuditReadRole directly.
use_mgmt
aws --endpoint-url "$GW" sts assume-role \
  --role-arn "arn:aws:iam::${SEC_ID}:role/AuditReadRole" \
  --role-session-name "audit-check" >/dev/null
echo "  [OK] Cross-account :root trust allowed ArenaAdmin -> AuditReadRole"
assume_member "$SEC_ID"
aws --endpoint-url "$GW" iam put-role-policy \
  --role-name AuditReadRole \
  --policy-name ReadAuditLogs \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"arn:aws:s3:::audit-logs/*"}]}' >/dev/null
assert_check "m2-cross-account-assume-role" "True"
echo "  [OK] m2-cross-account-assume-role: FAIL -> CLI fix -> PASS"

# 3c. m2-control-tower-guardrails
start_session "m2-control-tower-guardrails"
assert_check "m2-control-tower-guardrails" "False"
APP_ID="$(aws --endpoint-url "$GW" organizations list-accounts --query "Accounts[?Name=='AppSandbox'].Id | [0]" --output text)"
assume_member "$APP_ID"
SG_ID="$(aws --endpoint-url "$GW" ec2 describe-security-groups --query "SecurityGroups[?GroupName=='bastion-sg'].GroupId | [0]" --output text)"
aws --endpoint-url "$GW" ec2 revoke-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 22 --cidr 0.0.0.0/0 >/dev/null
assert_check "m2-control-tower-guardrails" "True"
echo "  [OK] m2-control-tower-guardrails: FAIL -> CLI fix -> PASS"

echo "[verify-m2] Step 4: Stop session & verify 0 leaked aws-arena.session Docker resources"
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
echo "[verify-m2] ALL MILESTONE 2 CHECKS PASSED"
