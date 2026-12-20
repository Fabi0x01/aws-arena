#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW_HTTP="http://127.0.0.1:4566"
GW_HTTPS="https://127.0.0.1:4567"

CONSOLE_HOST=""
SID=""
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/verify-m17.XXXXXX")"

cleanup() {
  local rc=$?
  if [ -n "$TMP_DIR" ] && [ -d "$TMP_DIR" ]; then
    rm -rf "$TMP_DIR"
  fi
  curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
  exit "$rc"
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

echo "[verify-m17] 1. Building and starting stack via setup.sh -y..."
"$ROOT/setup.sh" -y

READY=0
for _ in $(seq 1 45); do
  PORTAL_CODE=$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/" 2>/dev/null || echo "000")
  GW_CODE=$(curl -sS -o /dev/null -w '%{http_code}' "$GW_HTTP/" 2>/dev/null || echo "000")
  if [ "$PORTAL_CODE" != "000" ] && [ "$GW_CODE" != "000" ]; then
    if curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
      READY=1
      break
    fi
  fi
  sleep 1
done
if [ "$READY" -ne 1 ]; then
  echo "FAIL: stack did not become ready within 45s (portal=$PORTAL_CODE gw=$GW_CODE)" >&2
  exit 1
fi
echo "  [OK] Portal ($PORTAL_CODE) and Gateway ($GW_CODE) reachable"

echo "[verify-m17] 2. Checking CloudShell v2 image tools..."
docker run --rm aws-arena/cloudshell:local bash -c '
set -euo pipefail
aws_ver="$(aws --version 2>&1)"
echo "  aws: $aws_ver"
[[ "$aws_ver" == aws-cli/2.* ]] || { echo "FAIL: expected aws-cli/2.*, got $aws_ver" >&2; exit 1; }
git --version | head -n1 | sed "s/^/  git: /"
jq --version | sed "s/^/  jq: /"
curl --version | head -n1 | sed "s/^/  curl: /"
dig -v 2>&1 | head -n1 | sed "s/^/  dig: /"
python3 -c "import boto3; print(\"  boto3:\", boto3.__version__)"
psql --version | sed "s/^/  psql: /"
redis-cli --version | sed "s/^/  redis-cli: /"
kubectl version --client | head -n1 | sed "s/^/  kubectl: /"
terraform version | head -n1 | sed "s/^/  terraform: /"
'
echo "  [OK] All CloudShell v2 tools present and executable"

echo "[verify-m17] 3. Starting multi-region sandbox session (us-east-1, us-west-2)..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"scenario_id":"sandbox","account_id":"111111111111","air_gapped":false,"regions":["us-east-1","us-west-2"]}' \
  "$PORTAL/api/arena/sessions")

SID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["session"]["id"])' <<<"$START_JSON")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
REGIONS_OUT=$(python3 -c 'import json,sys; print(",".join(json.load(sys.stdin)["session"]["regions"]))' <<<"$START_JSON")
export_cli_env "$CLI_ENV"
CONSOLE_HOST="${SID}.console.localhost:8080"
echo "  [OK] Session $SID active (regions=$REGIONS_OUT, console=$CONSOLE_HOST)"

echo "[verify-m17] 4. Verifying live interactive PTY WebSocket..."
python3 - "$CONSOLE_HOST" <<'PY'
import base64
import hashlib
import json
import os
import re
import socket
import struct
import sys
import time

HOST_HEADER = sys.argv[1]
ORIGIN_HEADER = f"http://{HOST_HEADER}"
ANSI_RE = re.compile(r"\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07|\r")

def strip_ansi(text: str) -> str:
    return ANSI_RE.sub("", text)

class WSClient:
    def __init__(self, host: str, port: int, path: str, host_header: str, origin: str, timeout: float = 10.0):
        self.sock = socket.create_connection((host, port), timeout=timeout)
        self.sock.settimeout(timeout)
        self.buf = bytearray()
        key = base64.b64encode(os.urandom(16)).decode("ascii")
        req = (
            f"GET {path} HTTP/1.1\r\n"
            f"Host: {host_header}\r\n"
            f"Origin: {origin}\r\n"
            "Upgrade: websocket\r\n"
            "Connection: Upgrade\r\n"
            f"Sec-WebSocket-Key: {key}\r\n"
            "Sec-WebSocket-Version: 13\r\n\r\n"
        )
        self.sock.sendall(req.encode("ascii"))
        header = b""
        while b"\r\n\r\n" not in header:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise RuntimeError("EOF during WebSocket handshake")
            header += chunk
        head, rest = header.split(b"\r\n\r\n", 1)
        self.buf.extend(rest)
        head_text = head.decode("latin1")
        status_line = head_text.splitlines()[0]
        if "101" not in status_line:
            raise RuntimeError(f"WebSocket handshake failed: {status_line}\n{head_text}")
        expected = base64.b64encode(
            hashlib.sha1((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").encode("ascii")).digest()
        ).decode("ascii")
        if f"sec-websocket-accept: {expected}".lower() not in head_text.lower():
            raise RuntimeError(f"Invalid Sec-WebSocket-Accept in handshake:\n{head_text}")

    def _read_exact(self, n: int) -> bytes:
        while len(self.buf) < n:
            chunk = self.sock.recv(4096)
            if not chunk:
                raise EOFError("WebSocket connection closed")
            self.buf.extend(chunk)
        out = bytes(self.buf[:n])
        del self.buf[:n]
        return out

    def send_frame(self, opcode: int, payload: bytes) -> None:
        header = bytearray([0x80 | opcode])
        length = len(payload)
        if length < 126:
            header.append(0x80 | length)
        elif length < 65536:
            header.append(0x80 | 126)
            header.extend(struct.pack("!H", length))
        else:
            header.append(0x80 | 127)
            header.extend(struct.pack("!Q", length))
        mask = os.urandom(4)
        header.extend(mask)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
        self.sock.sendall(bytes(header) + masked)

    def send_bin(self, data: bytes) -> None:
        self.send_frame(0x2, data)

    def send_text(self, text: str) -> None:
        self.send_frame(0x1, text.encode("utf-8"))

    def recv_frame(self, timeout: float):
        self.sock.settimeout(timeout)
        b0, b1 = self._read_exact(2)
        fin = (b0 & 0x80) != 0
        opcode = b0 & 0x0F
        masked = (b1 & 0x80) != 0
        length = b1 & 0x7F
        if length == 126:
            length = struct.unpack("!H", self._read_exact(2))[0]
        elif length == 127:
            length = struct.unpack("!Q", self._read_exact(8))[0]
        mask = self._read_exact(4) if masked else None
        data = self._read_exact(length)
        if mask is not None:
            data = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
        return fin, opcode, data

    def read_until(self, needle: str, timeout: float = 10.0) -> str:
        deadline = time.monotonic() + timeout
        collected = ""
        frag_buf = bytearray()
        frag_op = None
        while time.monotonic() < deadline:
            rem = max(0.05, deadline - time.monotonic())
            try:
                fin, op, data = self.recv_frame(rem)
            except socket.timeout:
                break
            if op == 0x9:  # ping
                self.send_frame(0xA, data)
                continue
            if op == 0xA:  # pong
                continue
            if op == 0x8:  # close
                raise RuntimeError(f"Unexpected WS close while waiting for {needle!r}; saw:\n{collected}")
            if op == 0x0:
                frag_buf.extend(data)
                if fin:
                    payload = bytes(frag_buf)
                    frag_buf.clear()
                    frag_op = None
                else:
                    continue
            elif not fin:
                frag_op = op
                frag_buf = bytearray(data)
                continue
            else:
                payload = data
            collected += strip_ansi(payload.decode("utf-8", errors="replace"))
            if needle in collected:
                return collected
        raise AssertionError(f"Timed out waiting for {needle!r} after {timeout}s; captured:\n{collected[-1000:]}")

    def drain(self, quiet_window: float = 0.25, max_time: float = 2.0) -> str:
        deadline = time.monotonic() + max_time
        out = ""
        while time.monotonic() < deadline:
            try:
                fin, op, data = self.recv_frame(quiet_window)
                if op == 0x9:
                    self.send_frame(0xA, data)
                elif op in (0x1, 0x2):
                    out += strip_ansi(data.decode("utf-8", errors="replace"))
            except (socket.timeout, EOFError):
                break
        return out

    def close(self) -> None:
        try:
            self.send_frame(0x8, struct.pack("!H", 1000))
        except Exception:
            pass
        try:
            self.sock.close()
        except Exception:
            pass

# Session 1: us-west-2
ws = WSClient("127.0.0.1", 8080, "/ws/terminal/cloudshell?region=us-west-2&cols=100&rows=30", HOST_HEADER, ORIGIN_HEADER)
try:
    ws.drain(0.3, 1.5)
    # 1. Persistent cwd across separate commands
    ws.send_bin(b"cd /tmp\n")
    ws.drain(0.2, 0.8)
    ws.send_bin(b'printf "PWD_""OUT=%s\\n" "$(pwd)"\n')
    out = ws.read_until("PWD_OUT=/tmp", timeout=6.0)
    assert "PWD_OUT=/tmp" in out, out
    print("  [OK] PTY cd /tmp persists across commands")

    # 2. Persistent env var across separate commands
    ws.send_bin(b"export M17_VAR=pty_ok\n")
    ws.drain(0.2, 0.8)
    ws.send_bin(b'echo "V""AL=$M17_VAR"\n')
    out = ws.read_until("VAL=pty_ok", timeout=6.0)
    assert "VAL=pty_ok" in out, out
    print("  [OK] PTY env var M17_VAR persists across commands")

    # 3. Region env matches query parameter
    ws.send_bin(b'echo "R""EG=$AWS_DEFAULT_REGION"\n')
    out = ws.read_until("REG=us-west-2", timeout=6.0)
    assert "REG=us-west-2" in out, out
    print("  [OK] PTY AWS_DEFAULT_REGION=us-west-2")

    # 4. Text resize control frame
    ws.send_text(json.dumps({"type": "resize", "cols": 120, "rows": 35}))
    ws.send_bin(b'echo "SZ=""$(stty size)"\n')
    out = ws.read_until("SZ=35 120", timeout=6.0)
    assert "SZ=35 120" in out, out
    print("  [OK] PTY resize text frame updated size to 35x120")

    # 5. aws --version inside PTY is aws-cli/2.*
    ws.send_bin(b'echo "C""LI=$(aws --version 2>&1)"\n')
    out = ws.read_until("CLI=aws-cli/2.", timeout=10.0)
    assert "CLI=aws-cli/2." in out, out
    print("  [OK] PTY aws --version is aws-cli/2.*")

    # 6. Ctrl+C interrupts sleep 30 quickly
    ws.send_bin(b"sleep 30\n")
    time.sleep(0.5)
    t0 = time.monotonic()
    ws.send_bin(b"\x03")
    time.sleep(0.15)
    ws.send_bin(b'echo "AFTER_""SIGINT"\n')
    out = ws.read_until("AFTER_SIGINT", timeout=3.5)
    elapsed = time.monotonic() - t0
    assert "AFTER_SIGINT" in out, out
    print(f"  [OK] PTY Ctrl+C interrupted sleep 30 in {elapsed:.2f}s")

    # 7. Write sentinel file to persistent $HOME
    ws.send_bin(b'echo persist_ok > ~/.m17_sentinel && echo "WROTE_""SENTINEL"\n')
    ws.read_until("WROTE_SENTINEL", timeout=6.0)
    print("  [OK] PTY wrote ~/.m17_sentinel")
finally:
    ws.close()

# Session 2: reconnect with region=us-east-1 and verify persistence + new region
ws2 = WSClient("127.0.0.1", 8080, "/ws/terminal/cloudshell?region=us-east-1&cols=100&rows=30", HOST_HEADER, ORIGIN_HEADER)
try:
    ws2.drain(0.3, 1.5)
    ws2.send_bin(b'echo "SENT=""$(cat ~/.m17_sentinel)"\n')
    out = ws2.read_until("SENT=persist_ok", timeout=6.0)
    assert "SENT=persist_ok" in out, out
    ws2.send_bin(b'echo "R""EG2=$AWS_DEFAULT_REGION"\n')
    out = ws2.read_until("REG2=us-east-1", timeout=6.0)
    assert "REG2=us-east-1" in out, out
    print("  [OK] PTY reconnect persisted ~/.m17_sentinel and switched AWS_DEFAULT_REGION=us-east-1")
finally:
    ws2.close()
PY

echo "[verify-m17] 5. Verifying IAM managed policies, GetUserPolicy, and CreateServiceLinkedRole..."
LIST_POLICIES=$(aws iam list-policies --scope AWS --output json)
python3 -c '
import json, sys
pols = json.load(sys.stdin)["Policies"]
arns = {p["Arn"] for p in pols}
assert "arn:aws:iam::aws:policy/ReadOnlyAccess" in arns, f"ReadOnlyAccess missing from {len(pols)} AWS policies"
print(f"  [OK] list-policies --scope AWS returned {len(pols)} policies including ReadOnlyAccess")
' <<<"$LIST_POLICIES"

aws iam create-user --user-name m17-ro-user >/dev/null
aws iam attach-user-policy --user-name m17-ro-user --policy-arn arn:aws:iam::aws:policy/ReadOnlyAccess
INLINE_DOC='{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"sts:GetCallerIdentity","Resource":"*"}]}'
aws iam put-user-policy --user-name m17-ro-user --policy-name m17-inline --policy-document "$INLINE_DOC"
GOT_INLINE=$(aws iam get-user-policy --user-name m17-ro-user --policy-name m17-inline --output json)
python3 -c '
import json, sys
doc = json.load(sys.stdin)["PolicyDocument"]
if isinstance(doc, str):
    import urllib.parse
    doc = json.loads(urllib.parse.unquote(doc))
stmt = doc["Statement"][0]
actions = [stmt["Action"]] if isinstance(stmt["Action"], str) else stmt["Action"]
assert "sts:GetCallerIdentity" in actions, f"unexpected inline policy doc: {doc}"
print("  [OK] get-user-policy returned m17-inline policy document")
' <<<"$GOT_INLINE"

SLR_OUT=$(aws iam create-service-linked-role --aws-service-name elasticloadbalancing.amazonaws.com --output json)
python3 -c '
import json, sys
arn = json.load(sys.stdin)["Role"]["Arn"]
assert "aws-service-role/elasticloadbalancing.amazonaws.com/" in arn, f"unexpected SLR ARN: {arn}"
print(f"  [OK] create-service-linked-role returned {arn}")
' <<<"$SLR_OUT"

KEY_JSON=$(aws iam create-access-key --user-name m17-ro-user --output json)
RO_AK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessKey"]["AccessKeyId"])' <<<"$KEY_JSON")
RO_SK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessKey"]["SecretAccessKey"])' <<<"$KEY_JSON")
(
  export AWS_ACCESS_KEY_ID="$RO_AK"
  export AWS_SECRET_ACCESS_KEY="$RO_SK"
  unset AWS_SESSION_TOKEN
  aws iam list-users >/dev/null
  aws s3api list-buckets >/dev/null
  echo "  [OK] ReadOnlyAccess user allowed iam:ListUsers and s3:ListAllMyBuckets"
  if aws cloudwatch list-metrics --region us-east-1 >/dev/null 2>&1; then
    echo "  [OK] ReadOnlyAccess user also allowed cloudwatch:ListMetrics"
  else
    echo "  [NOTE] ReadOnlyAccess cloudwatch:ListMetrics denied (known monitoring: vs cloudwatch: prefix mismatch)"
  fi
)

echo "[verify-m17] 6. Verifying global services & multi-region EC2 isolation..."
VPC_EAST=$(aws ec2 create-vpc --region us-east-1 --cidr-block 10.171.0.0/16 --query 'Vpc.VpcId' --output text)
VPC_WEST=$(aws ec2 create-vpc --region us-west-2 --cidr-block 10.172.0.0/16 --query 'Vpc.VpcId' --output text)
EAST_VPCS=$(aws ec2 describe-vpcs --region us-east-1 --output json)
WEST_VPCS=$(aws ec2 describe-vpcs --region us-west-2 --output json)
python3 - "$VPC_EAST" "$VPC_WEST" "$EAST_VPCS" "$WEST_VPCS" <<'PY'
import json, sys
vpc_east, vpc_west, east_raw, west_raw = sys.argv[1:5]
east_ids = {v["VpcId"] for v in json.loads(east_raw)["Vpcs"]}
west_ids = {v["VpcId"] for v in json.loads(west_raw)["Vpcs"]}
assert vpc_east in east_ids, f"{vpc_east} missing in us-east-1: {east_ids}"
assert vpc_west not in east_ids, f"{vpc_west} leaked into us-east-1: {east_ids}"
assert vpc_west in west_ids, f"{vpc_west} missing in us-west-2: {west_ids}"
assert vpc_east not in west_ids, f"{vpc_east} leaked into us-west-2: {west_ids}"
print(f"  [OK] VPC region isolation verified (east={vpc_east}, west={vpc_west})")
PY
aws sts get-caller-identity >/dev/null
aws iam list-roles >/dev/null
aws route53 list-hosted-zones >/dev/null
echo "  [OK] Global services (sts, iam, route53) succeeded"

echo "[verify-m17] 7. Verifying CA cert, CBOR CloudWatch (HTTP :4566 + HTTPS :4567), and S3..."
CA_FILE="$TMP_DIR/arena-ca.pem"
curl -fsS "$PORTAL/api/arena/ca.pem" -o "$CA_FILE"
if grep -q "PRIVATE KEY" "$CA_FILE"; then
  echo "FAIL: /api/arena/ca.pem leaked a private key!" >&2
  exit 1
fi
openssl x509 -in "$CA_FILE" -noout -subject -issuer | sed 's/^/  ca.pem: /'
echo "  [OK] /api/arena/ca.pem is a valid X.509 certificate with no private key"

START_TIME=$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc) - datetime.timedelta(minutes=10)).strftime("%Y-%m-%dT%H:%M:%SZ"))')
END_TIME=$(python3 -c 'import datetime; print((datetime.datetime.now(datetime.timezone.utc) + datetime.timedelta(minutes=10)).strftime("%Y-%m-%dT%H:%M:%SZ"))')

for label in http https; do
  if [ "$label" = "http" ]; then
    EP="$GW_HTTP"
    METRIC="LatencyHTTP"
    EXTRA_ENV=(env -u AWS_CA_BUNDLE)
  else
    EP="$GW_HTTPS"
    METRIC="LatencyHTTPS"
    EXTRA_ENV=(env "AWS_CA_BUNDLE=$CA_FILE")
  fi
  "${EXTRA_ENV[@]}" aws cloudwatch put-metric-data \
    --endpoint-url "$EP" --region us-east-1 \
    --namespace M17Verify --metric-name "$METRIC" --value 42.5 --unit Milliseconds
  METRICS_JSON=$("${EXTRA_ENV[@]}" aws cloudwatch list-metrics \
    --endpoint-url "$EP" --region us-east-1 --namespace M17Verify --output json)
  STATS_JSON=$("${EXTRA_ENV[@]}" aws cloudwatch get-metric-statistics \
    --endpoint-url "$EP" --region us-east-1 \
    --namespace M17Verify --metric-name "$METRIC" \
    --start-time "$START_TIME" --end-time "$END_TIME" \
    --period 60 --statistics Average --output json)
  python3 - "$label" "$EP" "$METRIC" "$METRICS_JSON" "$STATS_JSON" <<'PY'
import json, sys
label, ep, metric, metrics_raw, stats_raw = sys.argv[1:6]
names = {m["MetricName"] for m in json.loads(metrics_raw).get("Metrics", [])}
assert metric in names, f"{label} list-metrics missing {metric}: {names}"
dps = json.loads(stats_raw).get("Datapoints", [])
assert len(dps) >= 1, f"{label} get-metric-statistics returned no datapoints: {stats_raw}"
avg = dps[0]["Average"]
assert abs(avg - 42.5) < 1e-6, f"{label} expected Average=42.5, got {avg}"
print(f"  [OK] CloudWatch CBOR verified over {label.upper()} ({ep}): metric={metric} avg={avg}")
PY
done

# S3 checks
aws s3api create-bucket --bucket m17-s3-verify --region us-east-1 >/dev/null
printf 'hello-from-m17-a\n' > "$TMP_DIR/a.txt"
printf 'hello-from-m17-b\n' > "$TMP_DIR/b.txt"
aws s3api put-object --bucket m17-s3-verify --key a.txt --body "$TMP_DIR/a.txt" >/dev/null
aws s3api put-object --bucket m17-s3-verify --key b.txt --body "$TMP_DIR/b.txt" >/dev/null

# Presigned GET (path-style default)
PRESIGN_URL=$(aws s3 presign s3://m17-s3-verify/a.txt --region us-east-1 --endpoint-url "$GW_HTTP" --expires-in 300)
PRESIGN_BODY=$(curl -fsS "$PRESIGN_URL")
if [ "$PRESIGN_BODY" != "hello-from-m17-a" ]; then
  echo "FAIL: presigned GET returned '$PRESIGN_BODY', expected 'hello-from-m17-a'" >&2
  exit 1
fi
echo "  [OK] S3 presigned GET returned exact object content"

# Virtual-hosted-style GET using signed presigned URL targeting s3.localhost:4566
S3_CFG="$TMP_DIR/s3-vhost.config"
cat > "$S3_CFG" <<EOF
[default]
s3 =
    addressing_style = virtual
EOF
VHOST_URL=$(AWS_CONFIG_FILE="$S3_CFG" aws s3 presign s3://m17-s3-verify/a.txt --region us-east-1 --endpoint-url "http://s3.localhost:4566" --expires-in 300)
echo "  vhost url prefix: ${VHOST_URL%%\?*}"
if [[ "$VHOST_URL" != http://m17-s3-verify.s3.localhost:4566/a.txt* ]]; then
  echo "FAIL: expected virtual-hosted presign URL, got $VHOST_URL" >&2
  exit 1
fi
VHOST_BODY=$(curl -fsS --resolve m17-s3-verify.s3.localhost:4566:127.0.0.1 "$VHOST_URL")
if [ "$VHOST_BODY" != "hello-from-m17-a" ]; then
  echo "FAIL: virtual-hosted GET returned '$VHOST_BODY', expected 'hello-from-m17-a'" >&2
  exit 1
fi
echo "  [OK] S3 virtual-hosted-style GET (m17-s3-verify.s3.localhost:4566) succeeded"

# DeleteObjects
DEL_OUT=$(aws s3api delete-objects --bucket m17-s3-verify --delete 'Objects=[{Key=a.txt},{Key=b.txt}]' --output json)
python3 -c '
import json, sys
d = json.load(sys.stdin)
deleted = {x["Key"] for x in d.get("Deleted", [])}
errs = d.get("Errors", [])
assert not errs, f"delete-objects errors: {errs}"
assert deleted == {"a.txt", "b.txt"}, f"unexpected Deleted keys: {deleted}"
print("  [OK] S3 delete-objects deleted a.txt and b.txt")
' <<<"$DEL_OUT"
LEFT_COUNT=$(aws s3api list-objects-v2 --bucket m17-s3-verify --query 'KeyCount' --output text)
if [ "$LEFT_COUNT" != "0" ] && [ "$LEFT_COUNT" != "None" ]; then
  echo "FAIL: expected 0 objects remaining after delete-objects, got $LEFT_COUNT" >&2
  exit 1
fi

echo "[verify-m17] 8. Verifying EC2 pagination, wildcard filters, and route53:GetChange..."
AL_IMAGES=$(aws ec2 describe-images --region us-east-1 --filters Name=name,Values='al2023*' --output json)
python3 -c '
import json, sys
imgs = json.load(sys.stdin).get("Images", [])
assert len(imgs) >= 1, "expected at least 1 al2023* image"
assert all(i["Name"].startswith("al2023") for i in imgs), f"non-matching image returned: {imgs}"
print(f"  [OK] ec2 describe-images wildcard al2023* returned {len(imgs)} image(s)")
' <<<"$AL_IMAGES"

# AWS CLI v2 enforces EC2 DescribeVpcs MaxResults min value of 5; create 5 more VPCs
# (6+ total in us-east-1) so --max-results 5 genuinely paginates across >= 2 pages.
EXPECTED_EAST_VPCS=("$VPC_EAST")
for octet in 173 174 175 176 177; do
  vid=$(aws ec2 create-vpc --region us-east-1 --cidr-block "10.${octet}.0.0/16" --query 'Vpc.VpcId' --output text)
  EXPECTED_EAST_VPCS+=("$vid")
done
python3 - "${EXPECTED_EAST_VPCS[@]}" <<'PY'
import json, subprocess, sys
want_vpcs = set(sys.argv[1:])
seen = []
token = None
pages = 0
while True:
    cmd = ["aws", "ec2", "describe-vpcs", "--region", "us-east-1", "--max-results", "5", "--no-paginate", "--output", "json"]
    if token:
        cmd.extend(["--next-token", token])
    res = subprocess.run(cmd, capture_output=True, text=True)
    if res.returncode != 0:
        raise RuntimeError(f"describe-vpcs failed ({res.returncode}): {res.stderr}")
    data = json.loads(res.stdout)
    pages += 1
    vpcs = data.get("Vpcs", [])
    assert len(vpcs) <= 5, f"expected <=5 VPCs per page, got {len(vpcs)} on page {pages}"
    for v in vpcs:
        vid = v["VpcId"]
        assert vid not in seen, f"duplicate VPC {vid} across pages: {seen}"
        seen.append(vid)
    token = data.get("NextToken")
    if not token:
        break
    if pages > 20:
        raise AssertionError("pagination loop exceeded 20 pages")
assert pages >= 2, f"expected >=2 pages with --max-results 5, got {pages} (seen={seen})"
missing = want_vpcs - set(seen)
assert not missing, f"missing expected VPCs {missing} in {seen}"
print(f"  [OK] ec2 describe-vpcs pagination (--max-results 5) returned {pages} pages with {len(seen)} unique VPCs")
PY

HZ_OUT=$(aws route53 create-hosted-zone --name m17.internal. --caller-reference "m17-$(date +%s)" --output json)
CHANGE_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["ChangeInfo"]["Id"])' <<<"$HZ_OUT")
CHANGE_OUT=$(aws route53 get-change --id "$CHANGE_ID" --output json)
python3 - "$CHANGE_ID" "$CHANGE_OUT" <<'PY'
import json, sys
cid, raw = sys.argv[1:3]
status = json.loads(raw)["ChangeInfo"]["Status"]
assert status == "INSYNC", f"expected INSYNC for {cid}, got {status}"
print(f"  [OK] route53 get-change ({cid}) status={status}")
PY

echo "[verify-m17] 9. Stopping session and asserting zero resource leaks..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
CONSOLE_HOST=""
assert_zero_leaks "after-verify-m17"
echo "[verify-m17] ALL MILESTONE 17 CHECKS PASSED!"
