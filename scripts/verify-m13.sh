#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"
TMP_DIR="$(mktemp -d)"
umask 077

cleanup() {
  rm -rf "$TMP_DIR" >/dev/null 2>&1 || true
  curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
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

echo "[verify-m13] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes
for i in $(seq 1 30); do
  curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1 && break
  sleep 1
done
curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null

curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1","us-west-2"]}' \
  "$PORTAL/api/arena/sessions")
SID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["session"]["id"])' <<<"$START_JSON")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
while IFS= read -r kv; do
  case "$kv" in AWS_*=*) export "${kv%%=*}=${kv#*=}" ;; esac
done < <(python3 -c 'import shlex,sys; [print(t) for t in shlex.split(sys.stdin.read()) if t.startswith("AWS_") and "=" in t]' <<<"$CLI_ENV")
CONSOLE="http://${SID}.console.localhost:8080"
RESOLVE_ARGS=(--resolve "${SID}.console.localhost:8080:127.0.0.1")
echo "[verify-m13] Active session: $SID"

# --- 1. Route 53 + REAL VPC DNS Resolution ---
echo "[verify-m13] Testing Route 53 + real VPC dnsmasq resolution..."
VPC0=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.70.0.0/16 --query 'Vpc.VpcId' --output text)
SUB0=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC0" --cidr-block 10.70.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
SUB0B=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC0" --cidr-block 10.70.2.0/24 --availability-zone us-east-1b --query 'Subnet.SubnetId' --output text)
SG0=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m13-dns-sg --description "m13 dns" --vpc-id "$VPC0" --query 'GroupId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 authorize-security-group-ingress --group-id "$SG0" --protocol -1 --cidr 0.0.0.0/0 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 authorize-security-group-egress --group-id "$SG0" --protocol -1 --cidr 0.0.0.0/0 >/dev/null || true

PRIV_ZONE_ID=$(aws --endpoint-url "$GW" route53 create-hosted-zone \
  --name arena.internal \
  --caller-reference "m13-priv-$(date +%s)" \
  --vpc "VPCRegion=us-east-1,VPCId=$VPC0" \
  --hosted-zone-config "Comment=private-m13,PrivateZone=true" \
  --query 'HostedZone.Id' --output text | sed 's|^/hostedzone/||')

PUB_ZONE_ID=$(aws --endpoint-url "$GW" route53 create-hosted-zone \
  --name arena.example.com \
  --caller-reference "m13-pub-$(date +%s)" \
  --hosted-zone-config "Comment=public-m13,PrivateZone=false" \
  --query 'HostedZone.Id' --output text | sed 's|^/hostedzone/||')

aws --endpoint-url "$GW" route53 change-resource-record-sets \
  --hosted-zone-id "$PRIV_ZONE_ID" \
  --change-batch '{"Changes":[{"Action":"UPSERT","ResourceRecordSet":{"Name":"api.arena.internal.","Type":"A","TTL":60,"ResourceRecords":[{"Value":"10.70.1.55"}]}}]}' >/dev/null

HC_ID=$(aws --endpoint-url "$GW" route53 create-health-check \
  --caller-reference "m13-hc-$(date +%s)" \
  --health-check-config '{"IPAddress":"10.70.1.55","Port":80,"Type":"HTTP","ResourcePath":"/health","RequestInterval":30,"FailureThreshold":3}' \
  --query 'HealthCheck.Id' --output text)

DNS_EC2=$(aws --endpoint-url "$GW" --region us-east-1 ec2 run-instances \
  --image-id ami-arena-al2023 --instance-type t3.micro --subnet-id "$SUB0" --security-group-ids "$SG0" \
  --query 'Instances[0].InstanceId' --output text)

DNS_CTR="aws-arena-ec2-${SID}-${DNS_EC2}"
DNS_OK=0
for i in $(seq 1 25); do
  if docker exec "$DNS_CTR" python3 -c 'import socket,sys; ip=socket.gethostbyname("api.arena.internal"); print(ip); sys.exit(0 if ip=="10.70.1.55" else 1)' >/dev/null 2>&1; then
    DNS_OK=1
    break
  fi
  sleep 1
done
if [ "$DNS_OK" != "1" ]; then
  echo "FAIL: EC2 container $DNS_CTR failed to resolve api.arena.internal -> 10.70.1.55" >&2
  docker exec "aws-arena-router-${SID}-${VPC0}" cat /etc/dnsmasq.d/arena-route53.conf 2>&1 || true
  docker exec "$DNS_CTR" cat /etc/resolv.conf 2>&1 || true
  exit 1
fi

curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/route53/overview" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "route53 errors: %r" % (d.get("errors"),)
assert any(z["id"] == "'"$PRIV_ZONE_ID"'" and z["privateZone"] is True for z in d["hosted_zones"]), "missing private zone"
assert any(z["id"] == "'"$PUB_ZONE_ID"'" and z["privateZone"] is False for z in d["hosted_zones"]), "missing public zone"
assert any(h["id"] == "'"$HC_ID"'" for h in d["health_checks"]), "missing health check"
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/route53/records?zoneId=${PRIV_ZONE_ID}" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "route53 records errors: %r" % (d.get("errors"),)
assert any(v["vpcId"] == "'"$VPC0"'" for v in d["vpcs"]), "missing vpc assoc"
assert any(r["name"] == "api.arena.internal." and "10.70.1.55" in r.get("values", []) for r in d["records"]), "missing A record"
'
echo "  [OK] Route 53 private DNS resolved api.arena.internal -> 10.70.1.55 inside real EC2"

# --- 2. ACM 1-Click Route 53 DNS Validation ---
echo "[verify-m13] Testing ACM 1-click Route 53 validation..."
CERT_ARN=$(aws --endpoint-url "$GW" --region us-east-1 acm request-certificate \
  --domain-name app.arena.example.com --validation-method DNS \
  --query 'CertificateArn' --output text)
INIT_STATUS=$(aws --endpoint-url "$GW" --region us-east-1 acm describe-certificate --certificate-arn "$CERT_ARN" --query 'Certificate.Status' --output text)
if [ "$INIT_STATUS" != "PENDING_VALIDATION" ]; then
  echo "FAIL: expected PENDING_VALIDATION before validation, got $INIT_STATUS" >&2
  exit 1
fi
curl -fsS "${RESOLVE_ARGS[@]}" -X POST -H 'Content-Type: application/json' \
  -d "{\"certificateArn\":\"$CERT_ARN\",\"hostedZoneId\":\"$PUB_ZONE_ID\",\"region\":\"us-east-1\"}" \
  "$CONSOLE/api/console/acm/validate-route53" | python3 -c '
import json, sys
d = json.load(sys.stdin)
c = d.get("Certificate", {})
assert c.get("Status") == "ISSUED", "expected ISSUED after 1-click, got %r" % (c,)
assert all(o.get("ValidationStatus") == "SUCCESS" for o in c.get("DomainValidationOptions", [])), "expected SUCCESS validation status"
'
aws --endpoint-url "$GW" --region us-east-1 acm describe-certificate --certificate-arn "$CERT_ARN" --query 'Certificate.Status' --output text | grep -qx "ISSUED"
aws --endpoint-url "$GW" --region us-east-1 acm list-certificates | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert any(c.get("CertificateArn") == "'"$CERT_ARN"'" and c.get("Status") == "ISSUED" for c in d.get("CertificateSummaryList", [])), "list-certificates missing ISSUED"
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/acm/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "acm overview errors: %r" % (d.get("errors"),)
assert any(c.get("CertificateArn") == "'"$CERT_ARN"'" and c.get("Status") == "ISSUED" for c in d.get("certificates", [])), "acm overview missing ISSUED"
'
echo "  [OK] ACM 1-click Route 53 validation flipped cert to ISSUED"

# --- 3. WAFv2 + ALB Association Overlay ---
echo "[verify-m13] Testing WAFv2 + ALB association overlay..."
IPSET_JSON=$(aws --endpoint-url "$GW" --region us-east-1 wafv2 create-ip-set \
  --name m13-ips --scope REGIONAL --ip-address-version IPV4 --addresses 203.0.113.0/24)
IPSET_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Summary"]["Id"])' <<<"$IPSET_JSON")

ACL_JSON=$(aws --endpoint-url "$GW" --region us-east-1 wafv2 create-web-acl \
  --name m13-acl --scope REGIONAL --default-action Allow={} \
  --visibility-config SampledRequestsEnabled=true,CloudWatchMetricsEnabled=true,MetricName=m13acl)
ACL_ARN=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Summary"]["ARN"])' <<<"$ACL_JSON")

ALB_ARN=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 create-load-balancer \
  --name m13-alb --type application --scheme internet-facing \
  --subnets "$SUB0" "$SUB0B" --security-groups "$SG0" \
  --query 'LoadBalancers[0].LoadBalancerArn' --output text)

aws --endpoint-url "$GW" --region us-east-1 wafv2 associate-web-acl --web-acl-arn "$ACL_ARN" --resource-arn "$ALB_ARN" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 wafv2 list-resources-for-web-acl --web-acl-arn "$ACL_ARN" | grep -q "$ALB_ARN"
aws --endpoint-url "$GW" --region us-east-1 wafv2 get-web-acl-for-resource --resource-arn "$ALB_ARN" | grep -q "$ACL_ARN"
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/wafv2/overview?scope=REGIONAL&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "wafv2 overview errors: %r" % (d.get("errors"),)
assert any(w.get("summary", {}).get("ARN") == "'"$ACL_ARN"'" and "'"$ALB_ARN"'" in w.get("resourceArns", []) for w in d.get("web_acls", [])), "missing ALB assoc in overview"
assert any(s.get("Id") == "'"$IPSET_ID"'" for s in d.get("ip_sets", [])), "missing IPSet in overview"
'
echo "  [OK] WAFv2 WebACL, IPSet & ALB association verified"

# --- 4. EC2 Launch Template + Auto Scaling ---
echo "[verify-m13] Testing EC2 Launch Template + Auto Scaling..."
LT_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-launch-template \
  --launch-template-name m13-lt \
  --launch-template-data "{\"ImageId\":\"ami-arena-al2023\",\"InstanceType\":\"t3.micro\",\"SecurityGroupIds\":[\"$SG0\"]}" \
  --query 'LaunchTemplate.LaunchTemplateId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 describe-launch-template-versions --launch-template-id "$LT_ID" --versions '$Latest' \
  --query 'LaunchTemplateVersions[0].LaunchTemplateData.SecurityGroupIds' --output text | grep -q "$SG0"

TG_ARN=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 create-target-group \
  --name m13-inst-tg --protocol HTTP --port 80 --vpc-id "$VPC0" --target-type instance \
  --query 'TargetGroups[0].TargetGroupArn' --output text)

aws --endpoint-url "$GW" --region us-east-1 autoscaling create-auto-scaling-group \
  --auto-scaling-group-name m13-asg \
  --launch-template "LaunchTemplateId=$LT_ID,Version=\$Latest" \
  --min-size 1 --max-size 3 --desired-capacity 1 \
  --target-group-arns "$TG_ARN" \
  --vpc-zone-identifier "$SUB0" >/dev/null

ASG_INST_1=""
for i in $(seq 1 20); do
  ASG_INST_1=$(aws --endpoint-url "$GW" --region us-east-1 autoscaling describe-auto-scaling-groups \
    --auto-scaling-group-names m13-asg --query 'AutoScalingGroups[0].Instances[0].InstanceId' --output text)
  if [ -n "$ASG_INST_1" ] && [ "$ASG_INST_1" != "None" ] && docker ps --filter "name=^/aws-arena-ec2-${SID}-${ASG_INST_1}$" --format '{{.Names}}' | grep -q .; then
    break
  fi
  sleep 1
done
docker ps --filter "name=^/aws-arena-ec2-${SID}-${ASG_INST_1}$" --format '{{.Names}}' | grep -q .

aws --endpoint-url "$GW" --region us-east-1 autoscaling put-scaling-policy \
  --auto-scaling-group-name m13-asg --policy-name scale-up-1 \
  --policy-type SimpleScaling --adjustment-type ChangeInCapacity --scaling-adjustment 1 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 autoscaling execute-policy \
  --auto-scaling-group-name m13-asg --policy-name scale-up-1 >/dev/null

for i in $(seq 1 20); do
  CNT=$(aws --endpoint-url "$GW" --region us-east-1 autoscaling describe-auto-scaling-groups \
    --auto-scaling-group-names m13-asg --query 'length(AutoScalingGroups[0].Instances)' --output text)
  [ "$CNT" = "2" ] && break
  sleep 1
done
[ "$CNT" = "2" ] || { echo "FAIL: expected 2 ASG instances after ExecutePolicy, got $CNT" >&2; exit 1; }
TG_CNT=$(aws --endpoint-url "$GW" --region us-east-1 elbv2 describe-target-health --target-group-arn "$TG_ARN" --query 'length(TargetHealthDescriptions)' --output text)
[ "$TG_CNT" = "2" ] || { echo "FAIL: expected 2 instance targets registered in TG, got $TG_CNT" >&2; exit 1; }

curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/autoscaling/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "asg overview errors: %r" % (d.get("errors"),)
g = next((x for x in d["groups"] if x["name"] == "m13-asg"), None)
assert g is not None and len(g["instances"]) == 2, "expected 2 instances in overview: %r" % (g,)
assert all("instanceId" in i and "lifecycleState" in i for i in g["instances"]), "expected camelCase instance keys"
assert any(p["policyName"] == "scale-up-1" for p in d["policies"]), "missing scaling policy"
assert len(d["activities"]) >= 2, "expected >=2 scaling activities"
'

aws --endpoint-url "$GW" --region us-east-1 autoscaling delete-auto-scaling-group \
  --auto-scaling-group-name m13-asg --force-delete >/dev/null
sleep 2
RUNNING_AFTER=$(aws --endpoint-url "$GW" --region us-east-1 ec2 describe-instances \
  --query "length(Reservations[].Instances[?Tags[?Key=='aws:autoscaling:groupName' && Value=='m13-asg'] && State.Name=='running'][])" --output text)
[ "$RUNNING_AFTER" = "0" ] || { echo "FAIL: expected 0 running ASG instances after force-delete, got $RUNNING_AFTER" >&2; exit 1; }
echo "  [OK] Launch Template + Auto Scaling real Docker scale-out & cleanup verified"

# --- 5. Transit Gateway REAL Multi-VPC L3 Routing + Blackhole ---
echo "[verify-m13] Testing Transit Gateway real multi-VPC L3 routing + blackhole..."
VPC_A=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.71.0.0/16 --query 'Vpc.VpcId' --output text)
SUB_A=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC_A" --cidr-block 10.71.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
SG_A=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m13-tgw-a --description "tgw a" --vpc-id "$VPC_A" --query 'GroupId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 authorize-security-group-ingress --group-id "$SG_A" --protocol -1 --cidr 0.0.0.0/0 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 authorize-security-group-egress --group-id "$SG_A" --protocol -1 --cidr 0.0.0.0/0 >/dev/null || true

VPC_B=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.72.0.0/16 --query 'Vpc.VpcId' --output text)
SUB_B=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC_B" --cidr-block 10.72.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
SG_B=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m13-tgw-b --description "tgw b" --vpc-id "$VPC_B" --query 'GroupId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 authorize-security-group-ingress --group-id "$SG_B" --protocol -1 --cidr 0.0.0.0/0 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 authorize-security-group-egress --group-id "$SG_B" --protocol -1 --cidr 0.0.0.0/0 >/dev/null || true

EC2_A=$(aws --endpoint-url "$GW" --region us-east-1 ec2 run-instances --image-id ami-arena-al2023 --instance-type t3.micro --subnet-id "$SUB_A" --security-group-ids "$SG_A" --query 'Instances[0].InstanceId' --output text)
EC2_B_JSON=$(aws --endpoint-url "$GW" --region us-east-1 ec2 run-instances --image-id ami-arena-al2023 --instance-type t3.micro --subnet-id "$SUB_B" --security-group-ids "$SG_B")
EC2_B=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Instances"][0]["InstanceId"])' <<<"$EC2_B_JSON")
EC2_B_IP=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Instances"][0]["PrivateIpAddress"])' <<<"$EC2_B_JSON")

CTR_A="aws-arena-ec2-${SID}-${EC2_A}"
CTR_B="aws-arena-ec2-${SID}-${EC2_B}"
for i in $(seq 1 20); do
  if docker ps --filter "name=^/${CTR_A}$" --format '{{.Names}}' | grep -q . && \
     docker ps --filter "name=^/${CTR_B}$" --format '{{.Names}}' | grep -q .; then
    break
  fi
  sleep 1
done
docker exec -d "$CTR_B" python3 -m http.server 8080

TGW_JSON=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-transit-gateway --description m13-hub)
TGW_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["TransitGateway"]["TransitGatewayId"])' <<<"$TGW_JSON")
TGW_RTB_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["TransitGateway"]["Options"]["AssociationDefaultRouteTableId"])' <<<"$TGW_JSON")

aws --endpoint-url "$GW" --region us-east-1 ec2 create-transit-gateway-vpc-attachment --transit-gateway-id "$TGW_ID" --vpc-id "$VPC_A" --subnet-ids "$SUB_A" | grep -q "$SUB_A"
aws --endpoint-url "$GW" --region us-east-1 ec2 create-transit-gateway-vpc-attachment --transit-gateway-id "$TGW_ID" --vpc-id "$VPC_B" --subnet-ids "$SUB_B" | grep -q "$SUB_B"

RTB_A=$(aws --endpoint-url "$GW" --region us-east-1 ec2 describe-route-tables --filters "Name=vpc-id,Values=$VPC_A" --query 'RouteTables[0].RouteTableId' --output text)
RTB_B=$(aws --endpoint-url "$GW" --region us-east-1 ec2 describe-route-tables --filters "Name=vpc-id,Values=$VPC_B" --query 'RouteTables[0].RouteTableId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 create-route --route-table-id "$RTB_A" --destination-cidr-block 10.72.0.0/16 --transit-gateway-id "$TGW_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 create-route --route-table-id "$RTB_B" --destination-cidr-block 10.71.0.0/16 --transit-gateway-id "$TGW_ID" >/dev/null

TGW_OK=0
for i in $(seq 1 20); do
  if docker exec "$CTR_A" python3 -c "import urllib.request; r=urllib.request.urlopen('http://${EC2_B_IP}:8080', timeout=2); assert r.status==200" >/dev/null 2>&1; then
    TGW_OK=1
    break
  fi
  sleep 1
done
if [ "$TGW_OK" != "1" ]; then
  echo "FAIL: cross-VPC HTTP through Transit Gateway failed (${EC2_A} -> ${EC2_B_IP}:8080)" >&2
  docker exec "$CTR_A" ip route 2>&1 || true
  docker exec "aws-arena-router-${SID}-${VPC_A}" ip route 2>&1 || true
  docker exec "aws-arena-router-${SID}-${VPC_B}" ip route 2>&1 || true
  exit 1
fi
echo "  [OK] Cross-VPC HTTP succeeded through Transit Gateway (${EC2_A} -> ${EC2_B_IP}:8080)"

aws --endpoint-url "$GW" --region us-east-1 ec2 create-transit-gateway-route \
  --transit-gateway-route-table-id "$TGW_RTB_ID" \
  --destination-cidr-block 10.72.0.0/16 --blackhole >/dev/null

BH_OK=0
for i in $(seq 1 15); do
  if ! docker exec "$CTR_A" python3 -c "import urllib.request; urllib.request.urlopen('http://${EC2_B_IP}:8080', timeout=2)" >/dev/null 2>&1; then
    BH_OK=1
    break
  fi
  sleep 1
done
if [ "$BH_OK" != "1" ]; then
  echo "FAIL: traffic still passed after adding blackhole route for 10.72.0.0/16" >&2
  docker exec "aws-arena-router-${SID}-${VPC_A}" ip route 2>&1 || true
  exit 1
fi

curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/tgw/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "tgw overview errors: %r" % (d.get("errors"),)
rtb = next((r for r in d["route_tables"] if r["id"] == "'"$TGW_RTB_ID"'"), None)
assert rtb is not None, "missing TGW RTB"
assert any(x["cidr"] == "10.72.0.0/16" and x["state"] == "blackhole" for x in rtb["routes"]), "missing blackhole route in overview: %r" % (rtb,)
'
echo "  [OK] Transit Gateway blackhole dropped cross-VPC traffic & overview verified"

# --- 6. Cleanup & Zero-Leak Check ---
curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
sleep 1
assert_zero_leaks "final"
echo "[verify-m13] ALL CHECKS PASSED"
