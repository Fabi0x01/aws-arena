#!/usr/bin/env bash
set -euo pipefail

YES=0
CHECK_ONLY=0
PREBUILT=0
MODE="start"
for arg in "$@"; do
  case "$arg" in
    --yes|-y) YES=1 ;;
    --check) CHECK_ONLY=1 ;;
    --prebuilt) PREBUILT=1 ;;
    --stop) MODE="stop" ;;
    --status) MODE="status" ;;
    --help|-h)
      echo "Usage: ./setup.sh [--check] [--prebuilt] [--yes] [--status] [--stop]"
      echo "  --check     Audit prerequisites only without building or launching containers"
      echo "  --prebuilt  Pull prebuilt images from GHCR (ARENA_IMAGE_REGISTRY / ARENA_IMAGE_TAG) instead of building locally"
      echo "  --yes       Skip interactive confirmation prompt"
      echo "  --status    Show aws-arena-core and labeled resource counts"
      echo "  --stop      Stop active session, remove aws-arena-core, and verify clean state"
      exit 0
      ;;
    *) echo "Unknown flag: $arg" >&2; exit 2 ;;
  esac
done

ROOT="$(cd "$(dirname "$0")" && pwd)"

detect_platform() {
  local uname_s
  uname_s="$(uname -s 2>/dev/null || echo unknown)"
  if [ "$uname_s" = "Darwin" ]; then
    local ctx
    ctx="$(docker context show 2>/dev/null || echo default)"
    echo "macOS (docker context: $ctx)"
  elif grep -qi microsoft /proc/version 2>/dev/null; then
    echo "Linux/WSL2"
  else
    echo "$uname_s"
  fi
}

if [ "$MODE" = "status" ]; then
  echo "[aws-arena] Platform: $(detect_platform)"
  if docker ps --filter name=^/aws-arena-core$ --format '{{.Status}}' | grep -q .; then
    echo "  aws-arena-core: RUNNING ($(docker ps --filter name=^/aws-arena-core$ --format '{{.Status}}'))"
  else
    echo "  aws-arena-core: STOPPED"
  fi
  ctrs=$(docker ps -aq --filter label=aws-arena.session | wc -l | tr -d ' ')
  nets=$(docker network ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
  vols=$(docker volume ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
  kinds=$(kind get clusters 2>/dev/null | grep -c '^arena-' || true)
  echo "  session resources: containers=$ctrs networks=$nets volumes=$vols kind_clusters=$kinds"
  exit 0
fi

if [ "$MODE" = "stop" ]; then
  echo "[aws-arena] Stopping active session and aws-arena-core..."
  persistent_preserved=0
  curr_resp="$(curl -sS -w "\n%{http_code}" "http://127.0.0.1:8080/api/arena/sessions/current" 2>/dev/null || true)"
  curr_code="$(printf '%s\n' "$curr_resp" | tail -n1)"
  curr_body="$(printf '%s\n' "$curr_resp" | sed '$d')"
  if [ "$curr_code" = "404" ] || [ "$curr_code" = "204" ]; then
    : # no active session
  elif [ "$curr_code" = "200" ] && [ -n "$curr_body" ]; then
    if printf '%s' "$curr_body" | grep -qE '"session"[[:space:]]*:[[:space:]]*null'; then
      : # no active session
    elif printf '%s' "$curr_body" | grep -qE '"persistent"[[:space:]]*:[[:space:]]*true'; then
      echo "[aws-arena] Active session is persistent; pausing instead of destroying..."
      if ! curl -fsS -X POST "http://127.0.0.1:8080/api/arena/sessions/current/pause" >/dev/null 2>&1; then
        echo "[aws-arena] WARN: failed to pause active persistent session before stopping core." >&2
      fi
      persistent_preserved=1
    elif printf '%s' "$curr_body" | grep -qE '"id"[[:space:]]*:[[:space:]]*"[^"]+"' && printf '%s' "$curr_body" | grep -qE '"persistent"[[:space:]]*:[[:space:]]*false'; then
      if ! curl -fsS -X DELETE "http://127.0.0.1:8080/api/arena/sessions/current" >/dev/null 2>&1; then
        echo "[aws-arena] WARN: failed to stop active ephemeral session." >&2
      fi
    else
      echo "[aws-arena] WARN: unable to verify active session persistence from response; skipping DELETE." >&2
      persistent_preserved=1
    fi
  else
    echo "[aws-arena] WARN: unable to query active session (HTTP ${curr_code:-unreachable}); skipping DELETE." >&2
    persistent_preserved=1
  fi
  pers_unknown=0
  pers_resp="$(curl -sS -w "\n%{http_code}" "http://127.0.0.1:8080/api/arena/sessions/persistent" 2>/dev/null || true)"
  pers_code="$(printf '%s\n' "$pers_resp" | tail -n1)"
  pers_body="$(printf '%s\n' "$pers_resp" | sed '$d')"
  if [ "$pers_code" = "200" ]; then
    if [ "$persistent_preserved" -eq 0 ] && printf '%s' "$pers_body" | grep -qE '"persistent"[[:space:]]*:[[:space:]]*true'; then
      persistent_preserved=1
    fi
  elif [ "$pers_code" = "000" ] || [ -z "$pers_code" ]; then
    echo "[aws-arena] WARN: unable to query persistent sessions (core unreachable); persistent sandboxes may exist on disk." >&2
    pers_unknown=1
  elif [ "$pers_code" != "404" ]; then
    echo "[aws-arena] WARN: unable to query persistent sessions (HTTP $pers_code)." >&2
    pers_unknown=1
  fi
  docker stop -t 15 aws-arena-core >/dev/null 2>&1 || true
  docker rm -f aws-arena-core >/dev/null 2>&1 || true
  ctrs=$(docker ps -aq --filter label=aws-arena.session | wc -l | tr -d ' ')
  nets=$(docker network ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
  vols=$(docker volume ls -q --filter label=aws-arena.session | wc -l | tr -d ' ')
  kinds=$(kind get clusters 2>/dev/null | grep -c '^arena-' || true)
  echo "[aws-arena] Stopped (remaining: containers=$ctrs networks=$nets volumes=$vols kind_clusters=$kinds)."
  if [ "$persistent_preserved" -eq 1 ]; then
    echo "[aws-arena] Persistent sandbox resources preserved."
    exit 0
  fi
  if [ "$ctrs" != "0" ] || [ "$nets" != "0" ] || [ "$vols" != "0" ] || [ "$kinds" != "0" ]; then
    if [ "$pers_unknown" -eq 1 ]; then
      echo "[aws-arena] WARN: leftover session resources detected, but persistent status could not be verified while core was unreachable." >&2
      exit 0
    fi
    echo "[aws-arena] WARN: leftover session resources detected." >&2
    exit 1
  fi
  exit 0
fi

echo "[aws-arena] Auditing prerequisites on $(detect_platform)..."

check_bin() {
  local name="$1"
  if command -v "$name" >/dev/null 2>&1; then
    echo "  [OK] $name: $(command -v "$name")"
    return 0
  else
    echo "  [MISSING] $name"
    return 1
  fi
}

MISSING=0
check_bin docker || MISSING=1
if command -v docker >/dev/null 2>&1; then
  echo "  [OK] Docker engine: $(docker version --format '{{.Client.Version}} / {{.Server.Version}} ({{.Server.Os}}/{{.Server.Arch}})' 2>/dev/null || echo 'daemon unreachable')"
fi
check_bin aws && echo "  [OK] AWS CLI: $(aws --version 2>&1)" || true
check_bin kubectl && echo "  [INFO] kubectl available for EKS labs" || echo "  [OPTIONAL] kubectl not installed (needed only for host EKS CLI labs)"
if command -v tofu >/dev/null 2>&1; then
  echo "  [OK] OpenTofu: $(tofu version 2>/dev/null | sed -n '1p')"
elif command -v terraform >/dev/null 2>&1; then
  echo "  [OK] Terraform: $(terraform version 2>/dev/null | sed -n '1p')"
else
  echo "  [OPTIONAL] tofu/terraform not installed (needed only for Terraform setup driver)"
fi

if [ "$MISSING" -ne 0 ]; then
  echo "[aws-arena] Docker is required. Install Docker Desktop / OrbStack / Colima / Docker Engine and retry." >&2
  exit 1
fi

if [ "$CHECK_ONLY" -eq 1 ]; then
  echo "[aws-arena] Check complete."
  exit 0
fi

if [ "$YES" -eq 0 ]; then
  if [ "$PREBUILT" -eq 1 ]; then
    prompt_msg="[aws-arena] Pull prebuilt runtime images and start aws-arena-core on 127.0.0.1:8080, 4566, 4567, 5000 & 8443? [y/N] "
  else
    prompt_msg="[aws-arena] Build runtime images and start aws-arena-core on 127.0.0.1:8080, 4566, 4567, 5000 & 8443? [y/N] "
  fi
  read -r -p "$prompt_msg" ans
  case "$ans" in
    y|Y|yes|YES) ;;
    *) echo "Aborted."; exit 0 ;;
  esac
fi

if [ "$PREBUILT" -eq 1 ]; then
  echo "[aws-arena] Preparing runtime images..."
else
  echo "[aws-arena] Building runtime images..."
fi
docker image inspect floci/floci:2.7.0 >/dev/null 2>&1 || docker pull floci/floci:2.7.0
docker image inspect floci/floci-duck:1.2.0 >/dev/null 2>&1 || docker pull floci/floci-duck:1.2.0 || echo "  [WARN] Could not pull floci/floci-duck:1.2.0 (Athena will run in mock mode)"
if [ "$PREBUILT" -eq 1 ]; then
  REGISTRY="${ARENA_IMAGE_REGISTRY:-ghcr.io/fabi0x01}"
  TAG="${ARENA_IMAGE_TAG:-latest}"
  echo "[aws-arena] Pulling prebuilt images from ${REGISTRY} (tag: ${TAG})..."
  for comp in vpc-router ec2-al2023 ec2-ubuntu cloudshell lambda-runtime core; do
    docker pull "${REGISTRY}/aws-arena-${comp}:${TAG}"
    docker tag "${REGISTRY}/aws-arena-${comp}:${TAG}" "aws-arena/${comp}:local"
  done
else
  docker build -t aws-arena/vpc-router:local -f "$ROOT/runtime/vpc-router/Dockerfile" "$ROOT"
  docker build -t aws-arena/ec2-al2023:local -f "$ROOT/runtime/ec2-al2023/Dockerfile" "$ROOT/runtime"
  docker build -t aws-arena/ec2-ubuntu:local -f "$ROOT/runtime/ec2-ubuntu/Dockerfile" "$ROOT/runtime"
  docker build -t aws-arena/cloudshell:local "$ROOT/runtime/cloudshell"
  docker build -t aws-arena/lambda-runtime:local "$ROOT/runtime/lambda-runtime"
  docker build -t aws-arena/core:local "$ROOT"
fi
docker image inspect kindest/node:v1.35.0 >/dev/null 2>&1 || docker pull kindest/node:v1.35.0 || echo "  [WARN] Could not pull kindest/node:v1.35.0 (EKS labs require it)"
docker image inspect postgres:16-alpine >/dev/null 2>&1 || docker pull postgres:16-alpine || echo "  [WARN] Could not pull postgres:16-alpine (RDS/Redshift will pull on demand)"
docker image inspect valkey/valkey:7.2-alpine >/dev/null 2>&1 || docker pull valkey/valkey:7.2-alpine || echo "  [WARN] Could not pull valkey/valkey:7.2-alpine (ElastiCache will pull on demand)"

docker network inspect aws-arena-mgmt >/dev/null 2>&1 || docker network create aws-arena-mgmt >/dev/null
mkdir -p "$ROOT/data"

docker stop -t 15 aws-arena-core >/dev/null 2>&1 || true
docker rm -f aws-arena-core >/dev/null 2>&1 || true
docker run -d --name aws-arena-core \
  --network aws-arena-mgmt \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:4566:4566 \
  -p 127.0.0.1:4567:4567 \
  -p 127.0.0.1:5000:5000 \
  -p 127.0.0.1:8443:8443 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$ROOT/data:/app/data" \
  aws-arena/core:local serve >/dev/null

echo "[aws-arena] Running!"
echo "  Arena Portal: http://localhost:8080"
echo "  AWS Gateway:  http://127.0.0.1:4566"
echo "  AWS HTTPS:    https://127.0.0.1:4567"
echo "  ECR Registry: http://127.0.0.1:5000"
echo "  Ingress TLS:  https://127.0.0.1:8443"
