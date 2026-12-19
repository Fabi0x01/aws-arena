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

echo "[verify-m8] Building and starting aws-arena-core..."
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

echo "[verify-m8] Active session: $SID"

# --- 1. IAM Groups, Access Keys (active->inactive->delete), Tags, Policy Versions, AccountSummary, OIDC ---
echo "[verify-m8] Testing IAM parity ops..."
aws --endpoint-url "$GW" iam create-user --user-name m8-alice >/dev/null
aws --endpoint-url "$GW" iam create-group --group-name m8-devs >/dev/null
aws --endpoint-url "$GW" iam add-user-to-group --user-name m8-alice --group-name m8-devs >/dev/null
aws --endpoint-url "$GW" iam list-groups --query 'Groups[].GroupName' --output text | grep -q "m8-devs"
aws --endpoint-url "$GW" iam get-group --group-name m8-devs --query 'Users[].UserName' --output text | grep -q "m8-alice"
aws --endpoint-url "$GW" iam put-group-policy --group-name m8-devs --policy-name AllowList --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}' >/dev/null
aws --endpoint-url "$GW" iam list-group-policies --group-name m8-devs --query 'PolicyNames[0]' --output text | grep -q "AllowList"

KEY_JSON=$(aws --endpoint-url "$GW" iam create-access-key --user-name m8-alice)
ALICE_AK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessKey"]["AccessKeyId"])' <<<"$KEY_JSON")
ALICE_SK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessKey"]["SecretAccessKey"])' <<<"$KEY_JSON")
aws --endpoint-url "$GW" iam list-access-keys --user-name m8-alice --query 'AccessKeyMetadata[0].AccessKeyId' --output text | grep -q "$ALICE_AK"

# Alice can call s3 ls while Active, and receives an encoded denial on unauthorized action.
AWS_ACCESS_KEY_ID="$ALICE_AK" AWS_SECRET_ACCESS_KEY="$ALICE_SK" aws --endpoint-url "$GW" s3api list-buckets >/dev/null
DENY_OUT=$(AWS_ACCESS_KEY_ID="$ALICE_AK" AWS_SECRET_ACCESS_KEY="$ALICE_SK" aws --endpoint-url "$GW" ec2 describe-vpcs 2>&1 || true)
ENC_MSG=$(python3 -c 'import re,sys; m=re.search(r"Encoded authorization failure message: ([A-Za-z0-9+/=]+)", sys.stdin.read()); print(m.group(1) if m else "")' <<<"$DENY_OUT")
test -n "$ENC_MSG" || { echo "FAIL: missing encoded authorization failure message in: $DENY_OUT" >&2; exit 1; }
aws --endpoint-url "$GW" sts decode-authorization-message --encoded-message "$ENC_MSG" --query 'DecodedMessage' --output text | grep -q "ec2:DescribeVpcs"

# Deactivate Alice's key -> auth must fail!
aws --endpoint-url "$GW" iam update-access-key --user-name m8-alice --access-key-id "$ALICE_AK" --status Inactive >/dev/null
if AWS_ACCESS_KEY_ID="$ALICE_AK" AWS_SECRET_ACCESS_KEY="$ALICE_SK" aws --endpoint-url "$GW" sts get-caller-identity >/dev/null 2>&1; then
  echo "FAIL: inactive access key should be rejected" >&2; exit 1
fi
aws --endpoint-url "$GW" iam delete-access-key --user-name m8-alice --access-key-id "$ALICE_AK" >/dev/null

# User Tags + Policy Versions + Entities + AccountSummary + OIDC
aws --endpoint-url "$GW" iam tag-user --user-name m8-alice --tags Key=Env,Value=M8 >/dev/null
aws --endpoint-url "$GW" iam list-user-tags --user-name m8-alice --query 'Tags[0].Value' --output text | grep -q "M8"
aws --endpoint-url "$GW" iam untag-user --user-name m8-alice --tag-keys Env >/dev/null

POL_ARN=$(aws --endpoint-url "$GW" iam create-policy --policy-name M8Pol --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:ListAllMyBuckets","Resource":"*"}]}' --query 'Policy.Arn' --output text)
aws --endpoint-url "$GW" iam attach-group-policy --group-name m8-devs --policy-arn "$POL_ARN" >/dev/null
aws --endpoint-url "$GW" iam list-entities-for-policy --policy-arn "$POL_ARN" --query 'PolicyGroups[0].GroupName' --output text | grep -q "m8-devs"
aws --endpoint-url "$GW" iam create-policy-version --policy-arn "$POL_ARN" --set-as-default --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:*","Resource":"*"}]}' >/dev/null
aws --endpoint-url "$GW" iam delete-policy-version --policy-arn "$POL_ARN" --version-id v1 >/dev/null
aws --endpoint-url "$GW" iam get-account-summary --query 'SummaryMap.Users' --output text | grep -q "1"

OIDC_ARN=$(aws --endpoint-url "$GW" iam create-open-id-connect-provider --url https://token.actions.githubusercontent.com --client-id-list sts.amazonaws.com --thumbprint-list 6938fd4d98bab03faadb97b34396831e3780aea1 --query 'OpenIDConnectProviderArn' --output text)
aws --endpoint-url "$GW" iam create-role --role-name M8GHRole --assume-role-policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Federated\":\"$OIDC_ARN\"},\"Action\":\"sts:AssumeRoleWithWebIdentity\",\"Condition\":{\"StringEquals\":{\"token.actions.githubusercontent.com:aud\":\"sts.amazonaws.com\"}}}]}" >/dev/null
JWT=$(python3 -c 'import base64,json; e=lambda d: base64.urlsafe_b64encode(json.dumps(d).encode()).rstrip(b"=").decode(); print(e({"alg":"none"})+"."+e({"iss":"https://token.actions.githubusercontent.com","sub":"repo:Fabi0x01/aws-arena","aud":"sts.amazonaws.com","exp":2000000000})+".sig")')
aws --endpoint-url "$GW" sts assume-role-with-web-identity --role-arn arn:aws:iam::111111111111:role/M8GHRole --role-session-name gh --web-identity-token "$JWT" --query 'AssumedRoleUser.Arn' --output text | grep -q "assumed-role/M8GHRole/gh"
aws --endpoint-url "$GW" sts get-federation-token --name m8-fed --query 'FederatedUser.Arn' --output text | grep -q "federated-user/m8-fed"
echo "  [OK] IAM & STS parity ops verified"

# --- 2. Organizations M8 ops ---
echo "[verify-m8] Testing Organizations parity ops..."
aws --endpoint-url "$GW" organizations create-organization >/dev/null
ROOT_ID=$(aws --endpoint-url "$GW" organizations list-roots --query 'Roots[0].Id' --output text)
OU_ID=$(aws --endpoint-url "$GW" organizations create-organizational-unit --parent-id "$ROOT_ID" --name TempOU --query 'OrganizationalUnit.Id' --output text)
aws --endpoint-url "$GW" organizations update-organizational-unit --organizational-unit-id "$OU_ID" --name PlatformOU --query 'OrganizationalUnit.Name' --output text | grep -q "PlatformOU"
aws --endpoint-url "$GW" organizations tag-resource --resource-id "$OU_ID" --tags Key=Owner,Value=SecOps >/dev/null
aws --endpoint-url "$GW" organizations list-tags-for-resource --resource-id "$OU_ID" --query 'Tags[0].Value' --output text | grep -q "SecOps"
aws --endpoint-url "$GW" organizations untag-resource --resource-id "$OU_ID" --tag-keys Owner >/dev/null
MEM_ID=$(aws --endpoint-url "$GW" organizations create-account --account-name M8Member --email m8mem@arena.local --query 'CreateAccountStatus.AccountId' --output text)
aws --endpoint-url "$GW" organizations register-delegated-administrator --account-id "$MEM_ID" --service-principal guardduty.amazonaws.com >/dev/null
aws --endpoint-url "$GW" organizations list-delegated-administrators --query 'DelegatedAdministrators[0].Id' --output text | grep -q "$MEM_ID"
aws --endpoint-url "$GW" organizations deregister-delegated-administrator --account-id "$MEM_ID" --service-principal guardduty.amazonaws.com >/dev/null
aws --endpoint-url "$GW" organizations close-account --account-id "$MEM_ID" >/dev/null
aws --endpoint-url "$GW" organizations describe-account --account-id "$MEM_ID" --query 'Account.Status' --output text | grep -q "SUSPENDED"
echo "  [OK] Organizations parity ops verified"

# --- 3. Secrets Manager & SSM Parameter Store ---
echo "[verify-m8] Testing Secrets Manager & SSM Parameter Store..."
aws --endpoint-url "$GW" --region us-east-1 secretsmanager create-secret --name m8/db --description "init" --secret-string '{"pw":"1"}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 secretsmanager update-secret --secret-id m8/db --description "prod" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 secretsmanager describe-secret --secret-id m8/db --query 'Description' --output text | grep -q "prod"
aws --endpoint-url "$GW" --region us-east-1 secretsmanager put-secret-value --secret-id m8/db --secret-string '{"pw":"2"}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 secretsmanager list-secret-version-ids --secret-id m8/db --query 'Versions | length(@)' --output text | grep -qE '[2-9]'
aws --endpoint-url "$GW" --region us-east-1 secretsmanager tag-resource --secret-id m8/db --tags Key=Env,Value=M8 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 secretsmanager delete-secret --secret-id m8/db --recovery-window-in-days 7 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 secretsmanager restore-secret --secret-id m8/db >/dev/null

aws --endpoint-url "$GW" --region us-east-1 ssm put-parameter --name /m8/app/host --value db1 --type String >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ssm put-parameter --name /m8/app/host --value db2 --type String --overwrite >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ssm get-parameters-by-path --path /m8 --recursive --query 'Parameters[0].Value' --output text | grep -q "db2"
aws --endpoint-url "$GW" --region us-east-1 ssm get-parameter-history --name /m8/app/host --query 'Parameters | length(@)' --output text | grep -qE '[2-9]'
aws --endpoint-url "$GW" --region us-east-1 ssm add-tags-to-resource --resource-type Parameter --resource-id /m8/app/host --tags Key=Env,Value=M8 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ssm list-tags-for-resource --resource-type Parameter --resource-id /m8/app/host --query 'TagList[0].Value' --output text | grep -q "M8"
echo "  [OK] Secrets Manager & SSM Parameter Store verified"

# --- 4. Control Tower 14 Guardrails + BFF M8 endpoints ---
echo "[verify-m8] Testing Control Tower 14 guardrails & M8 BFF endpoints..."
CONSOLE_HOST="${SID}.console.localhost:8080"
CT_SETUP=$(curl -fsS -X POST -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/controltower/landing-zone")
LZ_ARN=$(python3 -c 'import json,sys; print(json.loads(sys.stdin.read())["landing_zone"]["arn"])' <<<"$CT_SETUP")
test -n "$LZ_ARN" || { echo "FAIL: missing landing zone arn" >&2; exit 1; }
CT_JSON=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/controltower/overview")
python3 -c 'import json,sys; d=json.loads(sys.stdin.read()); assert len(d["catalog"]) == 14, len(d["catalog"]); print("  [OK] Control Tower catalog has", len(d["catalog"]), "guardrails")' <<<"$CT_JSON"

# Exercise UpdateLandingZone & ResetLandingZone through BFF proxy -> Gateway REST-JSON parser.
curl -fsS -X POST -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d "{\"service\":\"controltower\",\"action\":\"UpdateLandingZone\",\"method\":\"POST\",\"path\":\"/update-landing-zone\",\"headers\":{\"Content-Type\":\"application/json\"},\"body\":\"{\\\"landingZoneIdentifier\\\":\\\"$LZ_ARN\\\",\\\"version\\\":\\\"3.3\\\"}\"}" \
  "$PORTAL/api/console/proxy" | grep -q "operationIdentifier"
curl -fsS -X POST -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d "{\"service\":\"controltower\",\"action\":\"ResetLandingZone\",\"method\":\"POST\",\"path\":\"/reset-landing-zone\",\"headers\":{\"Content-Type\":\"application/json\"},\"body\":\"{\\\"landingZoneIdentifier\\\":\\\"$LZ_ARN\\\"}\"}" \
  "$PORTAL/api/console/proxy" | grep -q "operationIdentifier"
echo "  [OK] Control Tower UpdateLandingZone & ResetLandingZone verified"

# M8 BFF detail/history/command endpoints
curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/iam/policy/detail?arn=${POL_ARN}" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert "versions" in d and "entities" in d, d'
curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/secrets/detail?secretId=m8/db&region=us-east-1" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert "description" in d and "versions" in d, d'
curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/ssm/parameter/history?name=/m8/app/host&region=us-east-1" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert len(d.get("parameters",[])) >= 2 and len(d.get("tags",[])) >= 1, d'
curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/ssm/commands?region=us-east-1" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert "commands" in d, d'
echo "  [OK] M8 BFF detail/history/commands endpoints verified"

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-verify-m8"
echo "[verify-m8] ALL MILESTONE 8 CHECKS PASSED!"
