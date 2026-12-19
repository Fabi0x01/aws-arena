#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"
ECR_HOST="127.0.0.1:5000"
KC_TMP="/tmp/arena-m4-kc.yaml"

cleanup() {
  rm -f "$KC_TMP"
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

echo "[verify-m4] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes

for i in $(seq 1 30); do
  if curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done
curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null

echo "[verify-m4] Starting sandbox session..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1"]}' \
  "$PORTAL/api/arena/sessions")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
eval "$CLI_ENV"
export AWS_ENDPOINT_URL AWS_DEFAULT_REGION AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
ADMIN_AK="$AWS_ACCESS_KEY_ID"
ADMIN_SK="$AWS_SECRET_ACCESS_KEY"

echo "[verify-m4] --- 1. Live ECR Push/Pull & Repository Policy ---"
aws --endpoint-url "$GW" ecr create-repository --repository-name demo/web >/dev/null
aws --endpoint-url "$GW" ecr get-login-password | docker login --username AWS --password-stdin "$ECR_HOST" >/dev/null
docker tag nginx:1.25-alpine "$ECR_HOST/111111111111/demo/web:v1"
docker push "$ECR_HOST/111111111111/demo/web:v1" >/dev/null
IMG_JSON=$(aws --endpoint-url "$GW" ecr describe-images --repository-name demo/web)
python3 -c 'import json,sys; d=json.load(sys.stdin); imgs=d["imageDetails"]; assert imgs and "v1" in imgs[0].get("imageTags",[]) and imgs[0]["imageDigest"].startswith("sha256:"), imgs' <<<"$IMG_JSON"
docker rmi "$ECR_HOST/111111111111/demo/web:v1" >/dev/null 2>&1 || true
docker pull "$ECR_HOST/111111111111/demo/web:v1" >/dev/null

aws --endpoint-url "$GW" ecr set-repository-policy --repository-name demo/web \
  --policy-text '{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Principal":"*","Action":"ecr:BatchGetImage","Resource":"*"}]}' >/dev/null
docker rmi "$ECR_HOST/111111111111/demo/web:v1" >/dev/null 2>&1 || true
if docker pull "$ECR_HOST/111111111111/demo/web:v1" >/dev/null 2>&1; then
  echo "FAIL: expected docker pull denied by ECR repository policy" >&2
  exit 1
fi
aws --endpoint-url "$GW" ecr delete-repository-policy --repository-name demo/web >/dev/null
docker pull "$ECR_HOST/111111111111/demo/web:v1" >/dev/null
echo "[verify-m4] ECR OK!"

echo "[verify-m4] --- 2. Live ECS VPC Task + ALB IP Target + CloudWatch Logs ---"
VPC_ID=$(aws --endpoint-url "$GW" ec2 create-vpc --cidr-block 10.70.0.0/16 --query 'Vpc.VpcId' --output text)
SUB_ID=$(aws --endpoint-url "$GW" ec2 create-subnet --vpc-id "$VPC_ID" --cidr-block 10.70.1.0/24 --query 'Subnet.SubnetId' --output text)
IGW_ID=$(aws --endpoint-url "$GW" ec2 create-internet-gateway --query 'InternetGateway.InternetGatewayId' --output text)
aws --endpoint-url "$GW" ec2 attach-internet-gateway --vpc-id "$VPC_ID" --internet-gateway-id "$IGW_ID" >/dev/null
RTB_ID=$(aws --endpoint-url "$GW" ec2 create-route-table --vpc-id "$VPC_ID" --query 'RouteTable.RouteTableId' --output text)
aws --endpoint-url "$GW" ec2 create-route --route-table-id "$RTB_ID" --destination-cidr-block 0.0.0.0/0 --gateway-id "$IGW_ID" >/dev/null
aws --endpoint-url "$GW" ec2 associate-route-table --route-table-id "$RTB_ID" --subnet-id "$SUB_ID" >/dev/null
SG_ID=$(aws --endpoint-url "$GW" ec2 create-security-group --group-name m4-ecs-sg --description "M4 ECS SG" --vpc-id "$VPC_ID" --query 'GroupId' --output text)
aws --endpoint-url "$GW" ec2 authorize-security-group-ingress --group-id "$SG_ID" --protocol tcp --port 80 --cidr 0.0.0.0/0 >/dev/null

LB_ARN=$(aws --endpoint-url "$GW" elbv2 create-load-balancer --name m4-ecs-alb --subnets "$SUB_ID" --security-groups "$SG_ID" --query 'LoadBalancers[0].LoadBalancerArn' --output text)
TG_ARN=$(aws --endpoint-url "$GW" elbv2 create-target-group --name m4-ecs-tg --protocol HTTP --port 80 --vpc-id "$VPC_ID" --target-type ip --query 'TargetGroups[0].TargetGroupArn' --output text)
aws --endpoint-url "$GW" elbv2 create-listener --load-balancer-arn "$LB_ARN" --protocol HTTP --port 80 --default-actions "Type=forward,TargetGroupArn=$TG_ARN" >/dev/null

aws --endpoint-url "$GW" iam create-role --role-name M4ExecRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ecs-tasks.amazonaws.com"},"Action":"sts:AssumeRole"}]}' >/dev/null
aws --endpoint-url "$GW" iam put-role-policy --role-name M4ExecRole --policy-name EcrLogs \
  --policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["ecr:*","logs:*"],"Resource":"*"}]}' >/dev/null
aws --endpoint-url "$GW" iam create-role --role-name M4TaskRole \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ecs-tasks.amazonaws.com"},"Action":"sts:AssumeRole"}]}' >/dev/null
aws --endpoint-url "$GW" logs create-log-group --log-group-name /ecs/demo-web >/dev/null

aws --endpoint-url "$GW" ecs create-cluster --cluster-name m4-web >/dev/null
aws --endpoint-url "$GW" ecs register-task-definition --family m4-nginx --network-mode awsvpc \
  --execution-role-arn arn:aws:iam::111111111111:role/M4ExecRole \
  --task-role-arn arn:aws:iam::111111111111:role/M4TaskRole \
  --container-definitions "[{\"name\":\"app\",\"image\":\"$ECR_HOST/111111111111/demo/web:v1\",\"portMappings\":[{\"containerPort\":80}],\"logConfiguration\":{\"logDriver\":\"awslogs\",\"options\":{\"awslogs-group\":\"/ecs/demo-web\",\"awslogs-stream-prefix\":\"ecs\"}}}]" >/dev/null
aws --endpoint-url "$GW" ecs create-service --cluster m4-web --service-name web-svc --task-definition m4-nginx --desired-count 1 \
  --network-configuration "awsvpcConfiguration={subnets=[$SUB_ID],securityGroups=[$SG_ID]}" \
  --load-balancers "targetGroupArn=$TG_ARN,containerName=app,containerPort=80" >/dev/null

HEALTHY=0
for i in $(seq 1 25); do
  ST=$(aws --endpoint-url "$GW" elbv2 describe-target-health --target-group-arn "$TG_ARN" --query 'TargetHealthDescriptions[0].TargetHealth.State' --output text 2>/dev/null || echo "")
  if [ "$ST" = "healthy" ]; then
    HEALTHY=1
    break
  fi
  sleep 1
done
if [ "$HEALTHY" != "1" ]; then
  echo "FAIL: ECS IP target did not become healthy" >&2
  aws --endpoint-url "$GW" ecs list-tasks --cluster m4-web --output json >&2 || true
  aws --endpoint-url "$GW" elbv2 describe-target-health --target-group-arn "$TG_ARN" --output json >&2 || true
  exit 1
fi
ALB_BODY=$(curl -fsS -H "Host: m4-ecs-alb.alb.ingress.localhost" "$PORTAL/")
grep -qi "Welcome to nginx" <<<"$ALB_BODY"

STREAMS_OK=0
for i in $(seq 1 10); do
  SC=$(aws --endpoint-url "$GW" logs describe-log-streams --log-group-name /ecs/demo-web --query 'length(logStreams)' --output text 2>/dev/null || echo "0")
  if [ "${SC:-0}" -ge 1 ]; then
    STREAMS_OK=1
    break
  fi
  sleep 1
done
if [ "$STREAMS_OK" != "1" ]; then
  echo "FAIL: expected CloudWatch Logs stream for /ecs/demo-web" >&2
  exit 1
fi
echo "[verify-m4] ECS + ALB + CloudWatch Logs OK!"

echo "[verify-m4] --- 3. Live EKS (kind) + update-kubeconfig + TokenReview RBAC ---"
aws --endpoint-url "$GW" --cli-read-timeout 240 eks create-cluster --name demo-eks \
  --role-arn arn:aws:iam::111111111111:role/ArenaAdmin \
  --resources-vpc-config "subnetIds=$SUB_ID,securityGroupIds=$SG_ID" >/dev/null
aws --endpoint-url "$GW" eks create-nodegroup --cluster-name demo-eks --nodegroup-name ng-1 \
  --node-role arn:aws:iam::111111111111:role/ArenaAdmin --subnets "$SUB_ID" >/dev/null
aws --endpoint-url "$GW" eks update-kubeconfig --name demo-eks --region us-east-1 --kubeconfig "$KC_TMP" >/dev/null
NODES_OUT=$(KUBECONFIG="$KC_TMP" kubectl get nodes)
echo "$NODES_OUT"
grep -q "Ready" <<<"$NODES_OUT"

# Test TokenReview RBAC with an assumed role without Access Entry -> denied -> grant -> Ready!
aws --endpoint-url "$GW" iam create-role --role-name EksViewer \
  --assume-role-policy-document '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":"*"},"Action":"sts:AssumeRole"}]}' >/dev/null
ASSUME_JSON=$(aws --endpoint-url "$GW" sts assume-role --role-arn arn:aws:iam::111111111111:role/EksViewer --role-session-name m4-test)
V_AK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Credentials"]["AccessKeyId"])' <<<"$ASSUME_JSON")
V_SK=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Credentials"]["SecretAccessKey"])' <<<"$ASSUME_JSON")
V_ST=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["Credentials"]["SessionToken"])' <<<"$ASSUME_JSON")

if AWS_ACCESS_KEY_ID="$V_AK" AWS_SECRET_ACCESS_KEY="$V_SK" AWS_SESSION_TOKEN="$V_ST" KUBECONFIG="$KC_TMP" kubectl get nodes >/dev/null 2>&1; then
  echo "FAIL: expected EksViewer denied before Access Entry" >&2
  exit 1
fi
aws --endpoint-url "$GW" eks create-access-entry --cluster-name demo-eks --principal-arn arn:aws:iam::111111111111:role/EksViewer >/dev/null
aws --endpoint-url "$GW" eks associate-access-policy --cluster-name demo-eks --principal-arn arn:aws:iam::111111111111:role/EksViewer \
  --policy-arn arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy --access-scope type=cluster >/dev/null
sleep 3
V_NODES=$(AWS_ACCESS_KEY_ID="$V_AK" AWS_SECRET_ACCESS_KEY="$V_SK" AWS_SESSION_TOKEN="$V_ST" KUBECONFIG="$KC_TMP" kubectl get nodes)
grep -q "Ready" <<<"$V_NODES"
echo "[verify-m4] EKS + TokenReview RBAC OK!"

# Restore admin creds and stop sandbox.
export AWS_ACCESS_KEY_ID="$ADMIN_AK" AWS_SECRET_ACCESS_KEY="$ADMIN_SK"
unset AWS_SESSION_TOKEN
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-sandbox"

echo "[verify-m4] --- 4. M4 Arena Smoke Scenarios (FAIL -> real AWS CLI fix -> PASS) ---"
run_check_expect() {
  local want="$1" tries="${2:-1}"
  local ok="False" out=""
  for _ in $(seq 1 "$tries"); do
    out=$(curl -fsS -X POST "$PORTAL/api/arena/sessions/current/check")
    ok=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["all_passed"])' <<<"$out")
    if [ "$ok" = "$want" ]; then
      return 0
    fi
    sleep 1
  done
  echo "FAIL: expected all_passed=$want, got: $out" >&2
  exit 1
}

# Scenario 1: m4-ecr-private-vpce-pull
echo "[verify-m4] Scenario: m4-ecr-private-vpce-pull"
S1=$(curl -fsS -X POST -H 'Content-Type: application/json' -d '{"scenario_id":"m4-ecr-private-vpce-pull"}' "$PORTAL/api/arena/sessions")
eval "$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$S1")"
export AWS_ENDPOINT_URL AWS_DEFAULT_REGION AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
run_check_expect "False" 1
S1_VPC=$(aws --endpoint-url "$GW" ec2 describe-vpcs --query 'Vpcs[0].VpcId' --output text)
S1_SUB=$(aws --endpoint-url "$GW" ec2 describe-subnets --query 'Subnets[0].SubnetId' --output text)
aws --endpoint-url "$GW" ec2 create-vpc-endpoint --vpc-id "$S1_VPC" --vpc-endpoint-type Interface --service-name com.amazonaws.us-east-1.ecr.api --subnet-ids "$S1_SUB" --private-dns-enabled >/dev/null
aws --endpoint-url "$GW" ec2 create-vpc-endpoint --vpc-id "$S1_VPC" --vpc-endpoint-type Interface --service-name com.amazonaws.us-east-1.ecr.dkr --subnet-ids "$S1_SUB" --private-dns-enabled >/dev/null
aws --endpoint-url "$GW" ecr delete-repository-policy --repository-name app/backend >/dev/null
run_check_expect "True" 5
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-m4-ecr-private-vpce-pull"

# Scenario 2: m4-ecs-alb-task-health
echo "[verify-m4] Scenario: m4-ecs-alb-task-health"
S2=$(curl -fsS -X POST -H 'Content-Type: application/json' -d '{"scenario_id":"m4-ecs-alb-task-health"}' "$PORTAL/api/arena/sessions")
eval "$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$S2")"
export AWS_ENDPOINT_URL AWS_DEFAULT_REGION AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
run_check_expect "False" 1
S2_SG=$(aws --endpoint-url "$GW" ec2 describe-security-groups --filters Name=group-name,Values=ecs-web-sg --query 'SecurityGroups[0].GroupId' --output text)
aws --endpoint-url "$GW" ec2 authorize-security-group-ingress --group-id "$S2_SG" --protocol tcp --port 80 --cidr 0.0.0.0/0 >/dev/null
run_check_expect "True" 20
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-m4-ecs-alb-task-health"

# Scenario 3: m4-eks-access-entry-rbac
echo "[verify-m4] Scenario: m4-eks-access-entry-rbac"
S3=$(curl -fsS -X POST -H 'Content-Type: application/json' -d '{"scenario_id":"m4-eks-access-entry-rbac"}' "$PORTAL/api/arena/sessions")
eval "$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$S3")"
export AWS_ENDPOINT_URL AWS_DEFAULT_REGION AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY
run_check_expect "False" 1
aws --endpoint-url "$GW" eks create-access-entry --cluster-name eks-rbac-lab --principal-arn arn:aws:iam::111111111111:role/EksOperator >/dev/null
aws --endpoint-url "$GW" eks associate-access-policy --cluster-name eks-rbac-lab --principal-arn arn:aws:iam::111111111111:role/EksOperator \
  --policy-arn arn:aws:eks::aws:cluster-access-policy/AmazonEKSClusterAdminPolicy --access-scope type=cluster >/dev/null
run_check_expect "True" 5
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
assert_zero_leaks "after-m4-eks-access-entry-rbac"

echo "[verify-m4] ALL MILESTONE 4 CHECKS PASSED!"
