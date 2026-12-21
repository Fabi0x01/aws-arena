#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "[verify-b5] 1. Checking zero overlap with forbidden paths vs merge-base..."
BASE="$(git merge-base HEAD main)"
OVERLAP="$(git diff --name-only "$BASE" -- apps/console-web/ apps/arena-web/ docs/aws-ui-specs/ scenarios/ backend/internal/study/)"
if [[ -n "$OVERLAP" ]]; then
  echo "ERROR: Forbidden files modified vs $BASE:"
  echo "$OVERLAP"
  exit 1
fi

echo "[verify-b5] 2. Checking registry/capabilities.yaml B5 tiers..."
python3 - <<'PY'
import sys

path = "registry/capabilities.yaml"
current = None
tiers = {}
targets = {"codecommit", "codebuild", "codepipeline", "codedeploy", "batch", "kafka", "mq", "es", "appsync"}
with open(path, "r", encoding="utf-8") as f:
    for line in f:
        s = line.strip()
        if s.startswith("- id: "):
            current = s.split("- id: ", 1)[1].strip()
        elif current in targets and s.startswith("tier: ") and current not in tiers:
            tiers[current] = s.split("tier: ", 1)[1].strip()

for svc in sorted(targets):
    if tiers.get(svc) != "go-authoritative":
        print(f"ERROR: expected {svc} tier=go-authoritative, got {tiers.get(svc)}")
        sys.exit(1)
print("OK: B5 registry tiers verified:", tiers)
PY

echo "[verify-b5] 3. Building backend with CGO_ENABLED=0..."
(cd backend && CGO_ENABLED=0 go build ./...)

echo "[verify-b5] 4. Running B5 targeted tests..."
(cd backend && go test -count=1 ./internal/db/... ./internal/arena/... ./internal/cicd/... ./internal/heavydata/... ./internal/gateway/...)

echo "[verify-b5] PASS"
