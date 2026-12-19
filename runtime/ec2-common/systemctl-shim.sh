#!/bin/bash
set -euo pipefail

# Lightweight systemctl compatibility shim for unprivileged EC2 containers
# (no CAP_SYS_ADMIN / systemd cgroup v2 mount required on macOS/WSL2).
STATE_DIR="/run/arena-svc"
mkdir -p "$STATE_DIR"

cmd="${1:-}"
svc="${2:-}"

normalize() {
  local s="$1"
  echo "${s%.service}"
}

start_service() {
  local name
  name="$(normalize "$1")"
  case "$name" in
    nginx)
      if command -v nginx >/dev/null 2>&1; then
        nginx -g 'daemon on;' >/dev/null 2>&1 || true
      fi
      ;;
    httpd|apache2)
      if command -v httpd >/dev/null 2>&1; then
        httpd >/dev/null 2>&1 || true
      fi
      ;;
  esac
  touch "$STATE_DIR/${name}.active"
}

stop_service() {
  local name
  name="$(normalize "$1")"
  case "$name" in
    nginx)
      if command -v nginx >/dev/null 2>&1; then
        nginx -s stop >/dev/null 2>&1 || true
      fi
      ;;
  esac
  rm -f "$STATE_DIR/${name}.active"
}

case "$cmd" in
  start)
    [ -n "$svc" ] || { echo "usage: systemctl start <service>" >&2; exit 1; }
    start_service "$svc"
    ;;
  stop)
    [ -n "$svc" ] || { echo "usage: systemctl stop <service>" >&2; exit 1; }
    stop_service "$svc"
    ;;
  restart|reload)
    [ -n "$svc" ] || { echo "usage: systemctl $cmd <service>" >&2; exit 1; }
    stop_service "$svc"
    start_service "$svc"
    ;;
  enable)
    [ -n "$svc" ] || { echo "usage: systemctl enable <service>" >&2; exit 1; }
    touch "$STATE_DIR/$(normalize "$svc").enabled"
    ;;
  disable)
    [ -n "$svc" ] || { echo "usage: systemctl disable <service>" >&2; exit 1; }
    rm -f "$STATE_DIR/$(normalize "$svc").enabled"
    ;;
  status|is-active)
    [ -n "$svc" ] || { echo "usage: systemctl $cmd <service>" >&2; exit 1; }
    if [ -f "$STATE_DIR/$(normalize "$svc").active" ]; then
      echo "active"
      exit 0
    else
      echo "inactive"
      exit 3
    fi
    ;;
  is-enabled)
    [ -n "$svc" ] || { echo "usage: systemctl is-enabled <service>" >&2; exit 1; }
    if [ -f "$STATE_DIR/$(normalize "$svc").enabled" ]; then
      echo "enabled"
      exit 0
    else
      echo "disabled"
      exit 1
    fi
    ;;
  daemon-reload)
    exit 0
    ;;
  *)
    echo "systemctl-shim: unsupported command '$cmd'" >&2
    exit 2
    ;;
esac
