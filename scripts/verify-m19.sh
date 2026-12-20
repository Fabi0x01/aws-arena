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
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/verify-m19.XXXXXX")"
CA_PEM="$TMP_DIR/arena-ca.pem"
COOKIE_JAR="$TMP_DIR/console.cookies"

cleanup() {
  local rc=$?
  if [ -n "$SID" ]; then
    curl -fsS -X DELETE "$PORTAL/api/arena/sessions/$SID" >/dev/null 2>&1 || true
  else
    curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current?force=true" >/dev/null 2>&1 || true
  fi
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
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
    if [ "$ctrs" != "0" ]; then
      docker ps -a --filter "$filter_arg" --format '  leaked container: {{.Names}} ({{.Status}})' >&2 || true
    fi
    if [ "$nets" != "0" ]; then
      docker network ls --filter "$filter_arg" --format '  leaked network: {{.Name}}' >&2 || true
    fi
    if [ "$vols" != "0" ]; then
      docker volume ls --filter "$filter_arg" --format '  leaked volume: {{.Name}}' >&2 || true
    fi
    if [ "$imgs" != "0" ]; then
      docker images --filter "$filter_arg" --format '  leaked image: {{.Repository}}:{{.Tag}} ({{.ID}})' >&2 || true
    fi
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

wait_for_stack() {
  local max_tries="${1:-45}"
  local ready=0
  local portal_code="000" gw_code="000" gw_tls_code="000" ingress_tls_code="000"
  for _ in $(seq 1 "$max_tries"); do
    portal_code=$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/" 2>/dev/null || echo "000")
    gw_code=$(curl -sS -o /dev/null -w '%{http_code}' "$GW_HTTP/" 2>/dev/null || echo "000")
    if [ "$portal_code" != "000" ] && [ "$gw_code" != "000" ]; then
      if curl -fsS "$PORTAL/api/arena/ca.pem" -o "$CA_PEM" 2>/dev/null && [ -s "$CA_PEM" ]; then
        gw_tls_code=$(curl -sS --cacert "$CA_PEM" -o /dev/null -w '%{http_code}' "$GW_HTTPS/" 2>/dev/null || echo "000")
        ingress_tls_code=$(curl -sS --cacert "$CA_PEM" -o /dev/null -w '%{http_code}' "$INGRESS_TLS/" 2>/dev/null || echo "000")
        if [ "$gw_tls_code" != "000" ] && [ "$ingress_tls_code" != "000" ] && curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
          ready=1
          break
        fi
      fi
    fi
    sleep 1
  done
  if [ "$ready" -ne 1 ]; then
    echo "FAIL: stack did not become ready within ${max_tries}s (portal=$portal_code gw=$gw_code gw_tls=$gw_tls_code ingress_tls=$ingress_tls_code)" >&2
    exit 1
  fi
  if grep -q "PRIVATE KEY" "$CA_PEM"; then
    echo "FAIL: /api/arena/ca.pem leaked a private key!" >&2
    exit 1
  fi
  echo "  [OK] Ports :8080 ($portal_code), :4566 ($gw_code), :4567 ($gw_tls_code), :8443 ($ingress_tls_code) ready"
}

echo "[verify-m19] 1. Building and starting stack via setup.sh -y..."
"$ROOT/setup.sh" -y
wait_for_stack 45

echo "[verify-m19] 2. Verifying SQLite WAL mode, user_version>=2, and query index plans..."
if [ ! -f "$DB_PATH" ]; then
  echo "FAIL: expected SQLite database at $DB_PATH" >&2
  exit 1
fi
python3 - "$DB_PATH" <<'PY'
import sqlite3, sys
from urllib.parse import quote

db_path = sys.argv[1]
uri = f"file:{quote(db_path)}?mode=ro"
conn = sqlite3.connect(uri, uri=True, timeout=5.0)
try:
    journal_mode = conn.execute("PRAGMA journal_mode;").fetchone()[0]
    assert str(journal_mode).lower() == "wal", f"expected journal_mode=wal, got {journal_mode!r}"

    user_version = conn.execute("PRAGMA user_version;").fetchone()[0]
    assert int(user_version) >= 2, f"expected user_version>=2, got {user_version!r}"

    plans = [
        (
            "audit_events",
            "SELECT * FROM audit_events WHERE session_id=? AND account_id=? ORDER BY id DESC LIMIT 20",
            ("s-plan", "111111111111"),
        ),
        (
            "ec2_resources",
            "SELECT * FROM ec2_resources WHERE session_id=? AND account_id=? AND kind=?",
            ("s-plan", "111111111111", "vpc"),
        ),
        (
            "sts_sessions",
            "SELECT * FROM sts_sessions WHERE session_id=?",
            ("s-plan",),
        ),
    ]
    for table, sql, params in plans:
        rows = conn.execute(f"EXPLAIN QUERY PLAN {sql}", params).fetchall()
        detail = " | ".join(str(r[3]) for r in rows)
        upper = detail.upper()
        uses_idx = ("USING INDEX" in upper) or ("USING COVERING INDEX" in upper)
        full_scan = f"SCAN {table.upper()}" in upper and not uses_idx
        assert uses_idx and not full_scan, (
            f"query plan on {table} did not use an index: {detail}"
        )
        print(f"  [OK] EXPLAIN {table}: {detail}")

    print(f"  [OK] SQLite verified (journal_mode={journal_mode}, user_version={user_version})")
finally:
    conn.close()
PY

echo "[verify-m19] 3. Starting persistent sandbox session ($ACCOUNT_ID, $REGION)..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current?force=true" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d "{\"scenario_id\":\"sandbox\",\"name\":\"m19-verify-sandbox\",\"account_id\":\"$ACCOUNT_ID\",\"air_gapped\":false,\"persistent\":true,\"regions\":[\"$REGION\"]}" \
  "$PORTAL/api/arena/sessions")

SID=$(json_field session id <<<"$START_JSON")
IS_PERSISTENT=$(json_field session persistent <<<"$START_JSON")
if [ "$IS_PERSISTENT" != "True" ] && [ "$IS_PERSISTENT" != "true" ]; then
  echo "FAIL: expected persistent=True on started sandbox session, got '$IS_PERSISTENT'" >&2
  exit 1
fi
CLI_ENV=$(json_field cli_env <<<"$START_JSON")
export_cli_env "$CLI_ENV"
ORIG_AK="$AWS_ACCESS_KEY_ID"
if [ -z "$ORIG_AK" ]; then
  echo "FAIL: missing AWS_ACCESS_KEY_ID in cli_env" >&2
  exit 1
fi
echo "  [OK] Persistent session $SID active (ak=${ORIG_AK:0:8}...)"

# Verify unforced DELETE /api/arena/sessions/current refuses to destroy a persistent sandbox
UNFORCED_DEL_CODE=$(curl -sS -o "$TMP_DIR/unforced-del.body" -w '%{http_code}' \
  -X DELETE "$PORTAL/api/arena/sessions/current")
if [ "$UNFORCED_DEL_CODE" != "409" ]; then
  echo "FAIL: expected 409 for unforced DELETE /api/arena/sessions/current on persistent sandbox, got $UNFORCED_DEL_CODE: $(cat "$TMP_DIR/unforced-del.body")" >&2
  exit 1
fi
echo "  [OK] Unforced DELETE /api/arena/sessions/current protected persistent sandbox (409)"

echo "[verify-m19] 4. Verifying BFF 100% via Gateway (IAM explicit Deny + audit_events)..."
cat > "$TMP_DIR/deny-trust.json" <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Principal": {"AWS": "arn:aws:iam::${ACCOUNT_ID}:root"},
      "Action": "sts:AssumeRole"
    }
  ]
}
EOF
DENY_ROLE_ARN=$(aws iam create-role \
  --role-name m19-deny-role \
  --assume-role-policy-document "file://$TMP_DIR/deny-trust.json" \
  --query 'Role.Arn' --output text)

cat > "$TMP_DIR/deny-policy.json" <<'EOF'
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "AllowOther",
      "Effect": "Allow",
      "Action": "*",
      "Resource": "*"
    },
    {
      "Sid": "DenyBFFChecks",
      "Effect": "Deny",
      "Action": [
        "ec2:DescribeInstances",
        "ec2:DescribeVpcs",
        "iam:GetAccountAuthorizationDetails",
        "ecs:ListClusters",
        "organizations:DescribeOrganization",
        "organizations:ListRoots"
      ],
      "Resource": "*"
    }
  ]
}
EOF
aws iam put-role-policy \
  --role-name m19-deny-role \
  --policy-name m19-deny-policy \
  --policy-document "file://$TMP_DIR/deny-policy.json" >/dev/null

CONSOLE_HOST="${SID}.console.localhost:8080"
SWITCH_CODE=$(curl -sS -c "$COOKIE_JAR" -o "$TMP_DIR/switch.body" -w '%{http_code}' \
  -H "Host: $CONSOLE_HOST" \
  -X POST -H 'Content-Type: application/json' \
  -d "{\"role_arn\":\"$DENY_ROLE_ARN\",\"session_name\":\"m19-deny-session\",\"from_management\":true}" \
  "$PORTAL/api/console/switch-role")
if [ "$SWITCH_CODE" != "200" ]; then
  echo "FAIL: switch-role to $DENY_ROLE_ARN failed with HTTP $SWITCH_CODE: $(cat "$TMP_DIR/switch.body")" >&2
  exit 1
fi
if ! grep -q 'arena_console_ak' "$COOKIE_JAR"; then
  echo "FAIL: switch-role did not set arena_console_ak cookie" >&2
  exit 1
fi
echo "  [OK] Console switched to $DENY_ROLE_ARN via arena_console_ak cookie"

check_bff_deny() {
  local path="$1"
  local err_key="$2"
  local label="$3"
  local body_file="$TMP_DIR/bff-${label}.json"
  local code
  code=$(curl -sS -b "$COOKIE_JAR" -H "Host: $CONSOLE_HOST" -o "$body_file" -w '%{http_code}' "$PORTAL${path}")
  python3 - "$code" "$body_file" "$err_key" "$label" <<'PY'
import json, sys

code = int(sys.argv[1])
path, err_key, label = sys.argv[2:5]
raw = open(path, "r", encoding="utf-8", errors="replace").read()
deny_markers = (
    "AccessDenied",
    "UnauthorizedOperation",
    "Encoded authorization failure message",
    "explicitly denies",
    "explicit deny",
)

def has_deny_marker(s: str) -> bool:
    return any(m.lower() in s.lower() for m in deny_markers)

if code == 403:
    assert has_deny_marker(raw), f"{label} returned 403 without AccessDenied details: {raw[:400]}"
    print(f"  [OK] BFF {label}: HTTP 403 with decoded AccessDenied payload")
elif code == 200:
    doc = json.loads(raw)
    errs = doc.get("errors") or {}
    msg = ""
    if err_key in errs:
        msg = str(errs[err_key])
    elif errs:
        msg = " | ".join(f"{k}: {v}" for k, v in errs.items())
    assert msg and has_deny_marker(msg), (
        f"{label} returned HTTP 200 without AccessDenied in errors[{err_key!r}]: errors={errs!r}"
    )
    print(f"  [OK] BFF {label}: HTTP 200 with Gateway deny in errors[{err_key}]")
else:
    raise AssertionError(f"{label} returned unexpected HTTP {code}: {raw[:400]}")
PY
}

check_bff_deny "/api/console/ec2/instances?region=$REGION" "instances" "ec2-instances"
check_bff_deny "/api/console/vpc/overview?region=$REGION" "vpcs" "vpc-overview"
check_bff_deny "/api/console/iam/overview" "authorization_details" "iam-overview"
check_bff_deny "/api/console/ecs/overview?region=$REGION" "clusters" "ecs-overview"
check_bff_deny "/api/console/organizations/overview" "roots" "orgs-overview"

# Reset console cookie back to admin role
curl -fsS -b "$COOKIE_JAR" -c "$COOKIE_JAR" -H "Host: $CONSOLE_HOST" -X POST "$PORTAL/api/console/switch-back" >/dev/null

# Flush AuditWriter synchronously via CloudTrail events endpoint (admin caller)
curl -fsS -H "Host: $CONSOLE_HOST" "$PORTAL/api/console/cloudtrail/events?limit=20" >/dev/null
sleep 0.25

python3 - "$DB_PATH" "$SID" <<'PY'
import sqlite3, sys
from urllib.parse import quote

db_path, sid = sys.argv[1:3]
conn = sqlite3.connect(f"file:{quote(db_path)}?mode=ro", uri=True, timeout=5.0)
try:
    rows = conn.execute(
        """
        SELECT action, allowed, error_code, deny_reason, matched_source
        FROM audit_events
        WHERE session_id = ? AND allowed = 0
        ORDER BY id DESC
        """,
        (sid,),
    ).fetchall()
    assert rows, f"expected denied audit_events rows for session {sid}, found 0"

    by_action = {}
    for action, allowed, err_code, deny_reason, matched_source in rows:
        key = str(action).lower()
        by_action.setdefault(key, (action, allowed, err_code, deny_reason, matched_source))

    required = [
        ("ec2:describeinstances",),
        ("ec2:describevpcs",),
        ("iam:getaccountauthorizationdetails",),
        ("ecs:listclusters",),
        ("organizations:describeorganization", "organizations:listroots"),
    ]
    for group in required:
        found = None
        for cand in group:
            if cand in by_action:
                found = by_action[cand]
                break
        assert found is not None, (
            f"missing denied audit_events row for {group}; saw actions={sorted(by_action.keys())}"
        )
        act, allowed, err_code, deny_reason, matched_source = found
        assert int(allowed) == 0, f"expected allowed=0 for {act}, got {allowed}"
        assert str(deny_reason).strip(), f"expected non-empty deny_reason for {act}"
        assert str(matched_source).strip(), f"expected non-empty matched_source for {act}"
        print(f"  [OK] audit_events deny: {act} (error={err_code}, source={matched_source})")
finally:
    conn.close()
PY

echo "[verify-m19] 5. Verifying live SSE (/api/console/events) audit & resource_changed frames..."
ASSUME_JSON=$(aws sts assume-role \
  --role-arn "$DENY_ROLE_ARN" \
  --role-session-name m19-sse-deny \
  --output json)
DENY_AK=$(json_field Credentials AccessKeyId <<<"$ASSUME_JSON")
DENY_SK=$(json_field Credentials SecretAccessKey <<<"$ASSUME_JSON")
DENY_TOKEN=$(json_field Credentials SessionToken <<<"$ASSUME_JSON")

python3 - "$PORTAL/api/console/events" "$SID" "$REGION" "$DENY_AK" "$DENY_SK" "$DENY_TOKEN" <<'PY'
import http.client, json, os, subprocess, sys, threading, time
from urllib.parse import urlparse

url, sid, region, deny_ak, deny_sk, deny_token = sys.argv[1:7]
parsed = urlparse(url)
host = parsed.hostname or "127.0.0.1"
port = parsed.port or 80
path = parsed.path or "/api/console/events"

got_connected = False
got_denied_audit = False
got_resource_changed = False
trigger_errors = []
seen_events = []
deadline = time.monotonic() + 15.0

def trigger_calls():
    time.sleep(0.25)
    # (a) Allowed AWS CLI mutation -> triggers resource_changed
    res_allow = subprocess.run(
        ["aws", "ec2", "create-vpc", "--region", region, "--cidr-block", "10.77.0.0/16", "--output", "json"],
        capture_output=True, text=True, timeout=15,
    )
    if res_allow.returncode != 0:
        trigger_errors.append(f"create-vpc failed ({res_allow.returncode}): {res_allow.stderr.strip()}")
    # (b) Denied AWS CLI call -> triggers audit frame with deny_reason
    deny_env = os.environ.copy()
    deny_env["AWS_ACCESS_KEY_ID"] = deny_ak
    deny_env["AWS_SECRET_ACCESS_KEY"] = deny_sk
    deny_env["AWS_SESSION_TOKEN"] = deny_token
    res_deny = subprocess.run(
        ["aws", "ec2", "describe-vpcs", "--region", region],
        env=deny_env, capture_output=True, text=True, timeout=15,
    )
    if res_deny.returncode == 0:
        trigger_errors.append("expected denied describe-vpcs to exit non-zero, got 0")

conn = http.client.HTTPConnection(host, port, timeout=16)
conn.request("GET", path, headers={"Host": f"{sid}.console.localhost:8080", "Accept": "text/event-stream", "Cache-Control": "no-cache"})
resp = conn.getresponse()
assert resp.status == 200, f"SSE endpoint returned HTTP {resp.status}"
ct = resp.getheader("Content-Type", "")
assert "text/event-stream" in ct, f"unexpected SSE Content-Type: {ct!r}"

ev_name = ""
data_lines = []
trigger_thread = None

try:
    while time.monotonic() < deadline:
        raw_line = resp.fp.readline()
        if not raw_line:
            break
        line = raw_line.decode("utf-8", errors="replace").rstrip("\r\n")
        if line == "":
            if ev_name or data_lines:
                raw_data = "\n".join(data_lines)
                payload = json.loads(raw_data) if raw_data else {}
                seen_events.append((ev_name, payload))
                if ev_name == "connected":
                    assert payload.get("session_id") == sid, (
                        f"connected session_id mismatch: got {payload.get('session_id')!r}, want {sid!r}"
                    )
                    got_connected = True
                    if trigger_thread is None:
                        trigger_thread = threading.Thread(target=trigger_calls, daemon=True)
                        trigger_thread.start()
                elif ev_name == "audit":
                    if (
                        payload.get("allowed") is False
                        and str(payload.get("action", "")).lower() == "ec2:describevpcs"
                        and str(payload.get("deny_reason", "")).strip()
                    ):
                        got_denied_audit = True
                elif ev_name == "resource_changed":
                    if (
                        str(payload.get("service", "")).lower() == "ec2"
                        and str(payload.get("operation", "")) == "CreateVpc"
                    ):
                        got_resource_changed = True
                ev_name = ""
                data_lines = []
                if got_connected and got_denied_audit and got_resource_changed:
                    break
        elif line.startswith(":"):
            continue
        elif line.startswith("event:"):
            ev_name = line[6:].strip()
        elif line.startswith("data:"):
            data_lines.append(line[5:].lstrip())
finally:
    conn.close()

if trigger_thread is not None:
    trigger_thread.join(timeout=5)
assert not trigger_errors, f"SSE trigger errors: {trigger_errors}"
assert got_connected, f"did not receive SSE 'connected' frame (seen={len(seen_events)})"
assert got_denied_audit, (
    f"did not receive SSE denied 'audit' frame with deny_reason for ec2:DescribeVpcs; "
    f"seen_audit={[p for e, p in seen_events if e == 'audit'][:10]}"
)
assert got_resource_changed, (
    f"did not receive SSE 'resource_changed' frame for ec2 CreateVpc; "
    f"seen_rc={[p for e, p in seen_events if e == 'resource_changed'][:10]}"
)
print("  [OK] SSE verified (connected + denied audit w/ deny_reason + resource_changed CreateVpc)")
PY

echo "[verify-m19] 6. Verifying persistent pause/resume + aws-arena-core restart survival..."
PERSIST_VPC_ID=$(aws ec2 create-vpc --region "$REGION" --cidr-block 10.88.0.0/16 --query 'Vpc.VpcId' --output text)
PERSIST_BUCKET="m19-persist-${SID}"
aws s3api create-bucket --bucket "$PERSIST_BUCKET" --region "$REGION" >/dev/null
printf 'hello-m19-persist' > "$TMP_DIR/persist.txt"
aws s3api put-object --bucket "$PERSIST_BUCKET" --key hello.txt --body "$TMP_DIR/persist.txt" --content-type text/plain >/dev/null

PRE_CTR_COUNT=$(docker ps -q --filter "label=aws-arena.session=${SID}" | wc -l | tr -d ' ')
if [ "$PRE_CTR_COUNT" -lt 1 ]; then
  echo "FAIL: expected >= 1 running container labeled aws-arena.session=${SID} before pause, got $PRE_CTR_COUNT" >&2
  exit 1
fi
echo "  [OK] Seeded VPC $PERSIST_VPC_ID (10.88.0.0/16) and s3://$PERSIST_BUCKET/hello.txt ($PRE_CTR_COUNT running containers)"

PAUSE_JSON=$(curl -fsS -X POST "$PORTAL/api/arena/sessions/current/pause")
PAUSE_STATUS=$(json_field session status <<<"$PAUSE_JSON")
if [ "$PAUSE_STATUS" != "paused" ]; then
  echo "FAIL: expected session.status=paused after pause, got '$PAUSE_STATUS'" >&2
  exit 1
fi

PAUSED_IDS=$(docker ps -q --filter "label=aws-arena.session=${SID}" --filter "status=paused")
PAUSED_COUNT=$(printf '%s\n' "$PAUSED_IDS" | sed '/^$/d' | wc -l | tr -d ' ')
if [ "$PAUSED_COUNT" -lt 1 ]; then
  echo "FAIL: expected >= 1 paused container for session $SID, got 0" >&2
  exit 1
fi
ALL_CTRS=$(docker ps -aq --filter "label=aws-arena.session=${SID}")
for cid in $ALL_CTRS; do
  is_paused=$(docker inspect -f '{{.State.Paused}}' "$cid" 2>/dev/null || echo "false")
  if [ "$is_paused" != "true" ]; then
    echo "FAIL: container $cid for persistent session $SID is not paused (State.Paused=$is_paused)" >&2
    exit 1
  fi
done
echo "  [OK] Pause verified ($PAUSED_COUNT container(s) paused, none deleted)"

# Restart aws-arena-core (must preserve paused containers and persistent SQLite state)
echo "  Restarting aws-arena-core..."
docker restart aws-arena-core >/dev/null
wait_for_stack 45

POST_PAUSED_COUNT=$(docker ps -q --filter "label=aws-arena.session=${SID}" --filter "status=paused" | wc -l | tr -d ' ')
if [ "$POST_PAUSED_COUNT" != "$PAUSED_COUNT" ]; then
  echo "FAIL: paused container count changed across core restart (before=$PAUSED_COUNT after=$POST_PAUSED_COUNT)" >&2
  exit 1
fi

PERSIST_LIST_JSON=$(curl -fsS "$PORTAL/api/arena/sessions/persistent")
python3 - "$PERSIST_LIST_JSON" "$SID" <<'PY'
import json, sys
raw, sid = sys.argv[1:3]
sessions = json.loads(raw).get("sessions") or []
match = [s for s in sessions if s.get("id") == sid]
assert match, f"persistent session {sid} missing after core restart: {sessions}"
assert match[0].get("status") == "paused", f"expected status='paused', got {match[0].get('status')!r}"
print(f"  [OK] Persistent session {sid} survived core restart as paused")
PY

RESUME_JSON=$(curl -fsS -X POST "$PORTAL/api/arena/sessions/${SID}/resume")
RESUME_STATUS=$(json_field session status <<<"$RESUME_JSON")
if [ "$RESUME_STATUS" != "ready" ]; then
  echo "FAIL: expected session.status=ready after resume, got '$RESUME_STATUS'" >&2
  exit 1
fi
RESUMED_CLI_ENV=$(json_field cli_env <<<"$RESUME_JSON")
export_cli_env "$RESUMED_CLI_ENV"
if [ "$AWS_ACCESS_KEY_ID" != "$ORIG_AK" ]; then
  echo "FAIL: resumed AWS_ACCESS_KEY_ID mismatch (got=${AWS_ACCESS_KEY_ID}, want=${ORIG_AK})" >&2
  exit 1
fi
echo "  [OK] Resumed session $SID with identical AWS_ACCESS_KEY_ID"

GOT_PERSIST_VPC=$(aws ec2 describe-vpcs --region "$REGION" --vpc-ids "$PERSIST_VPC_ID" --query 'Vpcs[0].CidrBlock' --output text)
if [ "$GOT_PERSIST_VPC" != "10.88.0.0/16" ]; then
  echo "FAIL: expected VPC $PERSIST_VPC_ID CIDR 10.88.0.0/16 after resume, got '$GOT_PERSIST_VPC'" >&2
  exit 1
fi
aws s3api get-object --bucket "$PERSIST_BUCKET" --key hello.txt "$TMP_DIR/persist-after.txt" >/dev/null
GOT_OBJ=$(cat "$TMP_DIR/persist-after.txt")
if [ "$GOT_OBJ" != "hello-m19-persist" ]; then
  echo "FAIL: S3 object bytes mismatch after restart+resume (got='$GOT_OBJ', want='hello-m19-persist')" >&2
  exit 1
fi
echo "  [OK] VPC ($PERSIST_VPC_ID) and S3 object (s3://$PERSIST_BUCKET/hello.txt == 'hello-m19-persist') intact"

echo "[verify-m19] 7. Verifying state snapshot create, restore, and delete..."
SNAP_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"name":"baseline-m19","description":"m19 verification baseline"}' \
  "$PORTAL/api/arena/sessions/${SID}/snapshots")
SNAP_ID=$(json_field snapshot id <<<"$SNAP_JSON")
SNAP_SCOPE=$(json_field snapshot scope <<<"$SNAP_JSON")
if [ "$SNAP_SCOPE" != "control-plane-sqlite" ]; then
  echo "FAIL: expected snapshot.scope='control-plane-sqlite', got '$SNAP_SCOPE'" >&2
  exit 1
fi
SNAP_LIST=$(curl -fsS "$PORTAL/api/arena/sessions/${SID}/snapshots")
python3 - "$SNAP_LIST" "$SNAP_ID" <<'PY'
import json, sys
snaps = json.loads(sys.argv[1]).get("snapshots") or []
assert any(s.get("id") == sys.argv[2] for s in snaps), f"snapshot {sys.argv[2]} not listed: {snaps}"
print(f"  [OK] Snapshot {sys.argv[2]} created (scope=control-plane-sqlite) and listed")
PY

EXTRA_VPC_ID=$(aws ec2 create-vpc --region "$REGION" --cidr-block 10.99.0.0/16 --query 'Vpc.VpcId' --output text)
aws iam create-user --user-name m19-extra-user >/dev/null
aws iam get-user --user-name m19-extra-user >/dev/null
echo "  [OK] Created post-snapshot mutations: VPC $EXTRA_VPC_ID (10.99.0.0/16) and IAM user m19-extra-user"

RESTORE_JSON=$(curl -fsS -X POST "$PORTAL/api/arena/sessions/${SID}/snapshots/${SNAP_ID}/restore")
RESTORED_TABLES=$(json_field restored_tables <<<"$RESTORE_JSON")
if [ "$RESTORED_TABLES" -lt 1 ]; then
  echo "FAIL: expected restored_tables >= 1, got '$RESTORED_TABLES'" >&2
  exit 1
fi
echo "  [OK] Restored snapshot $SNAP_ID ($RESTORED_TABLES tables)"

VPCS_AFTER_JSON=$(aws ec2 describe-vpcs --region "$REGION" --output json)
USERS_AFTER_JSON=$(aws iam list-users --output json)
python3 - "$VPCS_AFTER_JSON" "$USERS_AFTER_JSON" "$PERSIST_VPC_ID" "$EXTRA_VPC_ID" <<'PY'
import json, sys
vpcs_doc, users_doc, persist_vpc, extra_vpc = sys.argv[1:5]
vpc_ids = {v.get("VpcId") for v in json.loads(vpcs_doc).get("Vpcs", [])}
user_names = {u.get("UserName") for u in json.loads(users_doc).get("Users", [])}
assert persist_vpc in vpc_ids, f"baseline VPC {persist_vpc} missing after restore: {vpc_ids}"
assert extra_vpc not in vpc_ids, f"extra VPC {extra_vpc} still present after restore: {vpc_ids}"
assert "m19-extra-user" not in user_names, f"extra IAM user m19-extra-user still present after restore: {user_names}"
print(f"  [OK] Restore verified ({extra_vpc} & m19-extra-user removed; {persist_vpc} intact)")
PY

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/${SID}/snapshots/${SNAP_ID}" >/dev/null
SNAP_LIST_AFTER=$(curl -fsS "$PORTAL/api/arena/sessions/${SID}/snapshots")
python3 - "$SNAP_LIST_AFTER" "$SNAP_ID" <<'PY'
import json, sys
snaps = json.loads(sys.argv[1]).get("snapshots") or []
assert all(s.get("id") != sys.argv[2] for s in snaps), f"snapshot {sys.argv[2]} still listed after delete: {snaps}"
print(f"  [OK] Snapshot {sys.argv[2]} deleted cleanly")
PY

echo "[verify-m19] 8. Destroying session $SID and verifying SQLite purge + zero Docker leaks..."
DESTROY_CODE=$(curl -sS -o "$TMP_DIR/destroy.body" -w '%{http_code}' -X DELETE "$PORTAL/api/arena/sessions/${SID}")
if [ "$DESTROY_CODE" != "200" ]; then
  echo "FAIL: DELETE /api/arena/sessions/${SID} returned HTTP $DESTROY_CODE: $(cat "$TMP_DIR/destroy.body")" >&2
  exit 1
fi

PERSIST_AFTER_DESTROY=$(curl -fsS "$PORTAL/api/arena/sessions/persistent")
python3 - "$PERSIST_AFTER_DESTROY" "$SID" <<'PY'
import json, sys
sessions = json.loads(sys.argv[1]).get("sessions") or []
assert all(s.get("id") != sys.argv[2] for s in sessions), (
    f"destroyed session {sys.argv[2]} still listed in persistent sessions: {sessions}"
)
print(f"  [OK] Destroyed session {sys.argv[2]} removed from /api/arena/sessions/persistent")
PY

python3 - "$DB_PATH" "$SID" <<'PY'
import sqlite3, sys
from urllib.parse import quote

db_path, sid = sys.argv[1:3]
conn = sqlite3.connect(f"file:{quote(db_path)}?mode=ro", uri=True, timeout=5.0)
try:
    audit_cnt = conn.execute("SELECT COUNT(*) FROM audit_events WHERE session_id = ?", (sid,)).fetchone()[0]
    ec2_cnt = conn.execute("SELECT COUNT(*) FROM ec2_resources WHERE session_id = ?", (sid,)).fetchone()[0]
    row = conn.execute("SELECT status FROM sessions WHERE id = ?", (sid,)).fetchone()
    assert audit_cnt == 0, f"expected 0 audit_events rows after destroy, got {audit_cnt}"
    assert ec2_cnt == 0, f"expected 0 ec2_resources rows after destroy, got {ec2_cnt}"
    assert row is not None and row[0] == "stopped", f"expected sessions.status='stopped', got {row!r}"
    print(f"  [OK] SQLite purged (audit_events={audit_cnt}, ec2_resources={ec2_cnt}, status={row[0]})")
finally:
    conn.close()
PY

DESTROYED_SID="$SID"
SID=""
assert_zero_leaks "session-${DESTROYED_SID}" "$DESTROYED_SID"
assert_zero_leaks "global-after-verify-m19"
echo "[verify-m19] ALL MILESTONE 19 CHECKS PASSED!"
