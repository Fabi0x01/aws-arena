#!/bin/bash
set -euo pipefail

if [ "$#" -gt 0 ]; then
  exec "$@"
fi

sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true

mkdir -p /etc/dnsmasq.d /var/run/arena
touch /etc/dnsmasq.d/arena-vpce.conf /etc/dnsmasq.d/arena-route53.conf

# Link-local metadata aliases for IMDSv2 and ECS task credentials/metadata.
ip addr replace 169.254.169.254/32 dev lo 2>/dev/null || true
ip addr replace 169.254.170.2/32 dev lo 2>/dev/null || true

if ! pgrep -x dnsmasq >/dev/null 2>&1; then
  dnsmasq --conf-dir=/etc/dnsmasq.d --no-daemon --log-facility=/var/log/dnsmasq.log &
fi

if [ ! -f /var/run/arena/vpc-agent.pid ] || ! kill -0 "$(cat /var/run/arena/vpc-agent.pid 2>/dev/null)" 2>/dev/null; then
  /usr/local/bin/vpc-agent >>/var/log/vpc-agent.log 2>&1 &
  echo $! > /var/run/arena/vpc-agent.pid
fi

# Keep router alive independently of dnsmasq restarts; reconciler pushes updates via exec.
tail -f /dev/null &
KEEP_PID=$!
trap 'kill "$KEEP_PID" 2>/dev/null || true; if [ -f /var/run/arena/vpc-agent.pid ]; then kill "$(cat /var/run/arena/vpc-agent.pid 2>/dev/null)" 2>/dev/null || true; fi; pkill -x dnsmasq 2>/dev/null || true; exit 0' TERM INT
wait "$KEEP_PID"
