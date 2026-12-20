#!/bin/bash
set -euo pipefail

if [ "$#" -gt 0 ]; then
  exec "$@"
fi

sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true

mkdir -p /etc/dnsmasq.d /var/run/arena
touch /etc/dnsmasq.d/arena-vpce.conf /etc/dnsmasq.d/arena-route53.conf

if ! pgrep -x dnsmasq >/dev/null 2>&1; then
  dnsmasq --conf-dir=/etc/dnsmasq.d --no-daemon --log-facility=/var/log/dnsmasq.log &
fi

# Keep router alive independently of dnsmasq restarts; reconciler pushes updates via exec.
tail -f /dev/null &
KEEP_PID=$!
trap 'kill "$KEEP_PID" 2>/dev/null || true; pkill -x dnsmasq 2>/dev/null || true; exit 0' TERM INT
wait "$KEEP_PID"
