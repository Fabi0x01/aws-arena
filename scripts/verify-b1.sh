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

echo "[B1] Checking honest service tiers in registry/capabilities.yaml..."
python3 - <<'PY' "$ROOT/registry/capabilities.yaml"
import sys
expected_tiers = {
    "rds": "docker-dataplane",
    "elasticache": "docker-dataplane",
    "redshift": "docker-dataplane",
    "es": "go-authoritative",
    "kafka": "go-authoritative",
    "mq": "go-authoritative",
    "batch": "go-authoritative",
    "codebuild": "go-authoritative",
    "codepipeline": "go-authoritative",
    "codedeploy": "go-authoritative",
    "appsync": "go-authoritative",
    "pipes": "go-authoritative",
    "backup": "go-authoritative",
    "config": "go-authoritative",
    "guardduty": "go-authoritative",
    "route53resolver": "go-authoritative",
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
for sid, want in sorted(expected_tiers.items()):
    tier = svc_tiers.get(sid)
    assert tier == want, f"{sid}: expected {want}, got {tier}"
assert "PutUserPermissionsBoundary" in ops["iam"]
assert "DeleteUserPermissionsBoundary" in ops["iam"]
assert "DescribeStandards" in ops["securityhub"]
assert "GetResourceShareInvitations" in ops["ram"]
print("registry/capabilities.yaml B1 assertions PASS")
PY

echo "[B1] PASS"
