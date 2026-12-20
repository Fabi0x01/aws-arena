#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW_HTTP="http://127.0.0.1:4566"
GW_HTTPS="https://127.0.0.1:4567"
INGRESS_TLS="https://127.0.0.1:8443"
ACCOUNT_ID="111111111111"
REGION="us-east-1"

SID=""
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/verify-m18.XXXXXX")"
CA_PEM="$TMP_DIR/arena-ca.pem"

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
  local ctrs=0 nets=0 vols=0 imgs=0 kinds=0
  for _ in $(seq 1 10); do
    ctrs=$(docker ps -aq --filter label=aws-arena.session | wc -l | tr -d ' ')
    nets=$(docker network ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
    vols=$(docker volume ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
    imgs=$(docker images -q --filter label=aws-arena.session | sort -u | wc -l | tr -d ' ')
    kinds=$(kind get clusters 2>/dev/null | grep -c '^arena-' || true)
    if [ "$ctrs" = "0" ] && [ "$nets" = "0" ] && [ "$vols" = "0" ] && [ "$imgs" = "0" ] && [ "$kinds" = "0" ]; then
      break
    fi
    sleep 1
  done
  echo "[$label] containers=$ctrs networks=$nets volumes=$vols images=$imgs kind_clusters=$kinds"
  if [ "$ctrs" != "0" ] || [ "$nets" != "0" ] || [ "$vols" != "0" ] || [ "$imgs" != "0" ] || [ "$kinds" != "0" ]; then
    echo "FAIL: resource leak detected at $label" >&2
    if [ "$ctrs" != "0" ]; then
      docker ps -a --filter label=aws-arena.session --format '  leaked container: {{.Names}} ({{.Status}})' >&2 || true
    fi
    if [ "$nets" != "0" ]; then
      docker network ls --filter label=aws-arena.session --format '  leaked network: {{.Name}}' >&2 || true
    fi
    if [ "$vols" != "0" ]; then
      docker volume ls --filter label=aws-arena.session --format '  leaked volume: {{.Name}}' >&2 || true
    fi
    if [ "$imgs" != "0" ]; then
      docker images --filter label=aws-arena.session --format '  leaked image: {{.Repository}}:{{.Tag}} ({{.ID}})' >&2 || true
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

wait_for_instance_state() {
  local inst_id="$1"
  local want_state="$2"
  local max_tries="${3:-30}"
  local cur=""
  for _ in $(seq 1 "$max_tries"); do
    cur=$(aws ec2 describe-instances --region "$REGION" --instance-ids "$inst_id" \
      --query 'Reservations[0].Instances[0].State.Name' --output text 2>/dev/null || echo "")
    if [ "$cur" = "$want_state" ]; then
      return 0
    fi
    sleep 1
  done
  echo "FAIL: instance $inst_id did not reach state '$want_state' within ${max_tries}s (last='$cur')" >&2
  exit 1
}

wait_for_container_running() {
  local ctr_name="$1"
  local max_tries="${2:-30}"
  local status=""
  for _ in $(seq 1 "$max_tries"); do
    status=$(docker inspect -f '{{.State.Status}}' "$ctr_name" 2>/dev/null || echo "")
    if [ "$status" = "running" ]; then
      return 0
    fi
    sleep 1
  done
  echo "FAIL: container $ctr_name did not become running within ${max_tries}s (last='$status')" >&2
  exit 1
}

echo "[verify-m18] 1. Building and starting stack via setup.sh -y..."
"$ROOT/setup.sh" -y

READY=0
PORTAL_CODE="000"
GW_CODE="000"
GW_TLS_CODE="000"
INGRESS_TLS_CODE="000"
for _ in $(seq 1 45); do
  PORTAL_CODE=$(curl -sS -o /dev/null -w '%{http_code}' "$PORTAL/" 2>/dev/null || echo "000")
  GW_CODE=$(curl -sS -o /dev/null -w '%{http_code}' "$GW_HTTP/" 2>/dev/null || echo "000")
  if [ "$PORTAL_CODE" != "000" ] && [ "$GW_CODE" != "000" ]; then
    if curl -fsS "$PORTAL/api/arena/ca.pem" -o "$CA_PEM" 2>/dev/null && [ -s "$CA_PEM" ]; then
      GW_TLS_CODE=$(curl -sS --cacert "$CA_PEM" -o /dev/null -w '%{http_code}' "$GW_HTTPS/" 2>/dev/null || echo "000")
      INGRESS_TLS_CODE=$(curl -sS --cacert "$CA_PEM" -o /dev/null -w '%{http_code}' "$INGRESS_TLS/" 2>/dev/null || echo "000")
      if [ "$GW_TLS_CODE" != "000" ] && [ "$INGRESS_TLS_CODE" != "000" ] && curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
        READY=1
        break
      fi
    fi
  fi
  sleep 1
done
if [ "$READY" -ne 1 ]; then
  echo "FAIL: stack did not become ready within 45s (portal=$PORTAL_CODE gw=$GW_CODE gw_tls=$GW_TLS_CODE ingress_tls=$INGRESS_TLS_CODE)" >&2
  exit 1
fi
if grep -q "PRIVATE KEY" "$CA_PEM"; then
  echo "FAIL: /api/arena/ca.pem leaked a private key!" >&2
  exit 1
fi
echo "  [OK] Ports :8080 ($PORTAL_CODE), :4566 ($GW_CODE), :4567 ($GW_TLS_CODE), :8443 ($INGRESS_TLS_CODE) ready; CA cert downloaded"

echo "[verify-m18] 2. Starting sandbox session ($ACCOUNT_ID, $REGION)..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d "{\"scenario_id\":\"sandbox\",\"account_id\":\"$ACCOUNT_ID\",\"air_gapped\":false,\"regions\":[\"$REGION\"]}" \
  "$PORTAL/api/arena/sessions")

SID=$(json_field session id <<<"$START_JSON")
CLI_ENV=$(json_field cli_env <<<"$START_JSON")
export_cli_env "$CLI_ENV"
echo "  [OK] Session $SID active"

echo "[verify-m18] 3. Verifying runtime images (vpc-router vpc-agent & lambda-runtime boto3)..."
docker run --rm --entrypoint sh aws-arena/vpc-router:local -c 'test -x /usr/local/bin/vpc-agent && echo "  vpc-agent: executable"'
docker run --rm --entrypoint python3 aws-arena/lambda-runtime:local -c 'import boto3; print("  boto3:", boto3.__version__)'
echo "  [OK] Runtime images verified"

echo "[verify-m18] 4. Verifying VPC + EC2 + IMDSv2 + Route 53 private Alias DNS..."
VPC_ID=$(aws ec2 create-vpc --region "$REGION" --cidr-block 10.180.0.0/16 --query 'Vpc.VpcId' --output text)
SUB_ID=$(aws ec2 create-subnet --region "$REGION" --vpc-id "$VPC_ID" --cidr-block 10.180.1.0/24 --availability-zone "${REGION}a" --query 'Subnet.SubnetId' --output text)
SG_ID=$(aws ec2 create-security-group --region "$REGION" --vpc-id "$VPC_ID" --group-name m18-sg --description "m18 verify sg" --query 'GroupId' --output text)
aws ec2 authorize-security-group-ingress --region "$REGION" --group-id "$SG_ID" --protocol tcp --port 2049 --cidr 10.180.0.0/16 >/dev/null

INST_ID=$(aws ec2 run-instances --region "$REGION" \
  --image-id ami-arena-al2023 \
  --instance-type t3.micro \
  --subnet-id "$SUB_ID" \
  --security-group-ids "$SG_ID" \
  --query 'Instances[0].InstanceId' --output text)
EC2_CTR="aws-arena-ec2-${SID}-${INST_ID}"
wait_for_instance_state "$INST_ID" "running" 30
wait_for_container_running "$EC2_CTR" 30
echo "  [OK] EC2 instance $INST_ID running ($EC2_CTR)"

# Verify IMDSv2 from inside the instance using python3 (installed in ec2-al2023)
IMDS_OK=0
for _ in $(seq 1 20); do
  if docker exec "$EC2_CTR" python3 - "$INST_ID" <<'PY'
import sys, urllib.error, urllib.request

want_id = sys.argv[1]
base = "http://169.254.169.254"

# Without token must be rejected (401)
try:
    urllib.request.urlopen(f"{base}/latest/meta-data/instance-id", timeout=3)
    raise AssertionError("expected 401 without IMDSv2 token")
except urllib.error.HTTPError as e:
    assert e.code == 401, f"expected 401 without token, got {e.code}"

# Fetch IMDSv2 session token
tok_req = urllib.request.Request(
    f"{base}/latest/api/token",
    method="PUT",
    headers={"X-aws-ec2-metadata-token-ttl-seconds": "60"},
)
with urllib.request.urlopen(tok_req, timeout=3) as resp:
    assert resp.status == 200, f"token status {resp.status}"
    token = resp.read().decode().strip()
assert token, "empty IMDSv2 token"

def get_meta(path: str) -> str:
    req = urllib.request.Request(f"{base}{path}", headers={"X-aws-ec2-metadata-token": token})
    with urllib.request.urlopen(req, timeout=3) as resp:
        assert resp.status == 200, f"{path} status {resp.status}"
        return resp.read().decode().strip()

got_id = get_meta("/latest/meta-data/instance-id")
got_ami = get_meta("/latest/meta-data/ami-id")
assert got_id == want_id, f"instance-id mismatch: got {got_id!r}, want {want_id!r}"
assert got_ami == "ami-arena-al2023", f"ami-id mismatch: got {got_ami!r}, want 'ami-arena-al2023'"
print(f"  [OK] IMDSv2 verified (instance-id={got_id}, ami-id={got_ami}, unauth=401)")
PY
  then
    IMDS_OK=1
    break
  fi
  sleep 1
done
if [ "$IMDS_OK" -ne 1 ]; then
  echo "FAIL: IMDSv2 check did not pass inside $EC2_CTR" >&2
  exit 1
fi

# Verify Route 53 private hosted zone Alias record resolution from inside EC2
HZ_JSON=$(aws route53 create-hosted-zone \
  --name m18.internal. \
  --caller-reference "m18-$(date +%s)" \
  --vpc "VPCRegion=${REGION},VPCId=${VPC_ID}" \
  --hosted-zone-config PrivateZone=true \
  --output json)
HZ_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["HostedZone"]["Id"].split("/")[-1])' <<<"$HZ_JSON")

cat > "$TMP_DIR/r53-alias.json" <<EOF
{
  "Changes": [
    {
      "Action": "UPSERT",
      "ResourceRecordSet": {
        "Name": "target.m18.internal.",
        "Type": "A",
        "TTL": 60,
        "ResourceRecords": [{"Value": "10.180.1.250"}]
      }
    },
    {
      "Action": "UPSERT",
      "ResourceRecordSet": {
        "Name": "alias.m18.internal.",
        "Type": "A",
        "AliasTarget": {
          "HostedZoneId": "$HZ_ID",
          "DNSName": "target.m18.internal.",
          "EvaluateTargetHealth": false
        }
      }
    }
  ]
}
EOF
aws route53 change-resource-record-sets --hosted-zone-id "$HZ_ID" --change-batch "file://$TMP_DIR/r53-alias.json" >/dev/null

DNS_OK=0
DNS_OUT=""
for _ in $(seq 1 20); do
  if DNS_OUT=$(docker exec "$EC2_CTR" python3 -c 'import socket; print(socket.gethostbyname("alias.m18.internal"))' 2>/dev/null); then
    if [ "$DNS_OUT" = "10.180.1.250" ]; then
      DNS_OK=1
      break
    fi
  fi
  sleep 1
done
if [ "$DNS_OK" -ne 1 ]; then
  echo "FAIL: Route 53 Alias alias.m18.internal did not resolve to 10.180.1.250 (got='$DNS_OUT')" >&2
  exit 1
fi
echo "  [OK] Route 53 private Alias DNS resolved alias.m18.internal -> $DNS_OUT"

echo "[verify-m18] 5. Verifying Streaming ALB + ACM TLS (:8443) + WAFv2..."
ALB_JSON=$(aws elbv2 create-load-balancer --region "$REGION" \
  --name m18-alb \
  --type application \
  --scheme internet-facing \
  --subnets "$SUB_ID" \
  --security-groups "$SG_ID" \
  --output json)
ALB_ARN=$(json_field LoadBalancers 0 LoadBalancerArn <<<"$ALB_JSON")
ALB_DNS=$(json_field LoadBalancers 0 DNSName <<<"$ALB_JSON")

# HTTPS listener with fixed-response so verification is deterministic without backend startup lag
CERT_ARN="arn:aws:acm:${REGION}:${ACCOUNT_ID}:certificate/m18-verify-cert"
aws elbv2 create-listener --region "$REGION" \
  --load-balancer-arn "$ALB_ARN" \
  --protocol HTTPS \
  --port 443 \
  --certificates "CertificateArn=$CERT_ARN" \
  --default-actions '[{"Type":"fixed-response","FixedResponseConfig":{"StatusCode":"200","ContentType":"application/json","MessageBody":"{\"alb\":\"ok\"}"}}]' >/dev/null

# Verify TLS handshake on :8443 using downloaded local CA (NO -k!)
ALB_TLS_BODY="$TMP_DIR/alb-tls.body"
ALB_TLS_CODE=$(curl -sS --cacert "$CA_PEM" \
  --resolve "${ALB_DNS}:8443:127.0.0.1" \
  -o "$ALB_TLS_BODY" -w '%{http_code}' \
  "https://${ALB_DNS}:8443/health")
if [ "$ALB_TLS_CODE" != "200" ] || ! grep -q '"alb":"ok"' "$ALB_TLS_BODY"; then
  echo "FAIL: ALB HTTPS :8443 expected 200 {\"alb\":\"ok\"}, got $ALB_TLS_CODE: $(cat "$ALB_TLS_BODY")" >&2
  exit 1
fi
echo "  [OK] ALB HTTPS TLS handshake verified on :8443 without -k ($ALB_DNS -> 200)"

# Create WAFv2 WebACL blocking header x-m18-block: yes (SearchString is base64("yes") = "eWVz")
cat > "$TMP_DIR/waf-rules.json" <<'EOF'
[
  {
    "Name": "block-m18-header",
    "Priority": 1,
    "Action": {"Block": {}},
    "Statement": {
      "ByteMatchStatement": {
        "SearchString": "eWVz",
        "FieldToMatch": {"SingleHeader": {"Name": "x-m18-block"}},
        "TextTransformations": [{"Priority": 0, "Type": "LOWERCASE"}],
        "PositionalConstraint": "EXACTLY"
      }
    },
    "VisibilityConfig": {
      "SampledRequestsEnabled": true,
      "CloudWatchMetricsEnabled": false,
      "MetricName": "blockM18Header"
    }
  }
]
EOF
ACL_ARN=$(aws wafv2 create-web-acl --region "$REGION" \
  --name m18-acl \
  --scope REGIONAL \
  --default-action 'Allow={}' \
  --visibility-config SampledRequestsEnabled=true,CloudWatchMetricsEnabled=false,MetricName=m18Acl \
  --rules "file://$TMP_DIR/waf-rules.json" \
  --query 'Summary.ARN' --output text)
aws wafv2 associate-web-acl --region "$REGION" --web-acl-arn "$ACL_ARN" --resource-arn "$ALB_ARN" >/dev/null

WAF_BLOCK_CODE="000"
for _ in $(seq 1 10); do
  WAF_BLOCK_CODE=$(curl -sS --cacert "$CA_PEM" \
    --resolve "${ALB_DNS}:8443:127.0.0.1" \
    -H "x-m18-block: yes" \
    -o /dev/null -w '%{http_code}' \
    "https://${ALB_DNS}:8443/check")
  if [ "$WAF_BLOCK_CODE" = "403" ]; then
    break
  fi
  sleep 1
done
if [ "$WAF_BLOCK_CODE" != "403" ]; then
  echo "FAIL: WAFv2 blocked request expected 403, got $WAF_BLOCK_CODE" >&2
  exit 1
fi
WAF_ALLOW_CODE=$(curl -sS --cacert "$CA_PEM" \
  --resolve "${ALB_DNS}:8443:127.0.0.1" \
  -o /dev/null -w '%{http_code}' \
  "https://${ALB_DNS}:8443/check")
if [ "$WAF_ALLOW_CODE" != "200" ]; then
  echo "FAIL: WAFv2 allowed request expected 200, got $WAF_ALLOW_CODE" >&2
  exit 1
fi
echo "  [OK] WAFv2 enforced on ALB (blocked=403, allowed=200)"

echo "[verify-m18] 6. Verifying CloudFront OAC bucket policy enforcement..."
CF_BUCKET="m18-cf-oac-bucket"
aws s3api create-bucket --bucket "$CF_BUCKET" --region "$REGION" >/dev/null
printf 'hello-m18-cf-oac' > "$TMP_DIR/index.html"
aws s3api put-object --bucket "$CF_BUCKET" --key index.html --body "$TMP_DIR/index.html" --content-type text/plain >/dev/null

OAC_ID=$(aws cloudfront create-origin-access-control \
  --origin-access-control-config Name=m18-oac,OriginAccessControlOriginType=s3,SigningBehavior=always,SigningProtocol=sigv4 \
  --query 'OriginAccessControl.Id' --output text)

cat > "$TMP_DIR/cf-dist.json" <<EOF
{
  "CallerReference": "m18-cf-$(date +%s)",
  "Comment": "m18 OAC verification",
  "Enabled": true,
  "DefaultRootObject": "index.html",
  "Origins": {
    "Quantity": 1,
    "Items": [
      {
        "Id": "oac-s3-origin",
        "DomainName": "${CF_BUCKET}.s3.${REGION}.amazonaws.com",
        "OriginAccessControlId": "${OAC_ID}",
        "S3OriginConfig": {"OriginAccessIdentity": ""}
      }
    ]
  },
  "DefaultCacheBehavior": {
    "TargetOriginId": "oac-s3-origin",
    "ViewerProtocolPolicy": "allow-all",
    "TrustedSigners": {"Enabled": false, "Quantity": 0},
    "TrustedKeyGroups": {"Enabled": false, "Quantity": 0},
    "ForwardedValues": {
      "QueryString": false,
      "Cookies": {"Forward": "none"}
    },
    "MinTTL": 0
  }
}
EOF
CF_JSON=$(aws cloudfront create-distribution --distribution-config "file://$TMP_DIR/cf-dist.json" --output json)
DIST_ID=$(json_field Distribution Id <<<"$CF_JSON")
DIST_ARN=$(json_field Distribution ARN <<<"$CF_JSON")
DIST_HOST="$(echo "$DIST_ID" | tr '[:upper:]' '[:lower:]').cf.ingress.localhost:8080"

CF_DENY_CODE=$(curl -sS -H "Host: $DIST_HOST" -o /dev/null -w '%{http_code}' "$PORTAL/")
if [ "$CF_DENY_CODE" != "403" ]; then
  echo "FAIL: CloudFront OAC without bucket policy expected 403, got $CF_DENY_CODE" >&2
  exit 1
fi
echo "  [OK] CloudFront OAC denied without bucket policy (403)"

cat > "$TMP_DIR/cf-bucket-policy.json" <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "AllowCloudFrontOAC",
      "Effect": "Allow",
      "Principal": {"Service": "cloudfront.amazonaws.com"},
      "Action": "s3:GetObject",
      "Resource": "arn:aws:s3:::${CF_BUCKET}/*",
      "Condition": {
        "StringEquals": {
          "AWS:SourceArn": "${DIST_ARN}"
        }
      }
    }
  ]
}
EOF
aws s3api put-bucket-policy --bucket "$CF_BUCKET" --policy "file://$TMP_DIR/cf-bucket-policy.json" >/dev/null

CF_ALLOW_BODY="$TMP_DIR/cf-allow.body"
CF_ALLOW_CODE="000"
for _ in $(seq 1 10); do
  CF_ALLOW_CODE=$(curl -sS -H "Host: $DIST_HOST" -o "$CF_ALLOW_BODY" -w '%{http_code}' "$PORTAL/")
  if [ "$CF_ALLOW_CODE" = "200" ]; then
    break
  fi
  sleep 1
done
if [ "$CF_ALLOW_CODE" != "200" ] || [ "$(cat "$CF_ALLOW_BODY")" != "hello-m18-cf-oac" ]; then
  echo "FAIL: CloudFront OAC with bucket policy expected 200 'hello-m18-cf-oac', got $CF_ALLOW_CODE: $(cat "$CF_ALLOW_BODY")" >&2
  exit 1
fi
echo "  [OK] CloudFront OAC allowed with AWS:SourceArn bucket policy (200)"

echo "[verify-m18] 7. Verifying CloudTrail S3 gzip delivery & LookupEvents Resources..."
CT_BUCKET="m18-ct-logs"
CT_TRAIL="m18-trail"
CT_TRAIL_ARN="arn:aws:cloudtrail:${REGION}:${ACCOUNT_ID}:trail/${CT_TRAIL}"
aws s3api create-bucket --bucket "$CT_BUCKET" --region "$REGION" >/dev/null

cat > "$TMP_DIR/ct-bucket-policy.json" <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Sid": "AWSCloudTrailAclCheck",
      "Effect": "Allow",
      "Principal": {"Service": "cloudtrail.amazonaws.com"},
      "Action": "s3:GetBucketAcl",
      "Resource": "arn:aws:s3:::${CT_BUCKET}"
    },
    {
      "Sid": "AWSCloudTrailWrite",
      "Effect": "Allow",
      "Principal": {"Service": "cloudtrail.amazonaws.com"},
      "Action": "s3:PutObject",
      "Resource": "arn:aws:s3:::${CT_BUCKET}/AWSLogs/${ACCOUNT_ID}/*",
      "Condition": {
        "StringEquals": {
          "s3:x-amz-acl": "bucket-owner-full-control",
          "aws:SourceArn": "${CT_TRAIL_ARN}"
        }
      }
    }
  ]
}
EOF
aws s3api put-bucket-policy --bucket "$CT_BUCKET" --policy "file://$TMP_DIR/ct-bucket-policy.json" >/dev/null
aws cloudtrail create-trail --region "$REGION" \
  --name "$CT_TRAIL" \
  --s3-bucket-name "$CT_BUCKET" \
  --is-multi-region-trail \
  --include-global-service-events >/dev/null
aws cloudtrail start-logging --region "$REGION" --name "$CT_TRAIL" >/dev/null

# Trigger API events that must be captured in both S3 delivery and lookup-events
printf 'ct-trigger' > "$TMP_DIR/ct-trigger.txt"
aws s3api put-object --bucket "$CF_BUCKET" --key ct-trigger.txt --body "$TMP_DIR/ct-trigger.txt" >/dev/null
aws ec2 create-vpc --region "$REGION" --cidr-block 10.181.0.0/16 >/dev/null

CT_KEY=""
CT_PREFIX="AWSLogs/${ACCOUNT_ID}/CloudTrail/"
for _ in $(seq 1 20); do
  LIST_JSON=$(aws s3api list-objects-v2 --bucket "$CT_BUCKET" --prefix "$CT_PREFIX" --output json 2>/dev/null || echo "{}")
  CT_KEY=$(python3 -c '
import json, sys
objs = json.load(sys.stdin).get("Contents", [])
for o in objs:
    k = o.get("Key", "")
    if k.endswith(".json.gz"):
        print(k)
        break
' <<<"$LIST_JSON")
  if [ -n "$CT_KEY" ]; then
    break
  fi
  sleep 1
done
if [ -z "$CT_KEY" ]; then
  echo "FAIL: no CloudTrail .json.gz log delivered under s3://${CT_BUCKET}/${CT_PREFIX} within 20s" >&2
  exit 1
fi
aws s3api get-object --bucket "$CT_BUCKET" --key "$CT_KEY" "$TMP_DIR/ct-log.json.gz" >/dev/null
python3 - "$TMP_DIR/ct-log.json.gz" "$CT_KEY" <<'PY'
import gzip, json, sys
path, key = sys.argv[1:3]
with gzip.open(path, "rt", encoding="utf-8") as f:
    doc = json.load(f)
recs = doc.get("Records")
assert isinstance(recs, list) and len(recs) > 0, f"expected non-empty Records in {key}, got {doc}"
print(f"  [OK] CloudTrail delivered valid gzip JSON {key} ({len(recs)} records)")
PY

LOOKUP_JSON=$(aws cloudtrail lookup-events --region "$REGION" --max-results 50 --output json)
python3 - "$LOOKUP_JSON" <<'PY'
import json, sys
events = json.loads(sys.argv[1]).get("Events", [])
assert len(events) > 0, "lookup-events returned 0 events"
with_res = [e for e in events if e.get("Resources")]
assert len(with_res) > 0, f"expected at least one event with non-empty Resources out of {len(events)} events"
sample = with_res[0]
print(f"  [OK] CloudTrail lookup-events returned {len(events)} events ({len(with_res)} with Resources; sample={sample.get('EventName')} -> {sample['Resources'][0]})")
PY

echo "[verify-m18] 8. Verifying Lambda warm Python worker, Layer /opt/python, S3Bucket code, and concurrency 429..."
python3 - "$TMP_DIR" <<'PY'
import os, sys, zipfile
tmp = sys.argv[1]

with zipfile.ZipFile(os.path.join(tmp, "layer.zip"), "w") as zf:
    zf.writestr("python/m18_helper.py", "def greet(name):\n    return f'layer:{name}'\n")

handler_code = """import boto3
import m18_helper

COUNTER = 0

def handler(event, context):
    global COUNTER
    COUNTER += 1
    return {
        "count": COUNTER,
        "helper": m18_helper.greet("ok"),
        "boto3": boto3.__version__,
    }
"""
with zipfile.ZipFile(os.path.join(tmp, "fn.zip"), "w") as zf:
    zf.writestr("index.py", handler_code)
PY

LAYER_ARN=$(aws lambda publish-layer-version --region "$REGION" \
  --layer-name m18-helper-layer \
  --zip-file "fileb://$TMP_DIR/layer.zip" \
  --compatible-runtimes python3.12 \
  --query 'LayerVersionArn' --output text)

aws s3api put-object --bucket "$CF_BUCKET" --key lambda/m18-fn.zip --body "$TMP_DIR/fn.zip" >/dev/null

TRUST_DOC='{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}'
LAMBDA_ROLE_ARN=$(aws iam create-role --role-name m18-lambda-role --assume-role-policy-document "$TRUST_DOC" --query 'Role.Arn' --output text)

aws lambda create-function --region "$REGION" \
  --function-name m18-fn \
  --runtime python3.12 \
  --role "$LAMBDA_ROLE_ARN" \
  --handler index.handler \
  --code "S3Bucket=${CF_BUCKET},S3Key=lambda/m18-fn.zip" \
  --layers "$LAYER_ARN" >/dev/null

aws lambda invoke --region "$REGION" --function-name m18-fn --payload '{}' --cli-binary-format raw-in-base64-out "$TMP_DIR/inv1.json" >/dev/null
aws lambda invoke --region "$REGION" --function-name m18-fn --payload '{}' --cli-binary-format raw-in-base64-out "$TMP_DIR/inv2.json" >/dev/null

python3 - "$TMP_DIR/inv1.json" "$TMP_DIR/inv2.json" <<'PY'
import json, sys
r1 = json.load(open(sys.argv[1]))
r2 = json.load(open(sys.argv[2]))
assert r1.get("count") == 1, f"expected invoke #1 count=1, got {r1}"
assert r2.get("count") == 2, f"expected invoke #2 warm count=2, got {r2}"
assert r1.get("helper") == "layer:ok" and r2.get("helper") == "layer:ok", f"expected /opt/python helper output, got {r1} / {r2}"
assert r1.get("boto3"), f"expected boto3 version in invoke #1, got {r1}"
print(f"  [OK] Lambda warm worker verified (count {r1['count']} -> {r2['count']}, helper={r2['helper']}, boto3={r1['boto3']})")
PY

aws lambda put-function-concurrency --region "$REGION" \
  --function-name m18-fn \
  --reserved-concurrent-executions 0 >/dev/null

set +e
THROTTLE_ERR=$(aws lambda invoke --region "$REGION" --function-name m18-fn --payload '{}' --cli-binary-format raw-in-base64-out "$TMP_DIR/inv3.json" 2>&1)
THROTTLE_RC=$?
set -e
if [ "$THROTTLE_RC" -eq 0 ]; then
  echo "FAIL: expected invoke with reserved-concurrent-executions=0 to fail with 429/TooManyRequestsException, got rc=0 body=$(cat "$TMP_DIR/inv3.json" 2>/dev/null || true)" >&2
  exit 1
fi
if ! echo "$THROTTLE_ERR" | grep -qE "TooManyRequestsException|429"; then
  echo "FAIL: expected TooManyRequestsException or 429 on concurrency=0 invoke, got: $THROTTLE_ERR" >&2
  exit 1
fi
echo "  [OK] Lambda concurrency=0 throttled with TooManyRequestsException/429"

echo "[verify-m18] 9. Verifying EC2 persistent stop/start, CreateImage, EBS snapshot restore, and EFS volume..."
docker exec "$EC2_CTR" sh -c 'printf m18-persist-ok > /var/lib/arena/m18-marker'
aws ec2 stop-instances --region "$REGION" --instance-ids "$INST_ID" >/dev/null
wait_for_instance_state "$INST_ID" "stopped" 30
aws ec2 start-instances --region "$REGION" --instance-ids "$INST_ID" >/dev/null
wait_for_instance_state "$INST_ID" "running" 30
wait_for_container_running "$EC2_CTR" 30

MARKER_VAL=$(docker exec "$EC2_CTR" cat /var/lib/arena/m18-marker)
if [ "$MARKER_VAL" != "m18-persist-ok" ]; then
  echo "FAIL: EC2 marker file did not persist across stop/start (got='$MARKER_VAL')" >&2
  exit 1
fi
echo "  [OK] EC2 stop/start preserved rootfs marker file ($MARKER_VAL)"

# EBS volume -> snapshot -> restore volume
VOL_SRC=$(aws ec2 create-volume --region "$REGION" --availability-zone "${REGION}a" --size 5 --query 'VolumeId' --output text)
SNAP_ID=$(aws ec2 create-snapshot --region "$REGION" --volume-id "$VOL_SRC" --description "m18-snap" --query 'SnapshotId' --output text)
VOL_RESTORED=$(aws ec2 create-volume --region "$REGION" --availability-zone "${REGION}a" --snapshot-id "$SNAP_ID" --query 'VolumeId' --output text)
VOL_STATE=""
for _ in $(seq 1 15); do
  VOL_STATE=$(aws ec2 describe-volumes --region "$REGION" --volume-ids "$VOL_RESTORED" --query 'Volumes[0].State' --output text 2>/dev/null || echo "")
  if [ "$VOL_STATE" = "available" ]; then
    break
  fi
  sleep 1
done
if [ "$VOL_STATE" != "available" ]; then
  echo "FAIL: restored EBS volume $VOL_RESTORED did not become available (last='$VOL_STATE')" >&2
  exit 1
fi
echo "  [OK] EBS snapshot restore verified ($VOL_SRC -> $SNAP_ID -> $VOL_RESTORED, state=$VOL_STATE)"

# CreateImage -> DescribeImages --owners self + labeled Docker image exists
AMI_ID=$(aws ec2 create-image --region "$REGION" --instance-id "$INST_ID" --name m18-custom-ami --query 'ImageId' --output text)
MY_IMAGES=$(aws ec2 describe-images --region "$REGION" --owners self --output json)
python3 - "$AMI_ID" "$MY_IMAGES" <<'PY'
import json, sys
ami_id, raw = sys.argv[1:3]
imgs = json.loads(raw).get("Images", [])
ids = {i.get("ImageId") for i in imgs}
assert ami_id in ids, f"expected custom AMI {ami_id} in describe-images --owners self: {ids}"
print(f"  [OK] create-image listed in describe-images --owners self ({ami_id})")
PY
AMI_IMG_COUNT=$(docker images -q --filter "label=aws-arena.session=${SID}" | sort -u | wc -l | tr -d ' ')
if [ "$AMI_IMG_COUNT" -lt 1 ]; then
  echo "FAIL: expected committed AMI image labeled aws-arena.session=${SID} to exist before teardown" >&2
  exit 1
fi
echo "  [OK] Committed AMI Docker image present with session label (count=$AMI_IMG_COUNT)"

# EFS file system + mount target Docker volume lifecycle
FS_ID=$(aws efs create-file-system --region "$REGION" --creation-token "m18-efs-$(date +%s)" --query 'FileSystemId' --output text)
MT_ID=$(aws efs create-mount-target --region "$REGION" --file-system-id "$FS_ID" --subnet-id "$SUB_ID" --security-groups "$SG_ID" --query 'MountTargetId' --output text)
EFS_VOL="aws-arena-efs-${SID}-${FS_ID}"
if ! docker volume inspect "$EFS_VOL" >/dev/null 2>&1; then
  echo "FAIL: expected EFS Docker volume $EFS_VOL to exist after create-mount-target" >&2
  exit 1
fi
aws efs delete-mount-target --region "$REGION" --mount-target-id "$MT_ID" >/dev/null
aws efs delete-file-system --region "$REGION" --file-system-id "$FS_ID" >/dev/null
echo "  [OK] EFS file system & mount target volume lifecycle verified ($FS_ID / $MT_ID / $EFS_VOL)"

echo "[verify-m18] 10. Stopping session and asserting zero resource leaks (including committed AMI images)..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-verify-m18"
echo "[verify-m18] ALL MILESTONE 18 CHECKS PASSED!"
