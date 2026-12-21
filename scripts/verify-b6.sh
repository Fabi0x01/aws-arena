#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "[verify-b6] 1. Checking zero overlap with forbidden paths vs merge-base..."
BASE="$(git merge-base HEAD main)"
OVERLAP="$(git diff --name-only "$BASE" -- apps/console-web/ apps/arena-web/ docs/aws-ui-specs/ scenarios/ backend/internal/study/)"
if [[ -n "$OVERLAP" ]]; then
  echo "ERROR: Forbidden files modified vs $BASE:"
  echo "$OVERLAP"
  exit 1
fi

echo "[verify-b6] 2. Checking registry/capabilities.yaml B6 tiers..."
python3 - <<'PY'
import sys

path = "registry/capabilities.yaml"
current = None
tiers = {}
go_targets = {"guardduty", "sso-oidc", "portal.sso", "acm-pca"}
floci_targets = {
    "config", "backup", "cognito-identity", "appconfigdata",
    "accessanalyzer", "network-firewall", "dms",
}
targets = go_targets | floci_targets
with open(path, "r", encoding="utf-8") as f:
    for line in f:
        s = line.strip()
        if s.startswith("- id: "):
            current = s.split("- id: ", 1)[1].strip()
        elif current in targets and s.startswith("tier: ") and current not in tiers:
            tiers[current] = s.split("tier: ", 1)[1].strip()

for svc in sorted(go_targets):
    if tiers.get(svc) != "go-authoritative":
        print(f"ERROR: expected {svc} tier=go-authoritative, got {tiers.get(svc)}")
        sys.exit(1)
for svc in sorted(floci_targets):
    if tiers.get(svc) != "emulator-native-dataplane":
        print(f"ERROR: expected {svc} tier=emulator-native-dataplane, got {tiers.get(svc)}")
        sys.exit(1)
print("OK: B6 registry tiers verified:", len(tiers), "services")
PY

echo "[verify-b6] 3. Building backend with CGO_ENABLED=0..."
(cd backend && CGO_ENABLED=0 go build ./...)

echo "[verify-b6] 4. Running B6 targeted tests..."
(cd backend && go test -count=1 ./internal/db/... ./internal/arena/... ./internal/observability/... ./internal/extraservices/... ./internal/ec2cp/... ./internal/gateway/...)

echo "[verify-b6] PASS"
