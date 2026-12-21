#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "[verify-b2] 1. Checking zero overlap with forbidden paths vs merge-base..."
BASE="$(git merge-base HEAD main)"
OVERLAP="$(git diff --name-only "$BASE" -- apps/console-web/ apps/arena-web/ docs/aws-ui-specs/ scenarios/ backend/internal/study/)"
if [[ -n "$OVERLAP" ]]; then
  echo "ERROR: Forbidden files modified vs $BASE:"
  echo "$OVERLAP"
  exit 1
fi
UNTRACKED="$(git ls-files --others --exclude-standard -- apps/console-web/ apps/arena-web/ docs/aws-ui-specs/ scenarios/ backend/internal/study/)"
if [[ -n "$UNTRACKED" ]]; then
  echo "ERROR: Forbidden untracked files present:"
  echo "$UNTRACKED"
  exit 1
fi

echo "[verify-b2] 2. Checking registry/capabilities.yaml tiers..."
python3 - <<'PY'
import sys

path = "registry/capabilities.yaml"
current = None
tiers = {}
has_tx_write = False
with open(path, "r", encoding="utf-8") as f:
    for line in f:
        s = line.strip()
        if s.startswith("- id: "):
            current = s.split("- id: ", 1)[1].strip()
        elif current in ("states", "cloudformation", "pipes") and s.startswith("tier: ") and current not in tiers:
            tiers[current] = s.split("tier: ", 1)[1].strip()
        elif current == "dynamodb" and "name: TransactWriteItems" in s:
            has_tx_write = True

for svc in ("states", "cloudformation", "pipes"):
    if tiers.get(svc) != "go-authoritative":
        print(f"ERROR: expected {svc} tier=go-authoritative, got {tiers.get(svc)}")
        sys.exit(1)
if not has_tx_write:
    print("ERROR: dynamodb missing TransactWriteItems in capabilities.yaml")
    sys.exit(1)
print("OK: registry tiers verified:", tiers)
PY

echo "[verify-b2] 3. Building backend with CGO_ENABLED=0..."
(cd backend && CGO_ENABLED=0 go build ./...)

echo "[verify-b2] 4. Running B2 targeted tests..."
(cd backend && go test -count=1 ./internal/db/... ./internal/arena/... ./internal/bridge/... ./internal/pipes/... ./internal/sfn/... ./internal/cfn/... ./internal/gateway/... ./internal/bff/...)

echo "[verify-b2] PASS"
