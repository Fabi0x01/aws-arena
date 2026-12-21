#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"

echo "[verify-b7] 1. Running AWS Console UI parity audit, TypeScript check, Vitest & Vite build..."
bash scripts/verify-ui-parity.sh

echo "[verify-b7] 2. Building backend (CGO_ENABLED=0) & running Go tests..."
(cd backend && CGO_ENABLED=0 go build ./... && go test -count=1 ./...)

echo "[verify-b7] PASS"
