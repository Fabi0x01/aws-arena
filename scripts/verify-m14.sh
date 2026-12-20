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

echo "[verify-m14] Building and starting aws-arena-core..."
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
export AWS_PAGER=""
echo "[verify-m14] Active session: $SID"

# Seed Go-only IAM Role (proves role_sync.go mirrors into aws-emulator) + S3 bucket
ROLE_ARN=$(aws --endpoint-url "$GW" iam create-role \
  --role-name m14-service-role \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":["glue.amazonaws.com","codebuild.amazonaws.com","codepipeline.amazonaws.com","backup.amazonaws.com","cloudformation.amazonaws.com"]},"Action":"sts:AssumeRole"}]}' \
  --query 'Role.Arn' --output text)
aws --endpoint-url "$GW" iam put-role-policy \
  --role-name m14-service-role \
  --policy-name m14-full \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"}]}' >/dev/null
aws --endpoint-url "$GW" s3api create-bucket --bucket m14-artifacts >/dev/null
echo "  [OK] Seeded Go IAM role $ROLE_ARN and S3 bucket m14-artifacts"

# --- 1. GLUE ---
echo "[verify-m14] Testing Glue..."
aws --endpoint-url "$GW" --region us-east-1 glue create-database --database-input '{"Name":"analytics_db","Description":"M14 db"}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 glue create-table --database-name analytics_db \
  --table-input '{"Name":"events","StorageDescriptor":{"Columns":[{"Name":"id","Type":"string"},{"Name":"ts","Type":"bigint"}],"Location":"s3://m14-artifacts/events/"}}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 glue create-crawler --name events-crawler \
  --role "$ROLE_ARN" --database-name analytics_db --targets '{"S3Targets":[{"Path":"s3://m14-artifacts/events/"}]}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 glue start-crawler --name events-crawler >/dev/null
aws --endpoint-url "$GW" --region us-east-1 glue create-job --name etl-job \
  --role "$ROLE_ARN" --command '{"Name":"glueetl","ScriptLocation":"s3://m14-artifacts/job.py"}' >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/glue/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "glue errors: %r" % (d.get("errors"),)
assert any(x["Name"] == "analytics_db" for x in d["databases"])
assert any(x["Name"] == "events" for x in d["tables"])
assert any(x["Name"] == "events-crawler" for x in d["crawlers"])
assert any(x["Name"] == "etl-job" for x in d["jobs"])
'
echo "  [OK] Glue catalog, crawler (role synced), and job verified"

# --- 2. ATHENA ---
echo "[verify-m14] Testing Athena..."
aws --endpoint-url "$GW" --region us-east-1 athena create-work-group --name analytics-wg \
  --configuration '{"ResultConfiguration":{"OutputLocation":"s3://m14-artifacts/athena-results/"}}' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 athena create-named-query --name ans-query \
  --database analytics_db --query-string "SELECT 42 AS answer" --work-group analytics-wg >/dev/null
QID=$(aws --endpoint-url "$GW" --region us-east-1 athena start-query-execution \
  --query-string "SELECT 42 AS answer" --query-execution-context Database=analytics_db \
  --result-configuration OutputLocation=s3://m14-artifacts/athena-results/ \
  --work-group analytics-wg --query QueryExecutionId --output text)
for i in $(seq 1 20); do
  QST=$(aws --endpoint-url "$GW" --region us-east-1 athena get-query-execution --query-execution-id "$QID" --query 'QueryExecution.Status.State' --output text)
  if [ "$QST" = "SUCCEEDED" ] || [ "$QST" = "FAILED" ]; then break; fi
  sleep 0.5
done
[ "$QST" = "SUCCEEDED" ] || { echo "FAIL: Athena query state=$QST"; exit 1; }
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/athena/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "athena errors: %r" % (d.get("errors"),)
assert any(w["Name"] == "analytics-wg" for w in d["work_groups"])
assert any(n["Name"] == "ans-query" for n in d["named_queries"])
assert any(e["QueryExecutionId"] == "'"$QID"'" for e in d["query_executions"])
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/athena/results?id=${QID}&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "athena results errors: %r" % (d.get("errors"),)
assert d["columns"] == ["answer"], "bad cols: %r" % (d["columns"],)
assert d["rows"] == [["42"]], "bad rows: %r" % (d["rows"],)
'
echo "  [OK] Athena SQL execution returned answer=42 via BFF"

# --- 3. OPENSEARCH ---
echo "[verify-m14] Testing OpenSearch..."
aws --endpoint-url "$GW" --region us-east-1 opensearch create-domain --domain-name logs-search \
  --engine-version OpenSearch_2.11 --cluster-config InstanceType=t3.small.search,InstanceCount=1 \
  --ebs-options EBSEnabled=true,VolumeType=gp3,VolumeSize=10 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 opensearch list-domain-names | grep -q logs-search
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/opensearch/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "opensearch errors: %r" % (d.get("errors"),)
assert any(x["DomainName"] == "logs-search" for x in d["domains"])
'
aws --endpoint-url "$GW" --region us-east-1 opensearch delete-domain --domain-name logs-search >/dev/null
echo "  [OK] OpenSearch domain CRUD verified"

# --- 4. CODECOMMIT ---
echo "[verify-m14] Testing CodeCommit..."
aws --endpoint-url "$GW" --region us-east-1 codecommit create-repository --repository-name app-repo --repository-description "M14 repo" >/dev/null
README_B64=$(printf '# AWS Arena M14\n' | base64 | tr -d '\n')
CID=$(aws --endpoint-url "$GW" --region us-east-1 codecommit put-file \
  --repository-name app-repo --branch-name main --file-content "$README_B64" \
  --file-path README.md --commit-message "init" --name "Arena" --email "arena@local" \
  --query commitId --output text)
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/codecommit/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "codecommit errors: %r" % (d.get("errors"),)
assert any(x["repositoryName"] == "app-repo" for x in d["repositories"])
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/codecommit/repo?name=app-repo&branch=main&path=/&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "codecommit repo errors: %r" % (d.get("errors"),)
assert "main" in d["branches"]
assert any(f["relativePath"] == "README.md" for f in d["folder"]["files"])
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/codecommit/file?name=app-repo&path=README.md&commit=${CID}&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d["is_binary"] is False and "AWS Arena M14" in d["text"], "bad file resp: %r" % (d,)
'
echo "  [OK] CodeCommit repo, branch, folder, and file verified"

# --- 5. CODEBUILD ---
echo "[verify-m14] Testing CodeBuild..."
aws --endpoint-url "$GW" --region us-east-1 codebuild create-project --name app-build \
  --source '{"type":"CODECOMMIT","location":"https://git-codecommit.us-east-1.amazonaws.com/v1/repos/app-repo"}' \
  --artifacts '{"type":"NO_ARTIFACTS"}' \
  --environment '{"type":"LINUX_CONTAINER","image":"aws/codebuild/standard:7.0","computeType":"BUILD_GENERAL1_SMALL"}' \
  --service-role "$ROLE_ARN" >/dev/null
BID=$(aws --endpoint-url "$GW" --region us-east-1 codebuild start-build --project-name app-build --query build.id --output text)
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/codebuild/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "codebuild errors: %r" % (d.get("errors"),)
assert any(p["name"] == "app-build" for p in d["projects"])
assert any(b["id"] == "'"$BID"'" for b in d["builds"])
'
echo "  [OK] CodeBuild project (role synced) and build verified"

# --- 6. CODEPIPELINE ---
echo "[verify-m14] Testing CodePipeline..."
aws --endpoint-url "$GW" --region us-east-1 codepipeline create-pipeline --pipeline "{
  \"name\":\"app-pipe\",
  \"roleArn\":\"$ROLE_ARN\",
  \"artifactStore\":{\"type\":\"S3\",\"location\":\"m14-artifacts\"},
  \"stages\":[
    {\"name\":\"Source\",\"actions\":[{\"name\":\"Src\",\"actionTypeId\":{\"category\":\"Source\",\"owner\":\"AWS\",\"provider\":\"S3\",\"version\":\"1\"},\"outputArtifacts\":[{\"name\":\"SrcOut\"}],\"configuration\":{\"S3Bucket\":\"m14-artifacts\",\"S3ObjectKey\":\"app.zip\"}}]},
    {\"name\":\"Build\",\"actions\":[{\"name\":\"Bld\",\"actionTypeId\":{\"category\":\"Build\",\"owner\":\"AWS\",\"provider\":\"CodeBuild\",\"version\":\"1\"},\"inputArtifacts\":[{\"name\":\"SrcOut\"}],\"configuration\":{\"ProjectName\":\"app-build\"}}]}
  ]
}" >/dev/null
PEX=$(aws --endpoint-url "$GW" --region us-east-1 codepipeline start-pipeline-execution --name app-pipe --query pipelineExecutionId --output text)
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/codepipeline/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "codepipeline errors: %r" % (d.get("errors"),)
assert any(p["summary"]["name"] == "app-pipe" and any(e["pipelineExecutionId"] == "'"$PEX"'" for e in p["executions"]) for p in d["pipelines"])
'
echo "  [OK] CodePipeline (role synced) and execution verified"

# --- 7. BACKUP ---
echo "[verify-m14] Testing AWS Backup..."
aws --endpoint-url "$GW" --region us-east-1 backup create-backup-vault --backup-vault-name primary-vault >/dev/null
BPID=$(aws --endpoint-url "$GW" --region us-east-1 backup create-backup-plan \
  --backup-plan '{"BackupPlanName":"daily-plan","Rules":[{"RuleName":"daily-rule","TargetBackupVaultName":"primary-vault","ScheduleExpression":"cron(0 5 ? * * *)"}]}' \
  --query BackupPlanId --output text)
aws --endpoint-url "$GW" --region us-east-1 backup create-backup-selection \
  --backup-plan-id "$BPID" \
  --backup-selection "{\"SelectionName\":\"s3-sel\",\"IamRoleArn\":\"$ROLE_ARN\",\"Resources\":[\"arn:aws:s3:::m14-artifacts\"]}" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 backup start-backup-job \
  --backup-vault-name primary-vault --resource-arn arn:aws:s3:::m14-artifacts --iam-role-arn "$ROLE_ARN" >/dev/null
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/backup/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "backup errors: %r" % (d.get("errors"),)
assert any(v["BackupVaultName"] == "primary-vault" for v in d["vaults"])
assert any(p["summary"]["BackupPlanId"] == "'"$BPID"'" and len(p["selections"]) == 1 for p in d["plans"])
assert len(d["jobs"]) >= 1
'
echo "  [OK] AWS Backup vault, plan, selection, and job verified"

# --- 8. EFS + Go ec2cp Mount Targets ---
echo "[verify-m14] Testing EFS with Go ec2cp mount target overlay..."
VPC0=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.80.0.0/16 --query 'Vpc.VpcId' --output text)
SUB0=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC0" --cidr-block 10.80.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
SG0=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m14-efs-sg --description "efs sg" --vpc-id "$VPC0" --query 'GroupId' --output text)
FSID=$(aws --endpoint-url "$GW" --region us-east-1 efs create-file-system --creation-token m14-tok --performance-mode generalPurpose --encrypted --tags Key=Name,Value=shared-efs --query FileSystemId --output text)
MT_JSON=$(aws --endpoint-url "$GW" --region us-east-1 efs create-mount-target --file-system-id "$FSID" --subnet-id "$SUB0" --security-groups "$SG0")
MTID=$(python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["LifeCycleState"]=="available" and d["IpAddress"].startswith("10.80.1."); print(d["MountTargetId"])' <<<"$MT_JSON")
MT_IP=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["IpAddress"])' <<<"$MT_JSON")
# Verify ec2cp.UsedSubnetIPs avoids collision with EFS mount target IP
EFS_EC2_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 run-instances --image-id ami-arena-al2023 --instance-type t3.micro --subnet-id "$SUB0" --security-group-ids "$SG0" --query 'Instances[0].InstanceId' --output text)
EFS_EC2_IP=$(aws --endpoint-url "$GW" --region us-east-1 ec2 describe-instances --instance-ids "$EFS_EC2_ID" --query 'Reservations[0].Instances[0].PrivateIpAddress' --output text)
[ "$EFS_EC2_IP" != "$MT_IP" ] || { echo "FAIL: EC2 IP $EFS_EC2_IP collided with EFS MT IP $MT_IP"; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 ec2 terminate-instances --instance-ids "$EFS_EC2_ID" >/dev/null
# Verify empty ModifyMountTargetSecurityGroups rejected
if aws --endpoint-url "$GW" --region us-east-1 efs modify-mount-target-security-groups --mount-target-id "$MTID" --security-groups >/dev/null 2>&1; then
  echo "FAIL: empty modify-mount-target-security-groups should fail" >&2
  exit 1
fi
aws --endpoint-url "$GW" --region us-east-1 efs describe-file-systems --file-system-id "$FSID" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d["FileSystems"][0]["NumberOfMountTargets"] == 1, "expected NumberOfMountTargets=1, got %r" % (d,)
'
SG_OUT=$(aws --endpoint-url "$GW" --region us-east-1 efs describe-mount-target-security-groups --mount-target-id "$MTID" --query 'SecurityGroups[0]' --output text)
[ "$SG_OUT" = "$SG0" ] || { echo "FAIL: expected SG $SG0, got $SG_OUT"; exit 1; }
APID=$(aws --endpoint-url "$GW" --region us-east-1 efs create-access-point --file-system-id "$FSID" --posix-user Uid=1000,Gid=1000 --root-directory Path=/app --query AccessPointId --output text)
if aws --endpoint-url "$GW" --region us-east-1 efs delete-file-system --file-system-id "$FSID" >/dev/null 2>&1; then
  echo "FAIL: delete-file-system succeeded while mount target still attached" >&2
  exit 1
fi
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/efs/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "efs errors: %r" % (d.get("errors"),)
assert any(f["FileSystemId"] == "'"$FSID"'" and f["NumberOfMountTargets"] == 1 for f in d["file_systems"])
assert any(m["MountTargetId"] == "'"$MTID"'" for m in d["mount_targets"])
assert any(a["AccessPointId"] == "'"$APID"'" for a in d["access_points"])
'
aws --endpoint-url "$GW" --region us-east-1 efs delete-access-point --access-point-id "$APID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 efs delete-mount-target --mount-target-id "$MTID" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 efs delete-file-system --file-system-id "$FSID" >/dev/null
echo "  [OK] EFS file system, Go VPC mount target, FileSystemInUse guard, and access point verified"

# --- 9. CLOUDFORMATION ---
echo "[verify-m14] Testing CloudFormation stacks & change sets..."
cat <<'YAML' > "$TMP_DIR/cfn1.yaml"
AWSTemplateFormatVersion: '2010-09-09'
Description: M14 stack v1
Resources:
  B1:
    Type: AWS::S3::Bucket
    Properties:
      BucketName: m14-cfn-b1
Outputs:
  BucketOne:
    Value: !Ref B1
YAML
cat <<'YAML' > "$TMP_DIR/cfn2.yaml"
AWSTemplateFormatVersion: '2010-09-09'
Description: M14 stack v2
Resources:
  B1:
    Type: AWS::S3::Bucket
    Properties:
      BucketName: m14-cfn-b1
  B2:
    Type: AWS::S3::Bucket
    Properties:
      BucketName: m14-cfn-b2
Outputs:
  BucketOne:
    Value: !Ref B1
  BucketTwo:
    Value: !Ref B2
YAML
aws --endpoint-url "$GW" --region us-east-1 cloudformation validate-template --template-body "file://$TMP_DIR/cfn1.yaml" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 cloudformation create-stack --stack-name m14-stack --template-body "file://$TMP_DIR/cfn1.yaml" --role-arn "$ROLE_ARN" >/dev/null
for i in $(seq 1 30); do
  SST=$(aws --endpoint-url "$GW" --region us-east-1 cloudformation describe-stacks --stack-name m14-stack --query 'Stacks[0].StackStatus' --output text)
  if [ "$SST" = "CREATE_COMPLETE" ] || [[ "$SST" == *FAILED* ]]; then break; fi
  sleep 0.5
done
[ "$SST" = "CREATE_COMPLETE" ] || { echo "FAIL: CFN create-stack status=$SST"; exit 1; }

aws --endpoint-url "$GW" --region us-east-1 cloudformation create-change-set --stack-name m14-stack --change-set-name add-b2 --template-body "file://$TMP_DIR/cfn2.yaml" >/dev/null
for i in $(seq 1 30); do
  CSST=$(aws --endpoint-url "$GW" --region us-east-1 cloudformation describe-change-set --stack-name m14-stack --change-set-name add-b2 --query 'Status' --output text)
  if [ "$CSST" = "CREATE_COMPLETE" ] || [ "$CSST" = "FAILED" ]; then break; fi
  sleep 0.5
done
[ "$CSST" = "CREATE_COMPLETE" ] || { echo "FAIL: CFN changeset status=$CSST"; exit 1; }

curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudformation/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "cfn overview errors: %r" % (d.get("errors"),)
assert any(s["StackName"] == "m14-stack" for s in d["stacks"])
'
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/cloudformation/stack?name=m14-stack&region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d.get("errors", {}) == {}, "cfn stack errors: %r" % (d.get("errors"),)
assert any(r["LogicalResourceId"] == "B1" for r in d["resources"])
assert len(d["events"]) >= 1
assert "m14-cfn-b1" in d["template_body"]
assert any(cs["ChangeSetName"] == "add-b2" and len(cs["Changes"]) >= 1 for cs in d["change_sets"])
'
aws --endpoint-url "$GW" --region us-east-1 cloudformation execute-change-set --stack-name m14-stack --change-set-name add-b2 >/dev/null
for i in $(seq 1 30); do
  UST=$(aws --endpoint-url "$GW" --region us-east-1 cloudformation describe-stacks --stack-name m14-stack --query 'Stacks[0].StackStatus' --output text)
  if [ "$UST" = "UPDATE_COMPLETE" ] || [[ "$UST" == *FAILED* ]]; then break; fi
  sleep 0.5
done
[ "$UST" = "UPDATE_COMPLETE" ] || { echo "FAIL: CFN update status=$UST"; exit 1; }
aws --endpoint-url "$GW" --region us-east-1 cloudformation describe-stack-resources --stack-name m14-stack | python3 -c '
import json, sys
ids = {r["LogicalResourceId"] for r in json.load(sys.stdin)["StackResources"]}
assert {"B1", "B2"}.issubset(ids), "expected B1 and B2, got %r" % (ids,)
'
aws --endpoint-url "$GW" --region us-east-1 cloudformation delete-stack --stack-name m14-stack >/dev/null
echo "  [OK] CloudFormation stack lifecycle, change set diff/execute, and resources verified"

# --- 10. IAM DENY & PASSROLE CHECK ---
echo "[verify-m14] Testing IAM explicit Deny & iam:PassRole enforcement..."
aws --endpoint-url "$GW" iam create-user --user-name m14-limited >/dev/null
aws --endpoint-url "$GW" iam put-user-policy --user-name m14-limited --policy-name deny-policy \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"*","Resource":"*"},{"Effect":"Deny","Action":["es:CreateDomain","iam:PassRole","elasticfilesystem:CreateMountTarget"],"Resource":"*"}]}' >/dev/null
KEY_JSON=$(aws --endpoint-url "$GW" iam create-access-key --user-name m14-limited)
LIM_AK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessKey"]["AccessKeyId"])' <<<"$KEY_JSON")
LIM_SK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["AccessKey"]["SecretAccessKey"])' <<<"$KEY_JSON")
if AWS_ACCESS_KEY_ID="$LIM_AK" AWS_SECRET_ACCESS_KEY="$LIM_SK" AWS_SESSION_TOKEN="" aws --endpoint-url "$GW" --region us-east-1 opensearch create-domain --domain-name denied-dom >/dev/null 2>&1; then
  echo "FAIL: explicit Deny on es:CreateDomain was bypassed" >&2
  exit 1
fi
if AWS_ACCESS_KEY_ID="$LIM_AK" AWS_SECRET_ACCESS_KEY="$LIM_SK" AWS_SESSION_TOKEN="" aws --endpoint-url "$GW" --region us-east-1 codebuild create-project --name denied-cb --source '{"type":"NO_SOURCE","buildspec":"version: 0.2"}' --artifacts '{"type":"NO_ARTIFACTS"}' --environment '{"type":"LINUX_CONTAINER","image":"aws/codebuild/standard:7.0","computeType":"BUILD_GENERAL1_SMALL"}' --service-role "$ROLE_ARN" >/dev/null 2>&1; then
  echo "FAIL: explicit Deny on iam:PassRole was bypassed" >&2
  exit 1
fi
if AWS_ACCESS_KEY_ID="$LIM_AK" AWS_SECRET_ACCESS_KEY="$LIM_SK" AWS_SESSION_TOKEN="" aws --endpoint-url "$GW" --region us-east-1 codebuild start-build --project-name app-build --service-role-override "$ROLE_ARN" >/dev/null 2>&1; then
  echo "FAIL: explicit Deny on iam:PassRole via codebuild StartBuild serviceRoleOverride was bypassed" >&2
  exit 1
fi
if AWS_ACCESS_KEY_ID="$LIM_AK" AWS_SECRET_ACCESS_KEY="$LIM_SK" AWS_SESSION_TOKEN="" aws --endpoint-url "$GW" --region us-east-1 glue create-job --name denied-job --role "$ROLE_ARN" --command '{"Name":"glueetl","ScriptLocation":"s3://m14-artifacts/job.py"}' >/dev/null 2>&1; then
  echo "FAIL: explicit Deny on iam:PassRole via glue CreateJob was bypassed" >&2
  exit 1
fi
if AWS_ACCESS_KEY_ID="$LIM_AK" AWS_SECRET_ACCESS_KEY="$LIM_SK" AWS_SESSION_TOKEN="" aws --endpoint-url "$GW" --region us-east-1 efs create-mount-target --file-system-id fs-00000000 --subnet-id "$SUB0" >/dev/null 2>&1; then
  echo "FAIL: explicit Deny on elasticfilesystem:CreateMountTarget was bypassed" >&2
  exit 1
fi
echo "  [OK] IAM Deny on es:CreateDomain, iam:PassRole, and elasticfilesystem:CreateMountTarget enforced"

# Tear down session & assert zero Docker leaks
curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
sleep 1
assert_zero_leaks "verify-m14-post-teardown"
echo "[verify-m14] ALL CHECKS PASSED!"
