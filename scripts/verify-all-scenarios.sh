#!/usr/bin/env bash
set -euo pipefail

# Runs 5-stage Live Prove-Out across ALL curated scenarios under scenarios/.
# Requires a running aws-arena-core instance on http://127.0.0.1:8080 (resets active session).
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BASE_URL="${ARENA_BASE_URL:-http://127.0.0.1:8080}"

python3 - "$ROOT/scenarios" "$BASE_URL" <<'PY'
import glob, json, os, sys, urllib.error, urllib.request

scen_root, base_url = sys.argv[1], sys.argv[2].rstrip("/")
files = sorted(glob.glob(os.path.join(scen_root, "**", "*.yaml"), recursive=True))
if not files:
    print("No scenario YAML files found", file=sys.stderr)
    sys.exit(1)

passed, failed = 0, []
for fp in files:
    rel = os.path.relpath(fp, os.path.dirname(scen_root))
    with open(fp, encoding="utf-8") as f:
        yaml_text = f.read()
    req = urllib.request.Request(
        f"{base_url}/api/arena/studio/proveout",
        data=json.dumps({"yaml_text": yaml_text}).encode("utf-8"),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    try:
        with urllib.request.urlopen(req, timeout=300) as resp:
            data = json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        msg = e.read().decode("utf-8", errors="replace")[:300]
        print(f"FAIL {rel}: HTTP {e.code}: {msg}", flush=True)
        failed.append((rel, msg))
        continue
    except Exception as e:
        print(f"FAIL {rel}: {e}", flush=True)
        failed.append((rel, str(e)))
        continue

    ok = data.get("passed") is True or (
        data.get("valid_static")
        and data.get("setup_ok")
        and data.get("broken_verified")
        and data.get("solution_ok")
        and data.get("fixed_verified")
    )
    if ok:
        passed += 1
        print(f"PASS {rel}", flush=True)
    else:
        detail = json.dumps(data)[:400]
        print(f"FAIL {rel}: {detail}", flush=True)
        failed.append((rel, detail))

print(f"\nALL-SCENARIOS PROVE-OUT: {passed}/{len(files)} passed", flush=True)
if failed:
    sys.exit(1)
PY
