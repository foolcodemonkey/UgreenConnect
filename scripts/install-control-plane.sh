#!/bin/sh
set -eu

# One-click installer for UGREEN CONNECT Control Plane + Caddy HTTPS (Ubuntu/Debian).
# Usage:
#   sudo sh install-control-plane.sh <domain> <initial_admin_password> [plan: free|pro]
# Example:
#   sudo sh install-control-plane.sh cp.example.com MyStrongPass123 pro

if [ "$(id -u)" -ne 0 ]; then
  echo "请用 sudo 运行: sudo sh install-control-plane.sh <域名> <初始管理员密码> [free|pro]"
  exit 1
fi

if [ "$#" -lt 2 ]; then
  echo "用法: sudo sh install-control-plane.sh <域名或--no-tls> <初始管理员密码> [free|pro]"
  echo "  例(正式HTTPS): sudo sh install-control-plane.sh cp.example.com MyPass123 pro"
  echo "  例(MVP无域名): sudo sh install-control-plane.sh --no-tls MyPass123 pro"
  exit 1
fi

DOMAIN=$1
ADMIN_PASS=$2
PLAN=${3:-pro}
APP_DIR=/opt/ugreen-control-plane
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname "$0")" && pwd)

LISTEN_ADDR="127.0.0.1:8080"
if [ "$DOMAIN" = "--no-tls" ]; then
  LISTEN_ADDR="0.0.0.0:8080"
fi

if ! id ugreen >/dev/null 2>&1; then
  useradd --system --home "$APP_DIR" --shell /usr/sbin/nologin ugreen
fi
install -d -o ugreen -g ugreen "$APP_DIR"

if [ -f "$SCRIPT_DIR/control-plane" ]; then
  install -m 755 -o ugreen -g ugreen "$SCRIPT_DIR/control-plane" "$APP_DIR/control-plane"
elif [ ! -x "$APP_DIR/control-plane" ]; then
  echo "找不到 control-plane 二进制，请将其放在与本脚本相同目录或 $APP_DIR/control-plane"
  exit 1
fi

umask 077
printf 'CONTROL_PLANE_ADMIN_PASSWORD=%s\n' "$ADMIN_PASS" > "$APP_DIR/control-plane.env"
chown root:root "$APP_DIR/control-plane.env"
chmod 600 "$APP_DIR/control-plane.env"

cat > /etc/systemd/system/ugreen-control-plane.service << EOF
[Unit]
Description=UGREEN CONNECT Control Plane
After=network-online.target
Wants=network-online.target

[Service]
User=ugreen
Group=ugreen
WorkingDirectory=$APP_DIR
EnvironmentFile=$APP_DIR/control-plane.env
ExecStart=$APP_DIR/control-plane -listen $LISTEN_ADDR -db $APP_DIR/control-plane.db -plan $PLAN -admin-user admin
Restart=on-failure
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable --now ugreen-control-plane

if [ "$DOMAIN" = "--no-tls" ]; then
  echo "安装完成（MVP 无域名模式）！控制中心已启动: http://<本机公网IP>:8080/health"
  exit 0
fi

# Install Caddy for automatic HTTPS if not already installed.
if ! command -v caddy >/dev/null 2>&1; then
  apt-get update -y
  apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' | gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' > /etc/apt/sources.list.d/caddy-stable.list
  apt-get update -y
  apt-get install -y caddy
fi

cat > /etc/caddy/Caddyfile << EOF
$DOMAIN {
    reverse_proxy 127.0.0.1:8080
}
EOF

systemctl enable --now caddy
systemctl reload caddy

echo "安装完成！控制中心已启动: https://$DOMAIN/health"
