#!/bin/bash
set -euo pipefail

LOG="/var/log/cloud-init-output.log"
UD="/var/lib/arena/user-data"
MARKER="/var/lib/arena/.user-data-done"

mkdir -p /var/lib/arena /var/log /run/arena-svc /mnt/arena-ebs

if [ -f "$UD" ] && [ ! -f "$MARKER" ]; then
  echo "[arena-init] Executing user-data at $(date -u +%Y-%m-%dT%H:%M:%SZ)" >> "$LOG"
  chmod +x "$UD" 2>/dev/null || true
  if bash "$UD" >> "$LOG" 2>&1; then
    echo "[arena-init] user-data exited 0" >> "$LOG"
  else
    echo "[arena-init] user-data exited $?" >> "$LOG"
  fi
  touch "$MARKER"
fi

# Run lightweight idle loop so the unprivileged container stays ready for exec/terminals.
trap 'exit 0' TERM INT
while true; do
  sleep 3600 &
  wait $! || true
done
