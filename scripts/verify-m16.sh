#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"

CONSOLE_HOST=""
PREFS_MODIFIED=0
TMP_DIR=""

DEFAULT_PREFS_JSON='{
  "theme_mode": "light",
  "favorites": ["iam", "vpc", "ec2", "s3", "lambda", "cloudwatch"],
  "account_colors": {"111111111111": "teal"},
  "home_layout": [
    {"id": "recently-visited", "columnSpan": 2, "rowSpan": 3},
    {"id": "aws-health", "columnSpan": 2, "rowSpan": 3},
    {"id": "cost-and-usage", "columnSpan": 2, "rowSpan": 3},
    {"id": "security", "columnSpan": 2, "rowSpan": 3},
    {"id": "resource-summary", "columnSpan": 2, "rowSpan": 3},
    {"id": "explore-aws", "columnSpan": 2, "rowSpan": 3}
  ]
}'

cleanup() {
  if [ "$PREFS_MODIFIED" -eq 1 ] && [ -n "$CONSOLE_HOST" ]; then
    curl -fsS -X PUT -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
      -d "$DEFAULT_PREFS_JSON" "$PORTAL/api/console/preferences" >/dev/null 2>&1 || true
  fi
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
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

start_session() {
  START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
    -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1","us-west-2"]}' \
    "$PORTAL/api/arena/sessions")

  SID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["session"]["id"])' <<<"$START_JSON")
  CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
  unset AWS_SESSION_TOKEN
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
}

echo "[verify-m16] Building and starting aws-arena-core..."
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

echo "[verify-m16] Starting Session 1..."
start_session
SID1="$SID"
echo "[verify-m16] Session 1 active: $SID1 (console host: $CONSOLE_HOST)"

echo "[verify-m16] Verifying Console HTML HTTP 200..."
HTTP_CODE=$(curl -sS -o /dev/null -w '%{http_code}' -H "Host: $CONSOLE_HOST" "$PORTAL/")
if [ "$HTTP_CODE" != "200" ]; then
  echo "FAIL: expected Console HTML 200, got $HTTP_CODE" >&2
  exit 1
fi

echo "[verify-m16] 1. GET /api/console/preferences (defaults)..."
PREFS_INIT_CODE=$(curl -sS -o /tmp/m16-prefs-init.json -w '%{http_code}' -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/preferences")
if [ "$PREFS_INIT_CODE" != "200" ]; then
  echo "FAIL: GET /api/console/preferences returned $PREFS_INIT_CODE: $(cat /tmp/m16-prefs-init.json)" >&2
  rm -f /tmp/m16-prefs-init.json
  exit 1
fi
python3 -c '
import json, sys
p = json.load(open(sys.argv[1]))
assert p.get("theme_mode") in ("light", "dark", "system"), f"invalid theme_mode: {p}"
assert isinstance(p.get("favorites"), list), f"favorites not list: {p}"
assert isinstance(p.get("account_colors"), dict), f"account_colors not dict: {p}"
assert isinstance(p.get("home_layout"), list), f"home_layout not list: {p}"
print("  [OK] preferences defaults valid:", p["theme_mode"], "favorites=", len(p["favorites"]), "layout=", len(p["home_layout"]))
' /tmp/m16-prefs-init.json
rm -f /tmp/m16-prefs-init.json

echo "[verify-m16] 2. PUT /api/console/preferences..."
PREFS_MODIFIED=1
PUT_RESP=$(curl -fsS -X PUT -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d '{"theme_mode":"dark","account_colors":{"111111111111":"orange"},"favorites":["ec2","s3"],"home_layout":[{"id":"cost-and-usage","columnSpan":2,"rowSpan":3}]}' \
  "$PORTAL/api/console/preferences")
python3 -c '
import json, sys
p = json.loads(sys.argv[1])
assert p.get("theme_mode") == "dark", f"expected dark, got {p}"
assert p.get("account_colors", {}).get("111111111111") == "orange", f"expected orange, got {p}"
assert p.get("favorites") == ["ec2", "s3"], f"expected [ec2,s3], got {p}"
assert len(p.get("home_layout", [])) == 1 and p["home_layout"][0]["id"] == "cost-and-usage", f"unexpected layout: {p}"
print("  [OK] preferences updated in Session 1")
' "$PUT_RESP"

echo "[verify-m16] 3. GET /api/console/home-widgets?region=us-east-1..."
WIDGETS_JSON=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/home-widgets?region=us-east-1")
python3 -c '
import json, sys
w = json.loads(sys.argv[1])
for key in ("cost", "health", "security", "alarms", "denied_events"):
    assert key in w, f"missing key {key}: {w}"
assert isinstance(w["cost"].get("by_service"), list), f"cost.by_service not list: {w}"
assert isinstance(w["health"].get("items"), list), f"health.items not list: {w}"
assert isinstance(w["security"], dict), f"security not dict: {w}"
assert isinstance(w["alarms"], dict), f"alarms not dict: {w}"
assert isinstance(w["denied_events"], list), f"denied_events not list: {w}"
print("  [OK] home-widgets response verified")
' "$WIDGETS_JSON"

echo "[verify-m16] 4. Multi-file Lambda merge deploy + invoke..."
ROLE_ARN=$(aws --endpoint-url "$GW" --region us-east-1 iam create-role \
  --role-name M16LambdaRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}' \
  --query Role.Arn --output text)

TMP_DIR=$(mktemp -d /tmp/verify-m16-XXXXXX)
HANDLER_V1='import utils

def handler(event, context):
    print("m16-v1")
    return {"version": "v1", "msg": utils.format_msg(event.get("name", "world"))}
'
UTILS_SRC='def format_msg(name):
    return f"hello-from-utils:{name}"
'
HANDLER_V2='import utils

def handler(event, context):
    print("m16-v2-log")
    return {"version": "v2", "msg": utils.format_msg(event.get("name", "arena"))}
'
printf '%s' "$HANDLER_V1" > "$TMP_DIR/handler.py"
printf '%s' "$UTILS_SRC" > "$TMP_DIR/utils.py"
python3 -c '
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    z.write(sys.argv[2], arcname="handler.py")
    z.write(sys.argv[3], arcname="utils.py")
' "$TMP_DIR/fn.zip" "$TMP_DIR/handler.py" "$TMP_DIR/utils.py"

aws --endpoint-url "$GW" --region us-east-1 lambda create-function \
  --function-name m16-multifile-fn \
  --runtime python3.12 \
  --handler handler.handler \
  --role "$ROLE_ARN" \
  --zip-file "fileb://$TMP_DIR/fn.zip" >/dev/null

# Update only handler.py; utils.py must be preserved byte-for-byte via merge
UPDATE_PAYLOAD=$(python3 -c 'import json, sys; print(json.dumps({"files": {"handler.py": sys.argv[1]}}))' "$HANDLER_V2")
curl -fsS -X POST -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d "$UPDATE_PAYLOAD" \
  "$PORTAL/api/console/lambda/functions/m16-multifile-fn/code?region=us-east-1" >/dev/null

DETAIL_JSON=$(curl -fsS -H "Host: $CONSOLE_HOST" \
  "$PORTAL/api/console/lambda/functions/m16-multifile-fn/detail?region=us-east-1")
python3 -c '
import json, sys
d = json.loads(sys.argv[1])
expected_handler = sys.argv[2]
expected_utils = sys.argv[3]
files = d.get("code_files", {})
assert "handler.py" in files, f"handler.py missing from code_files: {list(files.keys())}"
assert "utils.py" in files, f"utils.py missing (not preserved!): {list(files.keys())}"
assert files["handler.py"] == expected_handler, "handler.py mismatch:\ngot: %r\nexp: %r" % (files["handler.py"], expected_handler)
assert files["utils.py"] == expected_utils, "utils.py not preserved byte-for-byte:\ngot: %r\nexp: %r" % (files["utils.py"], expected_utils)
print("  [OK] multi-file Lambda merge preserved utils.py byte-for-byte and updated handler.py")
' "$DETAIL_JSON" "$HANDLER_V2" "$UTILS_SRC"

INVOKE_JSON=$(curl -fsS -X POST -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d '{"payload":"{\"name\":\"m16\"}"}' \
  "$PORTAL/api/console/lambda/functions/m16-multifile-fn/invoke?region=us-east-1")
python3 -c '
import json, sys
r = json.loads(sys.argv[1])
assert not r.get("function_error"), f"lambda function_error: {r}"
assert "log_result" in r and r["log_result"], f"expected non-empty log_result: {r}"
assert "m16-v2-log" in r["log_result"], f"expected m16-v2-log in log_result: {r}"
payload = json.loads(r.get("payload", "{}"))
assert payload.get("version") == "v2", f"expected v2 payload: {payload}"
assert payload.get("msg") == "hello-from-utils:m16", f"expected utils output: {payload}"
print("  [OK] multi-file Lambda invoke returned v2 payload, utils output, and log_result")
' "$INVOKE_JSON"

echo "[verify-m16] Stopping Session 1 cleanly..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
CONSOLE_HOST=""
assert_zero_leaks "after-session-1"

echo "[verify-m16] Starting Session 2 (new session ID / origin)..."
start_session
SID2="$SID"
if [ "$SID2" = "$SID1" ]; then
  echo "FAIL: expected distinct session ID for Session 2, got $SID2" >&2
  exit 1
fi
echo "[verify-m16] Session 2 active: $SID2 (console host: $CONSOLE_HOST)"

echo "[verify-m16] 5. Verifying SQLite preferences persisted across sessions..."
PREFS_S2=$(curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/preferences")
python3 -c '
import json, sys
p = json.loads(sys.argv[1])
assert p.get("theme_mode") == "dark", f"expected persisted dark theme_mode, got {p}"
assert p.get("account_colors", {}).get("111111111111") == "orange", f"expected persisted orange color, got {p}"
assert p.get("favorites") == ["ec2", "s3"], f"expected persisted favorites [ec2,s3], got {p}"
layout = p.get("home_layout", [])
assert len(layout) >= 1 and layout[0].get("id") == "cost-and-usage", f"expected persisted home_layout[0].id==cost-and-usage, got {p}"
print("  [OK] preferences persisted across session boundary")
' "$PREFS_S2"

echo "[verify-m16] Resetting preferences to clean defaults..."
RESET_RESP=$(curl -fsS -X PUT -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d "$DEFAULT_PREFS_JSON" "$PORTAL/api/console/preferences")
python3 -c '
import json, sys
p = json.loads(sys.argv[1])
assert p.get("theme_mode") == "light", f"reset theme_mode failed: {p}"
assert p.get("account_colors", {}).get("111111111111") == "teal", f"reset account_colors failed: {p}"
print("  [OK] preferences reset to clean defaults")
' "$RESET_RESP"
PREFS_MODIFIED=0

echo "[verify-m16] Stopping Session 2 cleanly..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
CONSOLE_HOST=""
assert_zero_leaks "after-verify-m16"
echo "[verify-m16] ALL MILESTONE 16 CHECKS PASSED!"
