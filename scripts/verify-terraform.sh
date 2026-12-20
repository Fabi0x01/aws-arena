#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PORTAL="http://127.0.0.1:8080"
GW="http://127.0.0.1:4566"
TF_BIN="${ARENA_TERRAFORM_BIN:-}"
if [ -z "$TF_BIN" ]; then
  if command -v tofu >/dev/null 2>&1; then
    TF_BIN="tofu"
  elif command -v terraform >/dev/null 2>&1; then
    TF_BIN="terraform"
  else
    echo "[verify-terraform] SKIP: neither tofu nor terraform installed"
    exit 0
  fi
fi

WORKDIR="$(mktemp -d /tmp/arena-tf-verify.XXXXXX)"
cleanup() {
  rm -rf "$WORKDIR"
  curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
}
trap cleanup EXIT

echo "[verify-terraform] Starting sandbox session for $TF_BIN..."
curl -fsS -X DELETE "$PORTAL/api/arena/sessions/current" >/dev/null 2>&1 || true
START_JSON=$(curl -fsS -X POST -H 'Content-Type: application/json' \
  -d '{"account_id":"111111111111","air_gapped":false,"regions":["us-east-1"]}' \
  "$PORTAL/api/arena/sessions")
CLI_ENV=$(python3 -c 'import json,sys; print(json.load(sys.stdin)["cli_env"])' <<<"$START_JSON")
unset AWS_SESSION_TOKEN
while IFS= read -r kv; do
  case "$kv" in
    AWS_*=*)
      k="${kv%%=*}"
      v="${kv#*=}"
      export "$k=$v"
      ;;
  esac
done < <(python3 -c '
import shlex, sys
for tok in shlex.split(sys.stdin.read()):
    if tok.startswith("AWS_") and "=" in tok:
        print(tok)
' <<<"$CLI_ENV")

cp "$ROOT/docs/terraform-example/main.tf" "$WORKDIR/main.tf"
export TF_PLUGIN_CACHE_DIR="${TF_PLUGIN_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/aws-arena-tf-plugins}"
mkdir -p "$TF_PLUGIN_CACHE_DIR"
export TF_IN_AUTOMATION=1 CHECKPOINT_DISABLE=1
export TF_VAR_endpoint_url="$GW"
export TF_VAR_access_key="$AWS_ACCESS_KEY_ID"
export TF_VAR_secret_key="$AWS_SECRET_ACCESS_KEY"

echo "[verify-terraform] init -> apply -> plan (0 drift) -> destroy..."
(cd "$WORKDIR" && "$TF_BIN" init -input=false -no-color >/dev/null)
(cd "$WORKDIR" && "$TF_BIN" apply -auto-approve -input=false -no-color >/dev/null)
(cd "$WORKDIR" && "$TF_BIN" plan -detailed-exitcode -input=false -no-color >/dev/null)
(cd "$WORKDIR" && "$TF_BIN" destroy -auto-approve -input=false -no-color >/dev/null)

echo "[verify-terraform] PASS: init/apply/plan(0 drift)/destroy succeeded with $TF_BIN!"
