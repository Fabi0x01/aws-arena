#!/usr/bin/env bash
set -euo pipefail

YES=0
CHECK_ONLY=0
for arg in "$@"; do
  case "$arg" in
    --yes|-y) YES=1 ;;
    --check) CHECK_ONLY=1 ;;
    --help|-h)
      echo "Usage: ./setup.sh [--check] [--yes]"
      echo "  --check  Audit prerequisites only without building or launching containers"
      echo "  --yes    Skip interactive confirmation prompt"
      exit 0
      ;;
    *) echo "Unknown flag: $arg" >&2; exit 2 ;;
  esac
done

ROOT="$(cd "$(dirname "$0")" && pwd)"
echo "[aws-arena] Auditing prerequisites..."

check_bin() {
  local name="$1"
  if command -v "$name" >/dev/null 2>&1; then
    echo "  [OK] $name: $(command -v "$name")"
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

if [ "$MISSING" -ne 0 ]; then
  echo "[aws-arena] Docker is required. Install Docker Desktop / OrbStack / Colima / Docker Engine and retry." >&2
  exit 1
fi

if [ "$CHECK_ONLY" -eq 1 ]; then
  echo "[aws-arena] Check complete."
  exit 0
fi

if [ "$YES" -eq 0 ]; then
  read -r -p "[aws-arena] Build runtime images and start aws-arena-core on 127.0.0.1:8080 & 127.0.0.1:4566? [y/N] " ans
  case "$ans" in
    y|Y|yes|YES) ;;
    *) echo "Aborted."; exit 0 ;;
  esac
fi

echo "[aws-arena] Building runtime images..."
docker build -t aws-arena/aws-emulator:local "$ROOT/runtime/aws-emulator"
docker build -t aws-arena/vpc-router:local "$ROOT/runtime/vpc-router"
docker build -t aws-arena/ec2-al2023:local -f "$ROOT/runtime/ec2-al2023/Dockerfile" "$ROOT/runtime"
docker build -t aws-arena/ec2-ubuntu:local -f "$ROOT/runtime/ec2-ubuntu/Dockerfile" "$ROOT/runtime"
docker build -t aws-arena/lambda-runtime:local "$ROOT/runtime/lambda-runtime"
docker build -t aws-arena/core:local "$ROOT"
docker image inspect kindest/node:v1.32.2 >/dev/null 2>&1 || docker pull kindest/node:v1.32.2

docker network inspect aws-arena-mgmt >/dev/null 2>&1 || docker network create aws-arena-mgmt >/dev/null
mkdir -p "$ROOT/data"

docker rm -f aws-arena-core >/dev/null 2>&1 || true
docker run -d --name aws-arena-core \
  --network aws-arena-mgmt \
  -p 127.0.0.1:8080:8080 \
  -p 127.0.0.1:4566:4566 \
  -p 127.0.0.1:5000:5000 \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v "$ROOT/data:/app/data" \
  aws-arena/core:local serve >/dev/null

echo "[aws-arena] Running!"
echo "  Arena Portal: http://localhost:8080"
echo "  AWS Gateway:  http://127.0.0.1:4566"
echo "  ECR Registry: http://127.0.0.1:5000"
