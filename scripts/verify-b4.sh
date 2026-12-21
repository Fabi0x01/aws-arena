#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "[verify-b4] 1. Checking zero overlap with forbidden paths vs merge-base..."
BASE="$(git merge-base HEAD main)"
OVERLAP="$(git diff --name-only "$BASE" -- apps/console-web/ apps/arena-web/ docs/aws-ui-specs/ scenarios/ backend/internal/study/)"
if [[ -n "$OVERLAP" ]]; then
  echo "ERROR: Forbidden files modified vs $BASE:"
  echo "$OVERLAP"
  exit 1
fi

echo "[verify-b4] 2. Checking registry/capabilities.yaml B4 entries..."
python3 - <<'PY'
import sys

path = "registry/capabilities.yaml"
text = open(path, "r", encoding="utf-8").read()
required = [
    "- id: servicediscovery",
    "GetSampledRequests",
    "StartLifecyclePolicyPreview",
]
for needle in required:
    if needle not in text:
        print(f"ERROR: missing {needle!r} in {path}")
        sys.exit(1)
print("OK: B4 registry entries verified")
PY

echo "[verify-b4] 3. Building backend with CGO_ENABLED=0..."
(cd backend && CGO_ENABLED=0 go build ./...)

echo "[verify-b4] 4. Running B4 targeted tests..."
(cd backend && go test -count=1 ./internal/db/... ./internal/arena/... ./internal/edge/... ./internal/wafassoc/... ./internal/lambda/... ./internal/eks/... ./internal/ecs/... ./internal/cloudmap/... ./internal/ecr/...)

echo "[verify-b4] PASS"
