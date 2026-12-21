#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "[verify-b3] 1. Checking zero overlap with forbidden paths vs merge-base..."
BASE="$(git merge-base HEAD main)"
OVERLAP="$(git diff --name-only "$BASE" -- apps/console-web/ apps/arena-web/ docs/aws-ui-specs/ scenarios/ backend/internal/study/)"
if [[ -n "$OVERLAP" ]]; then
  echo "ERROR: Forbidden files modified vs $BASE:"
  echo "$OVERLAP"
  exit 1
fi

echo "[verify-b3] 2. Checking registry/capabilities.yaml tiers..."
python3 - <<'PY'
import sys

path = "registry/capabilities.yaml"
current = None
tiers = {}
with open(path, "r", encoding="utf-8") as f:
    for line in f:
        s = line.strip()
        if s.startswith("- id: "):
            current = s.split("- id: ", 1)[1].strip()
        elif current in ("rds", "elasticache", "redshift", "redshift-data") and s.startswith("tier: ") and current not in tiers:
            tiers[current] = s.split("tier: ", 1)[1].strip()

for svc in ("rds", "elasticache", "redshift", "redshift-data"):
    if tiers.get(svc) != "docker-dataplane":
        print(f"ERROR: expected {svc} tier=docker-dataplane, got {tiers.get(svc)}")
        sys.exit(1)
print("OK: registry tiers verified:", tiers)
PY

echo "[verify-b3] 3. Building backend with CGO_ENABLED=0..."
(cd backend && CGO_ENABLED=0 go build ./...)

echo "[verify-b3] 4. Running B3 targeted tests..."
(cd backend && go test -count=1 ./internal/db/... ./internal/arena/... ./internal/rds/... ./internal/elasticache/... ./internal/redshift/... ./internal/securityhub/... ./internal/billing/... ./internal/bff/... ./internal/gateway/...)

echo "[verify-b3] PASS"
