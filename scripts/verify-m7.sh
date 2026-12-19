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

echo "[verify-m7] Building and starting aws-arena-core..."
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
echo "[verify-m7] Starting Free Sandbox session..."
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
echo "[verify-m7] Active session: $SID"

# --- 1. EC2 KeyPairs, AZs, VPC, Subnet, IGW, RTB, VPCE, FlowLogs, Instance, AMI, Tags ---
echo "[verify-m7] Testing EC2 AZs & KeyPairs..."
AZS=$(aws --endpoint-url "$GW" --region us-east-1 ec2 describe-availability-zones --query 'AvailabilityZones[].ZoneName' --output text)
echo "$AZS" | grep -q "us-east-1a" || { echo "FAIL: missing us-east-1a in AZs: $AZS" >&2; exit 1; }

aws --endpoint-url "$GW" --region us-east-1 ec2 create-key-pair --key-name m7-verify-key --key-type rsa --query 'KeyMaterial' --output text > "$TMP_DIR/kp.pem"
grep -q "PRIVATE KEY" "$TMP_DIR/kp.pem" || { echo "FAIL: missing PEM key material" >&2; exit 1; }
if aws --endpoint-url "$GW" --region us-east-1 ec2 create-key-pair --key-name m7-verify-key >/dev/null 2>&1; then
  echo "FAIL: duplicate key pair should fail" >&2; exit 1
fi
aws --endpoint-url "$GW" --region us-east-1 ec2 describe-key-pairs --key-names m7-verify-key --query 'KeyPairs[0].KeyName' --output text | grep -q "m7-verify-key"
echo "  [OK] EC2 AZs & KeyPairs"

echo "[verify-m7] Testing VPC, FlowLogs, VPCE, EIP, Instance, EBS..."
VPC_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.70.0.0/16 --query 'Vpc.VpcId' --output text)
SUB_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.70.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
IGW_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-internet-gateway --query 'InternetGateway.InternetGatewayId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 attach-internet-gateway --vpc-id "$VPC_ID" --internet-gateway-id "$IGW_ID" >/dev/null
RTB_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-route-table --vpc-id "$VPC_ID" --query 'RouteTable.RouteTableId' --output text)
SG_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --vpc-id "$VPC_ID" --group-name m7-sg --description m7 --query 'GroupId' --output text)
VPCE_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc-endpoint --vpc-id "$VPC_ID" --service-name com.amazonaws.us-east-1.s3 --vpc-endpoint-type Gateway --query 'VpcEndpoint.VpcEndpointId' --output text)

# ModifyVpcEndpoint Add/Remove RTB + ResetPolicy
aws --endpoint-url "$GW" --region us-east-1 ec2 modify-vpc-endpoint --vpc-endpoint-id "$VPCE_ID" --add-route-table-ids "$RTB_ID" --policy-document '{"Version":"2012-10-17","Statement":[]}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 modify-vpc-endpoint --vpc-endpoint-id "$VPCE_ID" --remove-route-table-ids "$RTB_ID" --reset-policy >/dev/null

# Flow Logs
FL_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-flow-logs --resource-type VPC --resource-ids "$VPC_ID" --traffic-type ALL --log-group-name /vpc/m7 --query 'FlowLogIds[0]' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 describe-flow-logs --flow-log-ids "$FL_ID" --query 'FlowLogs[0].FlowLogStatus' --output text | grep -q "ACTIVE"

# Tagging across igw-, vpce-, fl-
aws --endpoint-url "$GW" --region us-east-1 ec2 create-tags --resources "$IGW_ID" "$VPCE_ID" "$FL_ID" --tags Key=Suite,Value=M7 >/dev/null
TAGS_OUT=$(aws --endpoint-url "$GW" --region us-east-1 ec2 describe-tags --filters Name=key,Values=Suite --query 'Tags[].ResourceId' --output text)
echo "$TAGS_OUT" | grep -q "$IGW_ID" && echo "$TAGS_OUT" | grep -q "$VPCE_ID" && echo "$TAGS_OUT" | grep -q "$FL_ID" || { echo "FAIL: missing tags: $TAGS_OUT" >&2; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 ec2 delete-tags --resources "$IGW_ID" --tags Key=Suite >/dev/null

# RunInstances w/ KeyName, Reboot, ModifyInstanceAttribute, IAM Profile, CreateImage
INST_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 run-instances --image-id ami-arena-al2023 --instance-type t3.micro --subnet-id "$SUB_ID" --key-name m7-verify-key --query 'Instances[0].InstanceId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 reboot-instances --instance-ids "$INST_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 modify-instance-attribute --instance-id "$INST_ID" --groups "$SG_ID" >/dev/null
ASSOC_PROF=$(aws --endpoint-url "$GW" --region us-east-1 ec2 associate-iam-instance-profile --instance-id "$INST_ID" --iam-instance-profile Name=M7Prof --query 'IamInstanceProfileAssociation.AssociationId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 disassociate-iam-instance-profile --association-id "$ASSOC_PROF" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 stop-instances --instance-ids "$INST_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 modify-instance-attribute --instance-id "$INST_ID" --instance-type '{"Value":"t3.small"}' >/dev/null

AMI_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-image --instance-id "$INST_ID" --name m7-ami --query 'ImageId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 describe-images --image-ids "$AMI_ID" --query 'Images[0].ImageId' --output text | grep -q "$AMI_ID"
aws --endpoint-url "$GW" --region us-east-1 ec2 deregister-image --image-id "$AMI_ID" >/dev/null

# Elastic IP lifecycle
ALLOC_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 allocate-address --query 'AllocationId' --output text)
EIP_ASSOC=$(aws --endpoint-url "$GW" --region us-east-1 ec2 associate-address --allocation-id "$ALLOC_ID" --instance-id "$INST_ID" --query 'AssociationId' --output text)
aws --endpoint-url "$GW" --region us-east-1 ec2 describe-addresses --allocation-ids "$ALLOC_ID" --query 'Addresses[0].AssociationId' --output text | grep -q "$EIP_ASSOC"
if aws --endpoint-url "$GW" --region us-east-1 ec2 release-address --allocation-id "$ALLOC_ID" >/dev/null 2>&1; then
  echo "FAIL: releasing associated EIP should fail" >&2; exit 1
fi
aws --endpoint-url "$GW" --region us-east-1 ec2 disassociate-address --association-id "$EIP_ASSOC" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 release-address --allocation-id "$ALLOC_ID" >/dev/null

# EBS ModifyVolume & Cross-Region CopySnapshot
VOL_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-volume --availability-zone us-east-1a --size 10 --volume-type gp3 --query 'VolumeId' --output text)
if aws --endpoint-url "$GW" --region us-east-1 ec2 modify-volume --volume-id "$VOL_ID" --size 5 >/dev/null 2>&1; then
  echo "FAIL: shrinking EBS volume should fail" >&2; exit 1
fi
aws --endpoint-url "$GW" --region us-east-1 ec2 modify-volume --volume-id "$VOL_ID" --size 20 --iops 4000 --query 'VolumeModification.TargetSize' --output text | grep -q "20"
SNAP_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-snapshot --volume-id "$VOL_ID" --description m7-src --query 'SnapshotId' --output text)
SNAP_WEST=$(aws --endpoint-url "$GW" --region us-west-2 ec2 copy-snapshot --source-region us-east-1 --source-snapshot-id "$SNAP_ID" --description m7-copy --query 'SnapshotId' --output text)
aws --endpoint-url "$GW" --region us-west-2 ec2 describe-snapshots --snapshot-ids "$SNAP_WEST" --query 'Snapshots[0].SnapshotId' --output text | grep -q "$SNAP_WEST"

aws --endpoint-url "$GW" --region us-east-1 ec2 delete-flow-logs --flow-log-ids "$FL_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ec2 delete-key-pair --key-name m7-verify-key >/dev/null
echo "  [OK] VPC, FlowLogs, VPCE, EIP, Instance, AMI, EBS"

# --- 2. S3 Config, Tagging, Versioning, HeadObject, Presigned URL ---
echo "[verify-m7] Testing S3 parity ops & presigned URL..."
BKT="m7-verify-bucket"
printf 'hello-m7-presign\n' > "$TMP_DIR/payload.txt"
aws --endpoint-url "$GW" --region us-east-1 s3api create-bucket --bucket "$BKT" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api put-bucket-versioning --bucket "$BKT" --versioning-configuration Status=Enabled >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-bucket-versioning --bucket "$BKT" --query 'Status' --output text | grep -q "Enabled"

aws --endpoint-url "$GW" --region us-east-1 s3api put-bucket-encryption --bucket "$BKT" \
  --server-side-encryption-configuration '{"Rules":[{"ApplyServerSideEncryptionByDefault":{"SSEAlgorithm":"AES256"}}]}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-bucket-encryption --bucket "$BKT" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api delete-bucket-encryption --bucket "$BKT" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 s3api put-public-access-block --bucket "$BKT" \
  --public-access-block-configuration BlockPublicAcls=true,IgnorePublicAcls=true,BlockPublicPolicy=true,RestrictPublicBuckets=true >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-public-access-block --bucket "$BKT" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api delete-public-access-block --bucket "$BKT" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 s3api put-bucket-cors --bucket "$BKT" \
  --cors-configuration '{"CORSRules":[{"AllowedOrigins":["*"],"AllowedMethods":["GET"],"AllowedHeaders":["*"]}]}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-bucket-cors --bucket "$BKT" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api delete-bucket-cors --bucket "$BKT" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 s3api put-bucket-lifecycle-configuration --bucket "$BKT" \
  --lifecycle-configuration '{"Rules":[{"ID":"expire-logs","Filter":{"Prefix":"logs/"},"Status":"Enabled","Expiration":{"Days":30}}]}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-bucket-lifecycle-configuration --bucket "$BKT" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api delete-bucket-lifecycle --bucket "$BKT" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 s3api put-bucket-tagging --bucket "$BKT" --tagging 'TagSet=[{Key=Env,Value=M7}]' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-bucket-tagging --bucket "$BKT" --query 'TagSet[0].Value' --output text | grep -q "M7"
aws --endpoint-url "$GW" --region us-east-1 s3api delete-bucket-tagging --bucket "$BKT" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 s3api put-object --bucket "$BKT" --key logs/app.txt --body "$TMP_DIR/payload.txt" --content-type text/plain >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api head-object --bucket "$BKT" --key logs/app.txt >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api list-object-versions --bucket "$BKT" --prefix logs/ --query 'Versions[0].Key' --output text | grep -q "logs/app.txt"
aws --endpoint-url "$GW" --region us-east-1 s3api put-object-tagging --bucket "$BKT" --key logs/app.txt --tagging 'TagSet=[{Key=Tier,Value=Hot}]' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 s3api get-object-tagging --bucket "$BKT" --key logs/app.txt --query 'TagSet[0].Value' --output text | grep -q "Hot"
aws --endpoint-url "$GW" --region us-east-1 s3api delete-object-tagging --bucket "$BKT" --key logs/app.txt >/dev/null

# BFF presigned URL download via curl
PRESIGN_JSON=$(curl -fsS -X POST -H "Host: $CONSOLE_HOST" -H 'Content-Type: application/json' \
  -d '{"key":"logs/app.txt","expires_in":300}' \
  "$PORTAL/api/console/s3/buckets/$BKT/presign")
SIGNED_URL=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["url"])' <<<"$PRESIGN_JSON")
curl -fsS "$SIGNED_URL" -o "$TMP_DIR/presigned.txt"
diff -u "$TMP_DIR/payload.txt" "$TMP_DIR/presigned.txt"
echo "  [OK] S3 parity ops & presigned URL verified"

# --- 3. KMS Aliases, Rotation, Lifecycle, Grants, GenerateDataKey, Tags ---
echo "[verify-m7] Testing KMS parity ops..."
KEY_ID=$(aws --endpoint-url "$GW" --region us-east-1 kms create-key --description "M7 verify key" --query 'KeyMetadata.KeyId' --output text)
aws --endpoint-url "$GW" --region us-east-1 kms create-alias --alias-name alias/m7-verify --target-key-id "$KEY_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms list-aliases --query 'Aliases[].AliasName' --output text | grep -q "alias/m7-verify"
aws --endpoint-url "$GW" --region us-east-1 kms delete-alias --alias-name alias/m7-verify >/dev/null

aws --endpoint-url "$GW" --region us-east-1 kms enable-key-rotation --key-id "$KEY_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms get-key-rotation-status --key-id "$KEY_ID" --query 'KeyRotationEnabled' --output text | grep -q "True"
aws --endpoint-url "$GW" --region us-east-1 kms disable-key-rotation --key-id "$KEY_ID" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 kms disable-key --key-id "$KEY_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms enable-key --key-id "$KEY_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms schedule-key-deletion --key-id "$KEY_ID" --pending-window-in-days 7 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms cancel-key-deletion --key-id "$KEY_ID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms enable-key --key-id "$KEY_ID" >/dev/null

GRANT_ID=$(aws --endpoint-url "$GW" --region us-east-1 kms create-grant --key-id "$KEY_ID" --grantee-principal arn:aws:iam::111111111111:root --operations Decrypt --query 'GrantId' --output text)
aws --endpoint-url "$GW" --region us-east-1 kms list-grants --key-id "$KEY_ID" --query 'Grants[].GrantId' --output text | grep -q "$GRANT_ID"
aws --endpoint-url "$GW" --region us-east-1 kms revoke-grant --key-id "$KEY_ID" --grant-id "$GRANT_ID" >/dev/null

aws --endpoint-url "$GW" --region us-east-1 kms generate-data-key --key-id "$KEY_ID" --key-spec AES_256 --query 'Plaintext' --output text | grep -q .
aws --endpoint-url "$GW" --region us-east-1 kms tag-resource --key-id "$KEY_ID" --tags TagKey=Env,TagValue=M7 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 kms list-resource-tags --key-id "$KEY_ID" --query 'Tags[0].TagValue' --output text | grep -q "M7"
aws --endpoint-url "$GW" --region us-east-1 kms untag-resource --key-id "$KEY_ID" --tag-keys Env >/dev/null
echo "  [OK] KMS parity ops verified"

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-verify-m7"
echo "[verify-m7] ALL MILESTONE 7 CHECKS PASSED!"
