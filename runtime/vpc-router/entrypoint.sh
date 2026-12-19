#!/bin/bash
set -euo pipefail

sysctl -w net.ipv4.ip_forward=1 >/dev/null 2>&1 || true

mkdir -p /etc/dnsmasq.d /var/run/arena
touch /etc/dnsmasq.d/arena-vpce.conf

if ! pgrep -x dnsmasq >/dev/null 2>&1; then
  dnsmasq --conf-dir=/etc/dnsmasq.d --no-daemon --log-facility=/var/log/dnsmasq.log &
fi

# Keep router alive; reconciler pushes iproute2, nftables, and dnsmasq updates via exec.
trap 'kill $(jobs -p) 2>/dev/null || true; exit 0' TERM INT
wait
