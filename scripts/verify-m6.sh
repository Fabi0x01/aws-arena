#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"

cleanup() {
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

echo "[verify-m6] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes

READY=0
for i in $(seq 1 30); do
  if curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
    READY=1
    break
  fi
  sleep 1
done
if [ "$READY" -ne 1 ]; then
  echo "FAIL: aws-arena-core did not become ready within 30s" >&2
  exit 1
fi

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
echo "[verify-m6] Starting Free Sandbox session..."
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1","us-west-2"]}' \
  "$PORTAL/api/arena/sessions")

SID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["session"]["id"])' <<<"$START_JSON")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
while IFS= read -r kv; do
  case "$kv" in
    AWS_*=*)
      k="${kv%%=*}"
      v="${kv#*=}"
      export "$k=$v"
      ;;
  esac
done < <(python3 -c '
import shlex, sys
for tok in shlex.split(sys.stdin.read()):
    if tok.startswith("AWS_") and "=" in tok:
        print(tok)
' <<<"$CLI_ENV")

CONSOLE_HOST="${SID}.console.localhost:8080"
echo "[verify-m6] Active session: $SID (console host: $CONSOLE_HOST)"

echo "[verify-m6] Verifying Console HTML HTTP 200..."
HTTP_CODE=$(curl -sS -o /dev/null -w '%{http_code}' -H "Host: $CONSOLE_HOST" "$PORTAL/")
if [ "$HTTP_CODE" != "200" ]; then
  echo "FAIL: expected Console HTML 200, got $HTTP_CODE" >&2
  exit 1
fi

echo "[verify-m6] Creating VPCs in us-east-1 and us-west-2..."
VPC_EAST=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.61.0.0/16 --tag-specifications 'ResourceType=vpc,Tags=[{Key=Name,Value=M6EastVPC}]' --query 'Vpc.VpcId' --output text)
VPC_WEST=$(aws --endpoint-url "$GW" --region us-west-2 ec2 create-vpc --cidr-block 10.62.0.0/16 --tag-specifications 'ResourceType=vpc,Tags=[{Key=Name,Value=M6WestVPC}]' --query 'Vpc.VpcId' --output text)
echo "  VPC_EAST=$VPC_EAST VPC_WEST=$VPC_WEST"

echo "[verify-m6] Asserting multi-region BFF isolation..."
EAST_JSON=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/vpc/overview?region=us-east-1")
WEST_JSON=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/vpc/overview?region=us-west-2")
python3 -c '
import json, sys
east_id, west_id, ej, wj = sys.argv[1], sys.argv[2], json.loads(sys.argv[3]), json.loads(sys.argv[4])
east_ids = [v["id"] for v in ej.get("vpcs", [])]
west_ids = [v["id"] for v in wj.get("vpcs", [])]
assert east_id in east_ids and west_id not in east_ids, f"us-east-1 leak: {east_ids}"
assert west_id in west_ids and east_id not in west_ids, f"us-west-2 leak: {west_ids}"
print("  [OK] multi-region isolation verified")
' "$VPC_EAST" "$VPC_WEST" "$EAST_JSON" "$WEST_JSON"

echo "[verify-m6] Asserting multi-region home counts and undeclared-region rejection..."
HOME_EAST=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/home?region=us-east-1")
HOME_WEST=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/home?region=us-west-2")
python3 -c '
import json, sys
he, hw = json.loads(sys.argv[1]), json.loads(sys.argv[2])
assert he.get("vpc", 0) >= 1 and hw.get("vpc", 0) >= 1, f"expected vpc>=1 in both regions: east={he} west={hw}"
print("  [OK] multi-region home counts verified")
' "$HOME_EAST" "$HOME_WEST"

BAD_REG_CODE=$(curl -sS -o /tmp/m6-bad-reg.json -w '%{http_code}' -X POST -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d '{"service":"ec2","action":"DescribeVpcs","region":"eu-west-1","path":"/"}' \
  "$PORTAL/api/console/proxy")
if [ "$BAD_REG_CODE" != "400" ] || ! grep -q "InvalidRegion" /tmp/m6-bad-reg.json; then
  echo "FAIL: expected 400 InvalidRegion for undeclared proxy region, got $BAD_REG_CODE: $(cat /tmp/m6-bad-reg.json)" >&2
  exit 1
fi
rm -f /tmp/m6-bad-reg.json
echo "  [OK] undeclared proxy region rejected with 400 InvalidRegion"

echo "[verify-m6] Asserting live global search endpoint..."
SEARCH_JSON=$(curl -fsS --get -H "Host: $CONSOLE_HOST" --data-urlencode "q=${VPC_EAST}" --data-urlencode "region=us-east-1" "$PORTAL/api/console/search")
python3 -c '
import json, sys
vpc_id, sj = sys.argv[1], json.loads(sys.argv[2])
ids = [x["id"] for x in sj.get("items", [])]
assert vpc_id in ids, f"expected {vpc_id} in search results: {sj}"
print("  [OK] live search returned", ids)
' "$VPC_EAST" "$SEARCH_JSON"

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-verify-m6"
echo "[verify-m6] ALL MILESTONE 6 CHECKS PASSED!"
