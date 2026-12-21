#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT/backend"

echo "[B1] Running targeted Go -race tests across all B1 packages..."
go test -count=1 -race \
  ./internal/elbv2/... \
  ./internal/route53/... \
  ./internal/iam/... \
  ./internal/sts/... \
  ./internal/terminal/... \
  ./internal/ec2cp/... \
  ./internal/reconciler/... \
  ./internal/resgroups/... \
  ./internal/lambda/... \
  ./internal/bridge/... \
  ./internal/securityhub/... \
  ./internal/billing/... \
  ./internal/gateway/... \
  ./internal/doctor/... \
  ./internal/registry/...

echo "[B1] Building pure-Go binaries (CGO_ENABLED=0)..."
CGO_ENABLED=0 go build ./...

echo "[B1] Checking honest emulator-controlplane tiers in registry/capabilities.yaml..."
python3 - <<'PY' "$ROOT/registry/capabilities.yaml"
import sys
expected_cp = {
    "rds", "elasticache", "redshift", "es", "kafka", "mq", "batch",
    "codebuild", "codepipeline", "codedeploy", "appsync", "pipes",
    "backup", "config", "guardduty", "route53resolver",
}
svc_tiers = {}
ops = {}
cur = None
with open(sys.argv[1]) as f:
    for line in f:
        s = line.strip()
        if line.startswith("  - id: "):
            cur = s.split(": ", 1)[1].strip()
            ops[cur] = set()
        elif line.startswith("    tier: ") and cur is not None:
            svc_tiers[cur] = s.split(": ", 1)[1].strip()
        elif s.startswith("- { name: ") and cur is not None:
            name = s.split("name: ", 1)[1].split(",", 1)[0].strip()
            ops[cur].add(name)
for sid in sorted(expected_cp):
    tier = svc_tiers.get(sid)
    assert tier == "emulator-controlplane", f"{sid}: expected emulator-controlplane, got {tier}"
assert "PutUserPermissionsBoundary" in ops["iam"]
assert "DeleteUserPermissionsBoundary" in ops["iam"]
assert "DescribeStandards" in ops["securityhub"]
assert "GetResourceShareInvitations" in ops["ram"]
print("registry/capabilities.yaml B1 assertions PASS")
PY

echo "[B1] Checking zero overlap with frontend/scenario/study paths..."
CHANGED="$(git -C "$ROOT" diff --name-only main)"
if echo "$CHANGED" | grep -qE '^(apps/console-web/|apps/arena-web/|docs/aws-ui-specs/|scenarios/|backend/internal/study/)'; then
  echo "ERROR: Forbidden path modified in B1 branch:"
  echo "$CHANGED" | grep -E '^(apps/console-web/|apps/arena-web/|docs/aws-ui-specs/|scenarios/|backend/internal/study/)'
  exit 1
fi

echo "[B1] PASS"
