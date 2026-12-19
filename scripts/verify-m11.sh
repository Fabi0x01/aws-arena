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

echo "[verify-m11] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes
for i in $(seq 1 30); do
  curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1 && break
  sleep 1
done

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
echo "[verify-m11] Active session: $SID"

# --- 1. ECR M11 Parity ---
echo "[verify-m11] Testing ECR parity..."
REPO_ARN=$(aws --endpoint-url "$GW" --region us-east-1 ecr create-repository --repository-name m11/web --query 'repository.repositoryArn' --output text)
aws --endpoint-url "$GW" --region us-east-1 ecr put-image-tag-mutability --repository-name m11/web --image-tag-mutability IMMUTABLE >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecr put-image-scanning-configuration --repository-name m11/web --image-scanning-configuration scanOnPush=true >/dev/null
LIFECYCLE='{"rules":[{"rulePriority":1,"description":"keep 5","selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":5},"action":{"type":"expire"}}]}'
aws --endpoint-url "$GW" --region us-east-1 ecr put-lifecycle-policy --repository-name m11/web --lifecycle-policy-text "$LIFECYCLE" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecr get-lifecycle-policy --repository-name m11/web --query 'lifecyclePolicyText' --output text | grep -q "keep 5"

MANIFEST1='{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"sha256:111","size":10},"layers":[]}'
MANIFEST2='{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"digest":"sha256:222","size":12},"layers":[]}'
aws --endpoint-url "$GW" --region us-east-1 ecr put-image --repository-name m11/web --image-tag vuln-1 --image-manifest "$MANIFEST1" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecr describe-image-scan-findings --repository-name m11/web --image-id imageTag=vuln-1 --query 'imageScanFindings.findings[0].name' --output text | grep -q "CVE-2024-0001"
if aws --endpoint-url "$GW" --region us-east-1 ecr put-image --repository-name m11/web --image-tag vuln-1 --image-manifest "$MANIFEST2" >/dev/null 2>&1; then
  echo "FAIL: immutable tag overwrite should have failed" >&2
  exit 1
fi
aws --endpoint-url "$GW" --region us-east-1 ecr tag-resource --resource-arn "$REPO_ARN" --tags Key=env,Value=m11 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecr list-tags-for-resource --resource-arn "$REPO_ARN" --query 'tags[0].Value' --output text | grep -q "m11"
curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/ecr/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert "m11/web" in d.get("lifecycle_policies", {}), "missing lifecycle_policies"
assert d.get("tags", {}).get("m11/web", {}).get("env") == "m11", "missing tags"
'
echo "  [OK] ECR verified"

# --- 2. ECS M11 Parity ---
echo "[verify-m11] Testing ECS parity..."
CL_ARN=$(aws --endpoint-url "$GW" --region us-east-1 ecs create-cluster --cluster-name m11-ecs --query 'cluster.clusterArn' --output text)
aws --endpoint-url "$GW" --region us-east-1 ecs register-task-definition --family m11-app \
  --network-mode awsvpc --requires-compatibilities FARGATE --cpu 256 --memory 512 \
  --container-definitions '[{"name":"app","image":"alpine:3.20","command":["sh","-c","sleep 60"],"environment":[{"name":"ENV","value":"m11"}]}]' >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecs list-task-definition-families --family-prefix m11 --query 'families[0]' --output text | grep -q "m11-app"
aws --endpoint-url "$GW" --region us-east-1 ecs create-service --cluster m11-ecs --service-name api --task-definition m11-app --desired-count 0 --enable-execute-command >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecs describe-services --cluster m11-ecs --services api --query 'length(services[0].events)' --output text | grep -qv "^0$"
aws --endpoint-url "$GW" --region us-east-1 ecs tag-resource --resource-arn "$CL_ARN" --tags key=env,value=m11 >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecs list-tags-for-resource --resource-arn "$CL_ARN" --query 'tags[0].value' --output text | grep -q "m11"

TASK_ARN=$(aws --endpoint-url "$GW" --region us-east-1 ecs run-task --cluster m11-ecs --task-definition m11-app --count 1 --enable-execute-command --query 'tasks[0].taskArn' --output text)
TS=""
for i in $(seq 1 15); do
  TS=$(aws --endpoint-url "$GW" --region us-east-1 ecs describe-tasks --cluster m11-ecs --tasks "$TASK_ARN" --query 'tasks[0].lastStatus' --output text)
  [ "$TS" = "RUNNING" ] && break
  sleep 1
done
if [ "$TS" != "RUNNING" ]; then
  echo "FAIL: ECS task did not reach RUNNING (lastStatus=$TS)" >&2
  aws --endpoint-url "$GW" --region us-east-1 ecs describe-tasks --cluster m11-ecs --tasks "$TASK_ARN" >&2 || true
  exit 1
fi
# Note: AWS CLI v2 execute-command requires session-manager-plugin locally; test via gateway HTTP JSON directly.
curl -fsS "${RESOLVE_ARGS[@]}" -X POST -H "Content-Type: application/json" \
  -d "{\"service\":\"ecs\",\"action\":\"ExecuteCommand\",\"method\":\"POST\",\"path\":\"/\",\"region\":\"us-east-1\",\"headers\":{\"Content-Type\":\"application/x-amz-json-1.1\",\"X-Amz-Target\":\"AmazonEC2ContainerServiceV20141113.ExecuteCommand\"},\"body\":\"{\\\"cluster\\\":\\\"m11-ecs\\\",\\\"task\\\":\\\"$TASK_ARN\\\",\\\"command\\\":\\\"echo m11-ecs-ok\\\",\\\"interactive\\\":false}\"}" \
  "$CONSOLE/api/console/proxy" | grep -q "m11-ecs-ok"

curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/ecs/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert "m11-app" in d.get("families", []), "missing families"
assert any(s.get("serviceName") == "api" and len(s.get("events", [])) >= 1 for s in d.get("services", [])), "missing service events"
'
aws --endpoint-url "$GW" --region us-east-1 ecs stop-task --cluster m11-ecs --task "$TASK_ARN" >/dev/null
aws --endpoint-url "$GW" --region us-east-1 ecs delete-service --cluster m11-ecs --service api --force >/dev/null
echo "  [OK] ECS verified"

# --- 3. EKS M11 Parity (if kind available) ---
if command -v kind >/dev/null 2>&1; then
  echo "[verify-m11] Testing EKS parity with live kind cluster..."
  VPC_ID=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-vpc --cidr-block 10.11.0.0/16 --query 'Vpc.VpcId' --output text)
  SUB1=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.11.1.0/24 --availability-zone us-east-1a --query 'Subnet.SubnetId' --output text)
  SG1=$(aws --endpoint-url "$GW" --region us-east-1 ec2 create-security-group --group-name m11-eks-sg --description "eks" --vpc-id "$VPC_ID" --query 'GroupId' --output text)
  ROLE_ARN=$(aws --endpoint-url "$GW" iam create-role --role-name M11EksRole --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"eks.amazonaws.com"},"Action":"sts:AssumeRole"}]}' --query 'Role.Arn' --output text)

  CL_JSON=$(aws --endpoint-url "$GW" --region us-east-1 --cli-read-timeout 240 eks create-cluster --name m11-eks --kubernetes-version 1.31 --role-arn "$ROLE_ARN" --resources-vpc-config "subnetIds=$SUB1,securityGroupIds=$SG1")
  EKS_ARN=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cluster"]["arn"])' <<<"$CL_JSON")
  python3 -c 'import json,sys; c=json.load(sys.stdin)["cluster"]; assert c["identity"]["oidc"]["issuer"].startswith("https://oidc.eks.us-east-1.amazonaws.com/id/")' <<<"$CL_JSON"

  aws --endpoint-url "$GW" --region us-east-1 eks update-cluster-version --name m11-eks --kubernetes-version 1.32 >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks update-cluster-config --name m11-eks --resources-vpc-config endpointPublicAccess=true,endpointPrivateAccess=true >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks create-nodegroup --cluster-name m11-eks --nodegroup-name ng1 --node-role "$ROLE_ARN" --subnets "$SUB1" --scaling-config minSize=1,maxSize=3,desiredSize=1 >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks update-nodegroup-config --cluster-name m11-eks --nodegroup-name ng1 --scaling-config minSize=1,maxSize=4,desiredSize=2 >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks create-addon --cluster-name m11-eks --addon-name coredns >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks list-addons --cluster-name m11-eks --query 'addons[0]' --output text | grep -q "coredns"
  aws --endpoint-url "$GW" --region us-east-1 eks update-addon --cluster-name m11-eks --addon-name coredns --addon-version v1.11.4-eksbuild.1 >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks tag-resource --resource-arn "$EKS_ARN" --tags env=m11 >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks list-tags-for-resource --resource-arn "$EKS_ARN" --query 'tags.env' --output text | grep -q "m11"
  DEV_ROLE=$(aws --endpoint-url "$GW" iam create-role --role-name M11DevRole --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111111111111:root"},"Action":"sts:AssumeRole"}]}' --query 'Role.Arn' --output text)
  aws --endpoint-url "$GW" --region us-east-1 eks create-access-entry --cluster-name m11-eks --principal-arn "$DEV_ROLE" >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks associate-access-policy --cluster-name m11-eks --principal-arn "$DEV_ROLE" --policy-arn arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy --access-scope type=cluster >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks disassociate-access-policy --cluster-name m11-eks --principal-arn "$DEV_ROLE" --policy-arn arn:aws:eks::aws:cluster-access-policy/AmazonEKSViewPolicy >/dev/null

  curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/eks/overview?region=us-east-1" | python3 -c '
import json, sys
d = json.load(sys.stdin)
assert any(a.get("addonName") == "coredns" for a in d.get("addons", [])), "missing coredns addon"
'
  POD=$(curl -fsS "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/eks/clusters/m11-eks/workloads?region=us-east-1" | python3 -c 'import json,sys; ps=[p["name"] for p in json.load(sys.stdin).get("pods",[]) if p["namespace"]=="kube-system" and p.get("status")=="Running"]; print(ps[0] if ps else "")')
  if [ -n "$POD" ]; then
    LOGS_BODY=$(curl -sS -w "\n%{http_code}" "${RESOLVE_ARGS[@]}" "$CONSOLE/api/console/eks/clusters/m11-eks/pods/kube-system/${POD}/logs?tail=50&region=us-east-1")
    LOGS_CODE=$(tail -n1 <<<"$LOGS_BODY")
    if [ "$LOGS_CODE" != "200" ]; then
      echo "FAIL: pod logs returned HTTP $LOGS_CODE for pod=$POD: $LOGS_BODY" >&2
      exit 1
    fi
    grep -q '"logs"' <<<"$LOGS_BODY"
  fi
  aws --endpoint-url "$GW" --region us-east-1 eks delete-addon --cluster-name m11-eks --addon-name coredns >/dev/null
  aws --endpoint-url "$GW" --region us-east-1 eks delete-cluster --name m11-eks >/dev/null
  echo "  [OK] EKS verified"
fi

curl -fsS --max-time 60 -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
sleep 1
assert_zero_leaks "post-verify-m11"
echo "verify-m11 PASSED!"
