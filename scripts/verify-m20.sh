#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW_HTTP="http://127.0.0.1:4566"
GW_HTTPS="https://127.0.0.1:4567"
INGRESS_TLS="https://127.0.0.1:8443"
DB_PATH="$ROOT/data/aws_arena.db"
ACCOUNT_ID="111111111111"
REGION="us-east-1"

SID=""
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/verify-m20.XXXXXX")"
CA_PEM="$TMP_DIR/arena-ca.pem"
COOKIE_JAR="$TMP_DIR/console.cookies"

cleanup() {
  local rc=$?
  if [ -n "$SID" ]; then
    curl -fsS -X DELETE "$PORTAL/api/arena/sessions/$SID" >/dev/null 2>&1 || true
  else
    curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current?force=true" >/dev/null 2>&1 || true
  fi
  rm -rf "$TMP_DIR"
  exit "$rc"
}
trap cleanup EXIT

assert_zero_leaks() {
  local label="$1"
  local sid_filter="${2:-}"
  local filter_arg="label=aws-arena.session"
  if [ -n "$sid_filter" ]; then
    filter_arg="label=aws-arena.session=${sid_filter}"
  fi
  local ctrs=0 nets=0 vols=0 imgs=0 kinds=0
  for _ in $(seq 1 10); do
    ctrs=$(docker ps -aq --filter "$filter_arg" | wc -l | tr -d ' ')
    nets=$(docker network ls -q --filter "$filter_arg" | wc -l | tr -d ' ')
    vols=$(docker volume ls -q --filter "$filter_arg" | wc -l | tr -d ' ')
    imgs=$(docker images -q --filter "$filter_arg" | sort -u | wc -l | tr -d ' ')
    if [ -n "$sid_filter" ]; then
      local short_sid="${sid_filter:0:8}"
      kinds=$(kind get clusters 2>/dev/null | grep -c "^arena-${short_sid}-" || true)
    else
      kinds=$(kind get clusters 2>/dev/null | grep -c '^arena-' || true)
    fi
    if [ "$ctrs" = "0" ] && [ "$nets" = "0" ] && [ "$vols" = "0" ] && [ "$imgs" = "0" ] && [ "$kinds" = "0" ]; then
      break
    fi
    sleep 1
  done
  echo "  [$label] containers=$ctrs networks=$nets volumes=$vols images=$imgs kind_clusters=$kinds"
  if [ "$ctrs" != "0" ] || [ "$nets" != "0" ] || [ "$vols" != "0" ] || [ "$imgs" != "0" ] || [ "$kinds" != "0" ]; then
    echo "FAIL: resource leak detected at $label" >&2
    exit 1
  fi
}

export_cli_env() {
  local cli_env="$1"
  unset AWS_SESSION_TOKEN
  while IFS= read -r kv; do
    case "$kv" in
      AWS_*=*)
        local k="${kv%%=*}"
        local v="${kv#*=}"
        export "$k=$v"
        ;;
    esac
  done < <(python3 -c '
import shlex, sys
for tok in shlex.split(sys.stdin.read()):
    if tok.startswith("AWS_") and "=" in tok:
        print(tok)
' <<<"$cli_env")
}

json_field() {
  python3 -c '
import json, sys
obj = json.load(sys.stdin)
for key in sys.argv[1:]:
    if key.isdigit() and isinstance(obj, list):
        obj = obj[int(key)]
    else:
        obj = obj[key]
print(obj)
' "$@"
}

console_curl() {
  local method="$1"
  local path="$2"
  shift 2
  curl -fsS -X "$method" -H "Host: ${SID}.console.localhost:8080" "$@" "${PORTAL}${path}"
}

wait_for_stack() {
  local max_tries="${1:-45}"
  local ready=0
  for _ in $(seq 1 "$max_tries"); do
    local pcode gcode
    pcode=$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/" 2>/dev/null || echo "000")
    gcode=$(curl -sS -o /dev/null -w '%{http_code}' "$GW_HTTP/" 2>/dev/null || echo "000")
    if [ "$pcode" != "000" ] && [ "$gcode" != "000" ]; then
      if curl -fsS "$PORTAL/api/arena/ca.pem" -o "$CA_PEM" 2>/dev/null && [ -s "$CA_PEM" ]; then
        local gtcode itcode
        gtcode=$(curl -sS --cacert "$CA_PEM" -o /dev/null -w '%{http_code}' "$GW_HTTPS/" 2>/dev/null || echo "000")
        itcode=$(curl -sS --cacert "$CA_PEM" -o /dev/null -w '%{http_code}' "$INGRESS_TLS/" 2>/dev/null || echo "000")
        if [ "$gtcode" != "000" ] && [ "$itcode" != "000" ] && curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
          ready=1
          break
        fi
      fi
    fi
    sleep 1
  done
  if [ "$ready" -ne 1 ]; then
    echo "FAIL: stack did not become ready within ${max_tries}s" >&2
    exit 1
  fi
  echo "  [OK] Ports :8080, :4566, :4567, :8443 ready"
}

echo "[verify-m20] 1. Starting stack via setup.sh -y..."
"$ROOT/setup.sh" -y
wait_for_stack 60

echo "[verify-m20] 2. Verifying SQLite WAL mode, user_version=3, bootstrap_org, and 11 new M20 tables..."
python3 - "$DB_PATH" <<'PY'
import sqlite3, sys
from urllib.parse import quote

uri = f"file:{quote(sys.argv[1])}?mode=ro"
conn = sqlite3.connect(uri, uri=True, timeout=5.0)
try:
    jm = conn.execute("PRAGMA journal_mode;").fetchone()[0]
    assert str(jm).lower() == "wal", f"expected wal, got {jm}"
    uv = int(conn.execute("PRAGMA user_version;").fetchone()[0])
    assert uv == 3, f"expected user_version=3, got {uv}"
    cols = [r[1] for r in conn.execute("PRAGMA table_info(sessions);").fetchall()]
    assert "bootstrap_org" in cols, f"missing bootstrap_org in sessions: {cols}"
    tables = {r[0] for r in conn.execute("SELECT name FROM sqlite_master WHERE type='table';").fetchall()}
    required = {
        "sso_instances", "sso_identities", "sso_memberships", "sso_permission_sets",
        "sso_account_assignments", "billing_budgets", "resource_groups",
        "resource_tags_overlay", "ram_resource_shares", "ram_associations", "sechub_state",
    }
    missing = required - tables
    assert not missing, f"missing M20 tables: {missing}"
    print(f"  [OK] SQLite v{uv}, WAL={jm}, bootstrap_org + 11 M20 tables verified")
finally:
    conn.close()
PY

echo "[verify-m20] 3. Verifying /api/arena/registry exposes all 16 M20 services..."
REG_JSON=$(curl -fsS "$PORTAL/api/arena/registry")
python3 - "$REG_JSON" <<'PY'
import json, sys
data = json.loads(sys.argv[1])
ids = {s["id"] for s in data.get("services", [])}
expected = {
    "appsync", "pipes", "ses", "kafka", "mq", "route53resolver",
    "codedeploy", "batch", "redshift", "appconfig",
    "sso", "ce", "budgets", "resource-groups", "ram", "securityhub",
}
missing = expected - ids
assert not missing, f"missing registry services: {missing}"
print(f"  [OK] All 16 M20 services present in registry ({len(ids)} total)")
PY

echo "[verify-m20] 4. Starting persistent sandbox with bootstrap_org=true..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current?force=true" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d "{\"scenario_id\":\"\",\"name\":\"m20-verify\",\"account_id\":\"$ACCOUNT_ID\",\"air_gapped\":false,\"persistent\":true,\"bootstrap_org\":true,\"regions\":[\"$REGION\"]}" \
  "$PORTAL/api/arena/sessions")
SID=$(json_field session id <<<"$START_JSON")
CLI_ENV=$(json_field cli_env <<<"$START_JSON")
export_cli_env "$CLI_ENV"
export AWS_CA_BUNDLE="$CA_PEM"
export AWS_PAGER=""
echo "  [OK] Session $SID started (bootstrap_org=true)"

echo "[verify-m20] 5. Verifying Auto-Bootstrap Organization & AWS Access Portal + Control Tower reflection..."
SESS_INFO=$(console_curl GET /api/console/session)
python3 - "$SESS_INFO" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d.get("access_portal") is True, f"expected access_portal=true: {d}"
assert d.get("organization_id"), f"expected non-empty organization_id: {d}"
print(f"  [OK] /api/console/session access_portal=true org={d['organization_id']}")
PY

PORTAL_INIT=$(console_curl GET /api/console/access-portal)
python3 - "$PORTAL_INIT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d.get("organization"), f"missing organization: {d}"
assert any(a["name"] == "Management" or a["id"] == "111111111111" for a in d["accounts"])
print(f"  [OK] Access Portal initial accounts: {len(d['accounts'])}")
PY

console_curl POST /api/console/controltower/landing-zone -H 'Content-Type: application/json' -d '{}' >/dev/null
PORTAL_CT=$(console_curl GET /api/console/access-portal)
AUDIT_ACCT=$(python3 - "$PORTAL_CT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
names = {a["name"]: a for a in d["accounts"]}
assert "Log Archive" in names and "Audit" in names, f"missing CT accounts: {list(names)}"
audit = names["Audit"]
assert audit["ou_path"] == "Root / Security", f"expected Root / Security, got {audit}"
assert audit["control_tower_governed"] is True, f"expected governed=true: {audit}"
print(audit["id"])
PY
)
echo "  [OK] Control Tower reflected live in Access Portal (Audit=$AUDIT_ACCT under Root / Security)"

CRED_HEADERS="$TMP_DIR/cred.headers"
CRED_BODY=$(curl -fsS -D "$CRED_HEADERS" -X POST \
  -H "Host: ${SID}.console.localhost:8080" \
  -H "Content-Type: application/json" \
  -d "{\"account_id\":\"$AUDIT_ACCT\",\"role_name\":\"OrganizationAccountAccessRole\"}" \
  "$PORTAL/api/console/access-portal/credentials")
if grep -qi "^Set-Cookie:" "$CRED_HEADERS"; then
  echo "FAIL: /api/console/access-portal/credentials must NOT set cookies!" >&2
  exit 1
fi
python3 - "$CRED_BODY" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
assert d["access_key_id"].startswith("ASIA"), f"expected ASIA key: {d}"
assert d["access_key_id"] in d["credentials_ini"], "credentials_ini missing key"
assert d["access_key_id"] in d["cli_env"], "cli_env missing key"
print(f"  [OK] /credentials returned temporary {d['access_key_id'][:10]}... with zero Set-Cookie")
PY

echo "[verify-m20] 6. Verifying 10 Emulator Services live CRUD..."
APPSYNC_ID=$(aws appsync create-graphql-api --name m20-api --authentication-type API_KEY --query 'graphqlApi.apiId' --output text)
aws appsync list-graphql-apis --query 'graphqlApis[].apiId' --output text | grep -q "$APPSYNC_ID"
echo "  [OK] appsync ($APPSYNC_ID)"

aws sesv2 create-email-identity --email-identity m20@arena.local >/dev/null
aws sesv2 create-configuration-set --configuration-set-name m20-cfg >/dev/null
aws sesv2 list-email-identities --query 'EmailIdentities[].IdentityName' --output text | grep -q "m20@arena.local"
echo "  [OK] sesv2 (identity + config set)"

PIPE_ROLE_ARN=$(aws iam create-role --role-name m20-pipe-role \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"pipes.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
SQS_URL=$(aws sqs create-queue --queue-name m20-pipe-src --query 'QueueUrl' --output text)
SQS_ARN=$(aws sqs get-queue-attributes --queue-url "$SQS_URL" --attribute-names QueueArn --query 'Attributes.QueueArn' --output text)
SNS_ARN=$(aws sns create-topic --name m20-pipe-dst --query 'TopicArn' --output text)
aws pipes create-pipe --name m20-pipe --role-arn "$PIPE_ROLE_ARN" --source "$SQS_ARN" --target "$SNS_ARN" >/dev/null
aws pipes list-pipes --query 'Pipes[].Name' --output text | grep -q "m20-pipe"
echo "  [OK] pipes (m20-pipe)"

VPC_ID=$(aws ec2 create-vpc --cidr-block 10.77.0.0/16 --query 'Vpc.VpcId' --output text)
SUB1=$(aws ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.77.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
SUB2=$(aws ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.77.2.0/24 --availability-zone us-east-1b --query 'Subnet.SubnetId' --output text)
SG_ID=$(aws ec2 create-security-group --group-name m20-sg --description "m20" --vpc-id "$VPC_ID" --query 'GroupId' --output text)

MSK_ARN=$(aws kafka create-cluster-v2 --cluster-name m20-msk \
  --serverless "VpcConfigs=[{SubnetIds=[$SUB1,$SUB2],SecurityGroupIds=[$SG_ID]}],ClientAuthentication={Sasl={Iam={Enabled=true}}}" \
  --query 'ClusterArn' --output text)
aws kafka list-clusters-v2 --query 'ClusterInfoList[].ClusterArn' --output text | grep -q "$MSK_ARN"
echo "  [OK] kafka/MSK ($MSK_ARN)"

MQ_ID=$(aws mq create-broker --broker-name m20-mq --engine-type RABBITMQ --engine-version 3.13 \
  --host-instance-type mq.t3.micro --deployment-mode SINGLE_INSTANCE --publicly-accessible --no-auto-minor-version-upgrade \
  --users 'Username=arenauser,Password=ArenaPass1234!' --query 'BrokerId' --output text)
aws mq list-brokers --query 'BrokerSummaries[].BrokerId' --output text | grep -q "$MQ_ID"
echo "  [OK] mq ($MQ_ID)"

R53R_ID=$(aws route53resolver create-resolver-endpoint --creator-request-id "m20-$(date +%s)" \
  --name m20-in --direction INBOUND --security-group-ids "$SG_ID" \
  --ip-addresses "SubnetId=$SUB1" "SubnetId=$SUB2" --query 'ResolverEndpoint.Id' --output text)
aws route53resolver list-resolver-rules --query 'ResolverRules[].Id' --output text | grep -q "rslvr-autodefined-rr-internet-resolver"
echo "  [OK] route53resolver ($R53R_ID + internet resolver rule)"

aws deploy create-application --application-name m20-app --compute-platform Server >/dev/null
aws deploy list-applications --query 'applications[]' --output text | grep -q "m20-app"
echo "  [OK] deploy/codedeploy (m20-app)"

BATCH_ROLE_ARN=$(aws iam create-role --role-name m20-batch-role \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"batch.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
aws batch create-compute-environment --compute-environment-name m20-ce --type UNMANAGED --state ENABLED --service-role "$BATCH_ROLE_ARN" >/dev/null
aws batch describe-compute-environments --query 'computeEnvironments[].computeEnvironmentName' --output text | grep -q "m20-ce"
echo "  [OK] batch (m20-ce)"

aws redshift create-cluster --cluster-identifier m20-dw --node-type dc2.large --cluster-type single-node \
  --db-name dev --master-username awsuser --master-user-password "ArenaRedshift1!" >/dev/null
aws redshift describe-clusters --query 'Clusters[].ClusterIdentifier' --output text | grep -q "m20-dw"
echo "  [OK] redshift (m20-dw)"

APPCONFIG_ID=$(aws appconfig create-application --name m20-flags --query 'Id' --output text)
aws appconfig list-applications --query 'Items[].Id' --output text | grep -q "$APPCONFIG_ID"
echo "  [OK] appconfig ($APPCONFIG_ID)"

echo "[verify-m20] 7. Verifying explicit IAM Deny + audit_events..."
DENY_ROLE_ARN=$(aws iam create-role --role-name m20-deny-role \
  --assume-role-policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"arn:aws:iam::${ACCOUNT_ID}:root\"},\"Action\":\"sts:AssumeRole\"}]}" \
  --query 'Role.Arn' --output text)
aws iam put-role-policy --role-name m20-deny-role --policy-name deny-m20 \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"},{"Effect":"Deny","Action":["appsync:ListGraphqlApis","ce:GetCostAndUsage","securityhub:GetFindings"],"Resource":"*"}]}'
DENY_CREDS=$(aws sts assume-role --role-arn "$DENY_ROLE_ARN" --role-session-name m20-deny)
(
  export AWS_ACCESS_KEY_ID=$(json_field Credentials AccessKeyId <<<"$DENY_CREDS")
  export AWS_SECRET_ACCESS_KEY=$(json_field Credentials SecretAccessKey <<<"$DENY_CREDS")
  export AWS_SESSION_TOKEN=$(json_field Credentials SessionToken <<<"$DENY_CREDS")
  ! aws appsync list-graphql-apis >/dev/null 2>&1
  ! aws ce get-cost-and-usage --time-period Start=2026-12-01,End=2026-12-31 --granularity MONTHLY --metrics UnblendedCost >/dev/null 2>&1
  ! aws securityhub get-findings >/dev/null 2>&1
)
sleep 1
python3 - "$DB_PATH" "$SID" <<'PY'
import sqlite3, sys
from urllib.parse import quote
conn = sqlite3.connect(f"file:{quote(sys.argv[1])}?mode=ro", uri=True, timeout=5.0)
try:
    rows = conn.execute("SELECT service, action, allowed FROM audit_events WHERE session_id=? AND allowed=0", (sys.argv[2],)).fetchall()
    assert len(rows) >= 3, f"expected >=3 denied audit_events, got {rows}"
    print(f"  [OK] audit_events recorded {len(rows)} explicit-deny events")
finally:
    conn.close()
PY

echo "[verify-m20] 8. Verifying 6 Go-Native Services E2E..."
# 8a. Reachability Analyzer
I1=$(aws ec2 run-instances --subnet-id "$SUB1" --security-group-ids "$SG_ID" --count 1 --query 'Instances[0].InstanceId' --output text)
I2=$(aws ec2 run-instances --subnet-id "$SUB1" --security-group-ids "$SG_ID" --count 1 --query 'Instances[0].InstanceId' --output text)
NIP_ID=$(aws ec2 create-network-insights-path --source "$I1" --destination "$I2" --protocol tcp --destination-port 443 --query 'NetworkInsightsPath.NetworkInsightsPathId' --output text)
NIA1=$(aws ec2 start-network-insights-analysis --network-insights-path-id "$NIP_ID" --query 'NetworkInsightsAnalysis.NetworkInsightsAnalysisId' --output text)
FOUND1=$(aws ec2 describe-network-insights-analyses --network-insights-analysis-ids "$NIA1" --query 'NetworkInsightsAnalyses[0].NetworkPathFound' --output text)
test "$FOUND1" = "False" -o "$FOUND1" = "false"
aws ec2 authorize-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 443 --cidr 10.77.0.0/16 >/dev/null
NIA2=$(aws ec2 start-network-insights-analysis --network-insights-path-id "$NIP_ID" --query 'NetworkInsightsAnalysis.NetworkInsightsAnalysisId' --output text)
FOUND2=$(aws ec2 describe-network-insights-analyses --network-insights-analysis-ids "$NIA2" --query 'NetworkInsightsAnalyses[0].NetworkPathFound' --output text)
test "$FOUND2" = "True" -o "$FOUND2" = "true"
echo "  [OK] Reachability Analyzer (blocked=$FOUND1 -> allowed=$FOUND2)"

# 8b. IAM Identity Center
INST_ARN=$(aws sso-admin list-instances --query 'Instances[0].InstanceArn' --output text)
ID_STORE=$(aws sso-admin list-instances --query 'Instances[0].IdentityStoreId' --output text)
USER_ID=$(aws identitystore create-user --identity-store-id "$ID_STORE" --user-name m20-dev --display-name "M20 Dev" --name GivenName=M20,FamilyName=Dev --query 'UserId' --output text)
PS_ARN=$(aws sso-admin create-permission-set --instance-arn "$INST_ARN" --name M20ReadOnly --query 'PermissionSet.PermissionSetArn' --output text)
aws sso-admin attach-managed-policy-to-permission-set --instance-arn "$INST_ARN" --permission-set-arn "$PS_ARN" --managed-policy-arn arn:aws:iam::aws:policy/ReadOnlyAccess >/dev/null
aws sso-admin create-account-assignment --instance-arn "$INST_ARN" --target-id "$AUDIT_ACCT" --target-type AWS_ACCOUNT --permission-set-arn "$PS_ARN" --principal-type USER --principal-id "$USER_ID" >/dev/null
ADMIN_SSO_ROLE_ARN=$(aws iam list-roles --query 'Roles[?contains(RoleName, `AWSReservedSSO_AdministratorAccess`)].Arn' --output text)
if [ -z "$ADMIN_SSO_ROLE_ARN" ]; then
  echo "FAIL: AWSReservedSSO_AdministratorAccess role not found in management account $ACCOUNT_ID" >&2
  exit 1
fi
MEM_CREDS=$(aws sts assume-role --role-arn "arn:aws:iam::${AUDIT_ACCT}:role/OrganizationAccountAccessRole" --role-session-name m20-sso-check)
SSO_ROLE_ARN=$(
  export AWS_ACCESS_KEY_ID=$(json_field Credentials AccessKeyId <<<"$MEM_CREDS")
  export AWS_SECRET_ACCESS_KEY=$(json_field Credentials SecretAccessKey <<<"$MEM_CREDS")
  export AWS_SESSION_TOKEN=$(json_field Credentials SessionToken <<<"$MEM_CREDS")
  aws iam list-roles --query 'Roles[?contains(RoleName, `AWSReservedSSO_M20ReadOnly`)].Arn' --output text
)
if [ -z "$SSO_ROLE_ARN" ]; then
  echo "FAIL: AWSReservedSSO_M20ReadOnly role not found in member account $AUDIT_ACCT" >&2
  exit 1
fi
aws sts assume-role --role-arn "$SSO_ROLE_ARN" --role-session-name m20-sso-test >/dev/null
PORTAL_SSO=$(console_curl GET /api/console/access-portal)
python3 - "$PORTAL_SSO" "$AUDIT_ACCT" <<'PY'
import json, sys
d = json.loads(sys.argv[1])
acct = [a for a in d["accounts"] if a["id"] == sys.argv[2]][0]
assert any(p["source"] == "sso" and "M20ReadOnly" in p["role_name"] for p in acct["profiles"]), f"missing SSO profile in portal: {acct['profiles']}"
print("  [OK] IAM Identity Center profile reflected in Access Portal")
PY

# 8c. Billing / Cost Explorer / Budgets (including EBS volume billing)
VOL_ID=$(aws ec2 create-volume --availability-zone "${REGION}a" --size 10 --volume-type gp3 --query 'VolumeId' --output text)
CE_AMT=$(aws ce get-cost-and-usage --region us-east-1 --time-period Start=2026-12-01,End=2026-12-31 --granularity MONTHLY --metrics UnblendedCost --query 'ResultsByTime[0].Total.UnblendedCost.Amount' --output text)
python3 - "$CE_AMT" <<'PY'
import sys
assert float(sys.argv[1]) > 0, f"expected cost > 0, got {sys.argv[1]}"
print(f"  [OK] Cost Explorer live cost=${sys.argv[1]}")
PY
CE_GROUPS=$(aws ce get-cost-and-usage --region us-east-1 --time-period Start=2026-12-01,End=2026-12-31 --granularity MONTHLY --metrics UnblendedCost --group-by Type=DIMENSION,Key=SERVICE --query 'ResultsByTime[0].Groups[].Keys[0]' --output text)
echo "$CE_GROUPS" | grep -qi "EC2"
aws budgets create-budget --region us-east-1 --account-id "$ACCOUNT_ID" --budget '{"BudgetName":"m20-budget","BudgetType":"COST","TimeUnit":"MONTHLY","BudgetLimit":{"Amount":"10.00","Unit":"USD"}}' >/dev/null
BUDGET_ACTUAL=$(aws budgets describe-budgets --region us-east-1 --account-id "$ACCOUNT_ID" --query 'Budgets[0].CalculatedSpend.ActualSpend.Amount' --output text)
python3 - "$BUDGET_ACTUAL" <<'PY'
import sys
assert float(sys.argv[1]) > 0, f"expected ActualSpend > 0, got {sys.argv[1]}"
print(f"  [OK] Budgets create + describe (ActualSpend=${sys.argv[1]})")
PY
aws ec2 delete-volume --volume-id "$VOL_ID" >/dev/null 2>&1 || true

# 8d. Resource Groups & Tag Editor
aws ec2 create-tags --resources "$VPC_ID" --tags Key=env,Value=m20prod >/dev/null
aws resourcegroupstaggingapi tag-resources --resource-arn-list "arn:aws:s3:::m20-overlay-bucket" --tags env=m20prod >/dev/null
TAGGED_CNT=$(aws resourcegroupstaggingapi get-resources --tag-filters Key=env,Values=m20prod --query 'length(ResourceTagMappingList)' --output text)
test "$TAGGED_CNT" -ge 2
# Also exercise ELBv2/ECS write-through tagging via Tag Editor
ALB_ARN=$(aws elbv2 create-load-balancer --name m20-tag-alb --subnets "$SUB1" "$SUB2" --security-groups "$SG_ID" --type application --query 'LoadBalancers[0].LoadBalancerArn' --output text)
ECS_ARN=$(aws ecs create-cluster --cluster-name m20-tag-ecs --query 'cluster.clusterArn' --output text)
aws resourcegroupstaggingapi tag-resources --resource-arn-list "$ALB_ARN" "$ECS_ARN" --tags env=m20prod >/dev/null
aws elbv2 describe-tags --resource-arns "$ALB_ARN" --query 'TagDescriptions[0].Tags[?Key==`env`].Value' --output text | grep -q "m20prod"
aws ecs list-tags-for-resource --resource-arn "$ECS_ARN" --query 'tags[?key==`env`].value' --output text | grep -q "m20prod"
aws resource-groups create-group --name m20-prod-group --resource-query '{"Type":"TAG_FILTERS_1_0","Query":"{\"ResourceTypeFilters\":[\"AWS::AllSupported\"],\"TagFilters\":[{\"Key\":\"env\",\"Values\":[\"m20prod\"]}]}"}' >/dev/null
RG_CNT=$(aws resource-groups list-group-resources --group m20-prod-group --query 'length(Resources)' --output text)
test "$RG_CNT" -ge 4
echo "  [OK] Resource Groups & Tag Editor (tagged=$TAGGED_CNT, group=$RG_CNT, ELBv2+ECS write-through)"

# 8e. AWS RAM cross-account Subnet + TGW sharing
TGW_ID=$(aws ec2 create-transit-gateway --query 'TransitGateway.TransitGatewayId' --output text)
SUB_ARN="arn:aws:ec2:${REGION}:${ACCOUNT_ID}:subnet/${SUB1}"
TGW_ARN="arn:aws:ec2:${REGION}:${ACCOUNT_ID}:transit-gateway/${TGW_ID}"
aws ram create-resource-share --name m20-share --resource-arns "$SUB_ARN" "$TGW_ARN" --principals "$AUDIT_ACCT" >/dev/null
MEM_CREDS=$(aws sts assume-role --role-arn "arn:aws:iam::${AUDIT_ACCT}:role/OrganizationAccountAccessRole" --role-session-name m20-ram)
(
  export AWS_ACCESS_KEY_ID=$(json_field Credentials AccessKeyId <<<"$MEM_CREDS")
  export AWS_SECRET_ACCESS_KEY=$(json_field Credentials SecretAccessKey <<<"$MEM_CREDS")
  export AWS_SESSION_TOKEN=$(json_field Credentials SessionToken <<<"$MEM_CREDS")
  aws ec2 describe-subnets --query 'Subnets[].SubnetId' --output text | grep -q "$SUB1"
  # Negative RAM isolation: unshared SUB2 must NOT be visible to member account
  if aws ec2 describe-subnets --query 'Subnets[].SubnetId' --output text | grep -qw "$SUB2"; then
    echo "FAIL: unshared subnet $SUB2 leaked to member account $AUDIT_ACCT!" >&2
    exit 1
  fi
  # Negative RAM isolation: member account must NOT be able to share management's SUB2
  if aws ram create-resource-share --name illegal-share --resource-arns "arn:aws:ec2:${REGION}:${ACCOUNT_ID}:subnet/${SUB2}" --principals "$AUDIT_ACCT" >/dev/null 2>&1; then
    echo "FAIL: member account was allowed to share management-owned subnet $SUB2!" >&2
    exit 1
  fi
  MVPC=$(aws ec2 create-vpc --cidr-block 10.88.0.0/16 --query 'Vpc.VpcId' --output text)
  MSUB=$(aws ec2 create-subnet --vpc-id "$MVPC" --cidr-block 10.88.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
  aws ec2 create-transit-gateway-vpc-attachment --transit-gateway-id "$TGW_ID" --vpc-id "$MVPC" --subnet-ids "$MSUB" >/dev/null
)
echo "  [OK] AWS RAM cross-account Subnet visibility + negative isolation + TGW attachment"

# 8f. Security Hub
aws securityhub enable-security-hub --enable-default-standards >/dev/null
STD_CNT=$(aws securityhub get-enabled-standards --query 'length(StandardsSubscriptions)' --output text)
test "$STD_CNT" -ge 1
FSBP_SUB_ARN=$(aws securityhub get-enabled-standards --query 'StandardsSubscriptions[0].StandardsSubscriptionArn' --output text)
CTRL_CNT=$(aws securityhub describe-standards-controls --standards-subscription-arn "$FSBP_SUB_ARN" --query 'length(Controls)' --output text)
test "$CTRL_CNT" -ge 10
aws ec2 authorize-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 22 --cidr 0.0.0.0/0 >/dev/null
SH_FAIL=$(aws securityhub get-findings --query "length(Findings[?GeneratorId=='EC2.19' && Compliance.Status=='FAILED'])" --output text)
test "$SH_FAIL" -ge 1
aws ec2 revoke-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 22 --cidr 0.0.0.0/0 >/dev/null
SH_FAIL_AFTER=$(aws securityhub get-findings --query "length(Findings[?GeneratorId=='EC2.19' && Compliance.Status=='FAILED'])" --output text)
test "$SH_FAIL_AFTER" -eq 0
echo "  [OK] Security Hub standards=$STD_CNT controls=$CTRL_CNT EC2.19 (failed=$SH_FAIL -> remediated=$SH_FAIL_AFTER)"

echo "[verify-m20] 9. Verifying persistent Snapshot v3 round-trip..."
SNAP_ID=$(curl -fsS -X POST -H 'Content-Type: application/json' -d '{"name":"m20-snap"}' "$PORTAL/api/arena/sessions/$SID/snapshots" | json_field snapshot id)
aws budgets create-budget --region us-east-1 --account-id "$ACCOUNT_ID" --budget '{"BudgetName":"m20-post-snap","BudgetType":"COST","TimeUnit":"MONTHLY","BudgetLimit":{"Amount":"999.00","Unit":"USD"}}' >/dev/null
curl -fsS -X POST "$PORTAL/api/arena/sessions/$SID/snapshots/$SNAP_ID/restore" >/dev/null
BUDGETS_AFTER=$(aws budgets describe-budgets --region us-east-1 --account-id "$ACCOUNT_ID" --query 'Budgets[].BudgetName' --output text)
echo "$BUDGETS_AFTER" | grep -q "m20-budget"
if echo "$BUDGETS_AFTER" | grep -q "m20-post-snap"; then
  echo "FAIL: m20-post-snap survived snapshot restore!" >&2
  exit 1
fi
echo "  [OK] Snapshot v3 round-trip restored M20 tables accurately"

echo "[verify-m20] 10. Destroying session and checking zero Docker leaks..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/$SID" >/dev/null
SID=""
assert_zero_leaks "post-destroy"
echo "[verify-m20] ALL CHECKS PASSED!"
