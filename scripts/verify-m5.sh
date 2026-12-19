#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"

AI_ID=""
cleanup() {
  curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
  if [ -n "$AI_ID" ]; then
    curl -fsS -X DELETE "$PORTAL/api/arena/studio/scenarios/$AI_ID" >/dev/null 2>&1 || true
  fi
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

echo "[verify-m5] Building and starting aws-arena-core..."
"$ROOT/setup.sh" --yes

READY=0
for i in $(seq 1 30); do
  if curl -fsS "$PORTAL/api/arena/scenarios" >/dev/null 2>&1; then
    READY=1
    break
  fi
  sleep 1
done
if [ "$READY" -ne 1 ]; then
  echo "FAIL: aws-arena-core did not become ready within 30s" >&2
  exit 1
fi

SCEN_COUNT=$(curl -fsS "$PORTAL/api/arena/scenarios" | python3 -c 'import json,sys; d=json.load(sys.stdin); print(len(d["scenarios"]))')
echo "[verify-m5] Loaded scenarios: $SCEN_COUNT"
if [ "$SCEN_COUNT" -lt 30 ]; then
  echo "FAIL: expected at least 30 scenarios, got $SCEN_COUNT" >&2
  exit 1
fi

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true

echo "[verify-m5] --- 1. Live Prove-Out for all 17 curated M5 scenarios ---"
for f in "$ROOT"/scenarios/m5/*.yaml; do
  name="$(basename "$f" .yaml)"
  echo -n "  proveout $name ... "
  payload=$(python3 -c 'import json,sys; print(json.dumps({"yaml_text": open(sys.argv[1]).read()}))' "$f")
  resp=$(curl -fsS -X POST -H 'Content-Type: application/json' -d "$payload" "$PORTAL/api/arena/studio/proveout")
  python3 -c 'import json,sys; r=json.load(sys.stdin); assert r.get("passed") is True, r; print("PASS (%sms)" % r.get("duration_ms"))' <<<"$resp"
done
assert_zero_leaks "after-m5-proveouts"

echo "[verify-m5] --- 2. AI Scenario Studio (offline-template) generate -> proveout -> save -> start -> delete ---"
GEN=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"provider":"offline-template","domain":"Security","difficulty":"easy","cert_tracks":["SCS-C02"],"prompt":"M5 Studio Smoke Test"}' \
  "$PORTAL/api/arena/studio/generate")
AI_ID=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["envelope"]["id"])' <<<"$GEN")
AI_YAML=$(python3 -c 'import json,sys; print(json.dumps({"yaml_text": json.load(sys.stdin)["yaml_text"]}))' <<<"$GEN")
PROV=$(curl -fsS -X POST -H 'Content-Type: application/json' -d "$AI_YAML" "$PORTAL/api/arena/studio/proveout")
python3 -c 'import json,sys; r=json.load(sys.stdin); assert r.get("passed") is True, r' <<<"$PROV"
SAVE_PAYLOAD=$(python3 -c 'import json,sys; g=json.load(sys.stdin); print(json.dumps({"yaml_text": g["yaml_text"], "source": "ai-studio"}))' <<<"$GEN")
curl -fsS -X POST -H 'Content-Type: application/json' -d "$SAVE_PAYLOAD" "$PORTAL/api/arena/studio/scenarios" >/dev/null
START_PAYLOAD=$(python3 -c 'import json,sys; print(json.dumps({"scenario_id": sys.argv[1]}))' "$AI_ID")
curl -fsS -X POST -H 'Content-Type: application/json' -d "$START_PAYLOAD" "$PORTAL/api/arena/sessions" >/dev/null
CHK=$(curl -fsS -X POST "$PORTAL/api/arena/sessions/current/check")
python3 -c 'import json,sys; assert json.load(sys.stdin)["all_passed"] is False' <<<"$CHK"
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null
curl -fsS -X DELETE "$PORTAL/api/arena/studio/scenarios/$AI_ID" >/dev/null
AI_ID=""
echo "[verify-m5] AI Studio lifecycle OK ($AI_ID)!"
assert_zero_leaks "after-ai-studio"

echo "[verify-m5] --- 3. Terraform Provider Compatibility Suite ---"
"$ROOT/scripts/verify-terraform.sh"
assert_zero_leaks "after-terraform"

echo "[verify-m5] ALL MILESTONE 5 CHECKS PASSED!"
