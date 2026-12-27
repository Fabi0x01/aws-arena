#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"

PACK_ID=""
cleanup() {
  curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
  if [ -n "$PACK_ID" ]; then
    curl -fsS -X DELETE "$PORTAL/api/arena/studio/scenarios/$PACK_ID" >/dev/null 2>&1 || true
  fi
  curl -fsS -X POST -H 'Content-Type: application/json' -d '{"card_id":"fc-saa-01"}' "$PORTAL/api/arena/study/reset" >/dev/null 2>&1 || true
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

echo "[verify-m15] Building and starting aws-arena-core..."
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

curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true

echo "[verify-m15] --- 1. Scenario Bank Count & Track Coverage (80+, >=20/track) ---"
curl -fsS "$PORTAL/api/arena/scenarios" | python3 -c '
import json, sys
d = json.load(sys.stdin)
sc = d["scenarios"]
print(f"Loaded scenarios: {len(sc)}")
assert len(sc) >= 80, f"expected >=80 scenarios, got {len(sc)}"
tracks = {}
for s in sc:
    for t in s.get("cert_tracks", []):
        tracks[t] = tracks.get(t, 0) + 1
print("Tracks:", dict(sorted(tracks.items())))
for t in ["SAA-C03", "SOA-C02", "DVA-C02", "SAP-C02", "SCS-C02", "ANS-C01"]:
    assert tracks.get(t, 0) >= 20, f"track {t} has <20 scenarios ({tracks.get(t, 0)})"
'

echo "[verify-m15] --- 2. Live Prove-Out for ALL 32 M15 scenarios ---"
FAILS=0
TOTAL=0
for f in "$ROOT"/scenarios/m15/*.yaml; do
  TOTAL=$((TOTAL + 1))
  name="$(basename "$f" .yaml)"
  printf "  [%2d] proveout %-44s ... " "$TOTAL" "$name"
  payload=$(python3 -c 'import json,sys; print(json.dumps({"yaml_text": open(sys.argv[1]).read()}))' "$f")
  resp=$(curl -sS -X POST -H 'Content-Type: application/json' -d "$payload" "$PORTAL/api/arena/studio/proveout")
  if python3 -c '
import json, sys
r = json.load(sys.stdin)
if r.get("passed") is True:
    print("PASS (%sms)" % r.get("duration_ms"))
    sys.exit(0)
print("FAIL: err=%s valid=%s setup=%s broken=%s sol=%s fixed=%s init=%s final=%s" % (
    r.get("error"), r.get("valid_static"), r.get("setup_ok"),
    r.get("broken_verified"), r.get("solution_ok"), r.get("fixed_verified"),
    r.get("initial_checks"), r.get("final_checks")))
sys.exit(1)
' <<<"$resp"; then
    :
  else
    FAILS=$((FAILS + 1))
  fi
done
if [ "$FAILS" -ne 0 ]; then
  echo "FAIL: $FAILS/$TOTAL M15 scenario prove-outs failed!" >&2
  exit 1
fi
assert_zero_leaks "after-m15-proveouts"

echo "[verify-m15] --- 3. Study Guides & FSRS Spaced Repetition ---"
curl -fsS "$PORTAL/api/arena/study/guides" | python3 -c '
import json, sys
gs = json.load(sys.stdin)["guides"]
assert len(gs) == 6, len(gs)
print(f"Study guides OK: {len(gs)} tracks")
'
curl -fsS -X POST -H 'Content-Type: application/json' -d '{"card_id":"fc-saa-01"}' "$PORTAL/api/arena/study/reset" >/dev/null
Q1=$(curl -fsS "$PORTAL/api/arena/study/queue?track=SAA-C03")
python3 -c 'import json,sys; d=json.load(sys.stdin); assert len(d["items"])==12 and d["stats"]["due_count"]==12, d["stats"]' <<<"$Q1"
REV=$(curl -fsS -X POST -H 'Content-Type: application/json' -d '{"card_id":"fc-saa-01","rating":3}' "$PORTAL/api/arena/study/review")
python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["card"]["reps"]==1 and r["card"]["state"]=="review" and r["stats"]["due_count"]==11, r; print("FSRS review OK:", r["interval_label"])' <<<"$REV"
curl -fsS -X POST -H 'Content-Type: application/json' -d '{"card_id":"fc-saa-01"}' "$PORTAL/api/arena/study/reset" >/dev/null

echo "[verify-m15] --- 4. Timed Exam Simulator (Anti-Cheat, Grading, 409 Dup Submit) ---"
curl -fsS "$PORTAL/api/arena/exams/tracks" | python3 -c 'import json,sys; t=json.load(sys.stdin)["tracks"]; assert len(t)==6, len(t)'
START=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"track":"SCS-C02","mode":"timed","question_count":6,"time_limit_minutes":10}' \
  "$PORTAL/api/arena/exams/start")
EX_ID=$(python3 -c '
import json, sys
raw = sys.stdin.read()
assert "correct_index" not in raw and "explanation" not in raw, "answer key leaked!"
d = json.loads(raw)
assert len(d["questions"]) == 6
print(d["attempt"]["id"])
' <<<"$START")
SUB=$(curl -fsS -X POST -H 'Content-Type: application/json' -d '{"answers":{}}' "$PORTAL/api/arena/exams/$EX_ID/submit")
python3 -c '
import json, sys
d = json.load(sys.stdin)
assert d["attempt"]["status"] == "submitted"
assert len(d["graded_questions"]) == 6
assert len(d["domain_scores"]) > 0
print("Exam submit OK:", d["attempt"]["score_percent"], "%")
' <<<"$SUB"
DUP_CODE=$(curl -sS -o /dev/null -w "%{http_code}" -X POST -H 'Content-Type: application/json' -d '{"answers":{}}' "$PORTAL/api/arena/exams/$EX_ID/submit")
if [ "$DUP_CODE" != "409" ]; then
  echo "FAIL: expected 409 on duplicate submit, got $DUP_CODE" >&2
  exit 1
fi
curl -fsS "$PORTAL/api/arena/exams/$EX_ID" | python3 -c 'import json,sys; d=json.load(sys.stdin); assert "explanation" in json.dumps(d)'
echo "Exam Simulator anti-cheat + grading + 409 OK!"

echo "[verify-m15] --- 5. Scenario Pack Import / Export ---"
EXP=$(curl -fsS "$PORTAL/api/arena/packs/export?scope=curated&track=ANS-C01&format=yaml")
python3 -c 'import sys; t=sys.stdin.read(); assert "aws-arena/pack/v1" in t, t[:200]' <<<"$EXP"
OV_CODE=$(python3 -c 'import json,sys; print(json.dumps({"format":"yaml","content":sys.stdin.read(),"overwrite":True}))' <<<"$EXP" \
  | curl -sS -o /dev/null -w "%{http_code}" -X POST -H 'Content-Type: application/json' -d @- "$PORTAL/api/arena/packs/import")
if [ "$OV_CODE" != "400" ]; then
  echo "FAIL: expected 400 rejecting curated overwrite, got $OV_CODE" >&2
  exit 1
fi
PACK_ID="m15-verify-pack-demo"
SAMPLE_YAML="id: $PACK_ID
title: M15 Pack Smoke Test
domain: Storage
difficulty: easy
cert_tracks: [SAA-C03]
summary: Smoke test import
briefing: Verify bucket exists.
hints: [Create bucket]
setup_steps:
  - id: b1
    type: aws.call
    service: s3
    action: CreateBucket
    params: { Bucket: m15-pack-smoke-bkt }
solution_steps:
  - id: b2
    type: aws.call
    service: s3
    action: PutBucketVersioning
    params: { Bucket: m15-pack-smoke-bkt, Status: Enabled }
checks:
  - id: c1
    label: Bucket exists
    type: aws_resource_assert
    params: { kind: s3_bucket, name: m15-pack-smoke-bkt }
"
DRY_PAYLOAD=$(python3 -c 'import json,sys; print(json.dumps({"format":"yaml","content":sys.argv[1],"dry_run":True}))' "$SAMPLE_YAML")
DRY_RESP=$(curl -fsS -X POST -H 'Content-Type: application/json' -d "$DRY_PAYLOAD" "$PORTAL/api/arena/packs/import")
python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["dry_run"] is True and r["imported"]==["m15-verify-pack-demo"], r' <<<"$DRY_RESP"
IMP_PAYLOAD=$(python3 -c 'import json,sys; print(json.dumps({"format":"yaml","content":sys.argv[1],"dry_run":False}))' "$SAMPLE_YAML")
IMP_RESP=$(curl -fsS -X POST -H 'Content-Type: application/json' -d "$IMP_PAYLOAD" "$PORTAL/api/arena/packs/import")
python3 -c 'import json,sys; r=json.load(sys.stdin); assert r["imported"]==["m15-verify-pack-demo"], r' <<<"$IMP_RESP"
curl -fsS -X DELETE "$PORTAL/api/arena/studio/scenarios/$PACK_ID" >/dev/null
PACK_ID=""
echo "Scenario Pack export/import guards + lifecycle OK!"

assert_zero_leaks "final"
echo "[verify-m15] ALL MILESTONE 15 CHECKS PASSED!"
