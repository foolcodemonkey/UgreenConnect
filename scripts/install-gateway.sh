#!/bin/sh
set -eu

# One-click installer for UGREEN CONNECT Gateway Agent (NC or Exit) on Ubuntu/Debian.
# Usage:
#   sudo sh install-gateway.sh --role <nc|exit> --control-url <https://...> --enroll-token <token> [--endpoint <ip:port>] [--out-iface <eth0>]

if [ "$(id -u)" -ne 0 ]; then
  echo "请用 sudo 运行本脚本"
  exit 1
fi

ROLE=""
CONTROL_URL=""
ENROLL_TOKEN=""
ENDPOINT=""
OUT_IFACE=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --role) ROLE="$2"; shift 2 ;;
    --control-url) CONTROL_URL="$2"; shift 2 ;;
    --enroll-token) ENROLL_TOKEN="$2"; shift 2 ;;
    --endpoint) ENDPOINT="$2"; shift 2 ;;
    --out-iface) OUT_IFACE="$2"; shift 2 ;;
    *) echo "未知参数: $1"; exit 1 ;;
  esac
done

if [ "$ROLE" != "nc" ] && [ "$ROLE" != "exit" ]; then
  echo "请指定 --role nc 或 --role exit"
  exit 1
fi
if [ -z "$CONTROL_URL" ] || [ -z "$ENROLL_TOKEN" ]; then
  echo "请指定 --control-url 和 --enroll-token"
  exit 1
fi

APP_DIR=/opt/ugreen-agent
STATE_DIR=/etc/ugreen-agent
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname "$0")" && pwd)

apt-get update -y
apt-get install -y wireguard-tools iproute2 iptables

install -d -m 700 "$STATE_DIR"
install -d -m 755 "$APP_DIR"

if [ -f "$SCRIPT_DIR/gateway-agent" ]; then
  install -m 755 "$SCRIPT_DIR/gateway-agent" "$APP_DIR/gateway-agent"
elif [ ! -x "$APP_DIR/gateway-agent" ]; then
  echo "找不到 gateway-agent 二进制，请放在同目录或 $APP_DIR/gateway-agent"
  exit 1
fi

# Enable IPv4 forwarding persistently.
echo "net.ipv4.ip_forward=1" > /etc/sysctl.d/99-ugreen-gateway.conf
sysctl -p /etc/sysctl.d/99-ugreen-gateway.conf >/dev/null 2>&1 || true

EXTRA_ARGS=""
if [ -n "$ENDPOINT" ]; then
  EXTRA_ARGS="$EXTRA_ARGS -endpoint $ENDPOINT"
fi
if [ -n "$OUT_IFACE" ]; then
  EXTRA_ARGS="$EXTRA_ARGS -out-iface $OUT_IFACE"
fi

cat > /etc/systemd/system/ugreen-gateway-agent.service << EOF
[Unit]
Description=UGREEN CONNECT Gateway Agent ($ROLE)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=$APP_DIR/gateway-agent -role $ROLE -control-url $CONTROL_URL -enroll-token $ENROLL_TOKEN -state-file $STATE_DIR/state.json $EXTRA_ARGS
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now ugreen-gateway-agent
systemctl --no-pager --full status ugreen-gateway-agent
