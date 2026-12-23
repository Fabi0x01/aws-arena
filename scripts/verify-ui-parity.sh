#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
CONSOLE_DIR="$REPO_ROOT/apps/console-web"
PAGES_DIR="$CONSOLE_DIR/src/pages"
COMPONENTS_DIR="$CONSOLE_DIR/src/components"

fail=0

echo "==> 1. Checking zero legacy useResourceCollection usage outside ResourceTable.tsx"
legacy_hits=$(grep -rn "useResourceCollection" "$PAGES_DIR" "$COMPONENTS_DIR" \
  --exclude="ResourceTable.tsx" || true)
if [[ -n "$legacy_hits" ]]; then
  echo "FAIL: Found remaining useResourceCollection references:"
  echo "$legacy_hits"
  fail=1
else
  echo "OK: Zero legacy useResourceCollection usage in pages/ and components/ (excluding ResourceTable.tsx)."
fi

echo "==> 2. Checking all service pages import useAwsCollection and AwsInfoLink"
excluded_pages="HomePage.tsx AccessPortalPage.tsx UnifiedSettingsPage.tsx"
page_count=0
missing_collection=()
missing_info=()

for file in "$PAGES_DIR"/*.tsx; do
  base="$(basename "$file")"
  if [[ " $excluded_pages " == *" $base "* ]]; then
    continue
  fi
  page_count=$((page_count + 1))
  if ! grep -q "useAwsCollection" "$file"; then
    missing_collection+=("$base")
  fi
  if ! grep -q "AwsInfoLink" "$file"; then
    missing_info+=("$base")
  fi
done

echo "Audited $page_count service pages."
if [[ ${#missing_collection[@]} -gt 0 ]]; then
  echo "FAIL: Pages missing useAwsCollection (${#missing_collection[@]}): ${missing_collection[*]}"
  fail=1
else
  echo "OK: All $page_count service pages use useAwsCollection."
fi

if [[ ${#missing_info[@]} -gt 0 ]]; then
  echo "FAIL: Pages missing AwsInfoLink (${#missing_info[@]}): ${missing_info[*]}"
  fail=1
else
  echo "OK: All $page_count service pages include AwsInfoLink."
fi

echo "==> 2b. Checking AwsInfoLink service keys exist in helpContent.ts"
missing_topics=$(python3 - "$PAGES_DIR" "$CONSOLE_DIR/src/helpContent.ts" <<'PY'
import glob, os, re, sys
pages_dir, help_file = sys.argv[1], sys.argv[2]
help_src = open(help_file, encoding="utf-8").read()
services_in_help = set(re.findall(r'^\s*"?([a-z0-9-]+)(?:/[^"]*)?"?\s*:', help_src, re.M))
missing = []
for path in sorted(glob.glob(os.path.join(pages_dir, "**", "*.tsx"), recursive=True)):
    src = open(path, encoding="utf-8").read()
    for m in re.finditer(r'<AwsInfoLink[^>]*\bservice="([^"]+)"', src):
        svc = m.group(1)
        if svc not in services_in_help:
            missing.append(f"{os.path.relpath(path, pages_dir)}: {svc}")
for item in missing:
    print(item)
PY
)
if [[ -n "$missing_topics" ]]; then
  echo "FAIL: AwsInfoLink service keys missing in helpContent.ts:"
  echo "$missing_topics"
  fail=1
else
  echo "OK: All AwsInfoLink service keys exist in helpContent.ts."
fi

echo "==> 2c. Checking zero simulator-internal copy leaks in pages/"
leak_hits=$(python3 - "$PAGES_DIR" <<'PY'
import glob, os, re, sys
pages_dir = sys.argv[1]
pat = re.compile(r'\b(Floci|floci-duck|Go control plane|native Go Cedar|embedded Go MQTT|SQLite fallback|Go DataSync)\b', re.I)
hits = []
for path in sorted(glob.glob(os.path.join(pages_dir, "**", "*.tsx"), recursive=True)):
    for i, line in enumerate(open(path, encoding="utf-8"), 1):
        stripped = line.strip()
        if stripped.startswith("//") or stripped.startswith("/*") or stripped.startswith("*"):
            continue
        if pat.search(line):
            hits.append(f"{os.path.relpath(path, pages_dir)}:{i}: {stripped}")
for h in hits:
    print(h)
PY
)
if [[ -n "$leak_hits" ]]; then
  echo "FAIL: Found simulator-internal copy leaks in pages/:"
  echo "$leak_hits"
  fail=1
else
  echo "OK: Zero simulator-internal copy leaks in pages/."
fi

if [[ $fail -ne 0 ]]; then
  echo "Parity audit failed before running typecheck/tests/build."
  exit 1
fi

echo "==> 3. Running TypeScript check (tsc --noEmit)"
(cd "$CONSOLE_DIR" && npx tsc --noEmit)

echo "==> 4. Running Vitest suite"
(cd "$CONSOLE_DIR" && NODE_OPTIONS="--no-experimental-webstorage" npm test)

echo "==> 5. Running production build"
(cd "$CONSOLE_DIR" && npm run build)

echo "==> ALL AWS CONSOLE PARITY CHECKS PASSED ($page_count/$page_count service pages)!"
