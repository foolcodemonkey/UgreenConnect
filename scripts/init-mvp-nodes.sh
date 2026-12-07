#!/bin/sh
set -eu

# One-click MVP bootstrap on domestic server (creates NC + Exit + Shop binding,
# installs domestic NC gateway-agent, and prints the exact 1-line command for overseas Exit).
# Usage:
#   sudo sh init-mvp-nodes.sh <ADMIN_PASS> <DOMESTIC_IP> <OVERSEAS_IP>

ADMIN_PASS=${1:-AdminPass123!}
DOMESTIC_IP=${2:-106.55.229.201}
OVERSEAS_IP=${3:-43.166.168.114}
CTRL_URL="http://127.0.0.1:8080"

eval "$(python3 - "$ADMIN_PASS" "$DOMESTIC_IP" "$OVERSEAS_IP" "$CTRL_URL" << 'PY'
import json, sys, urllib.request

admin_pass, dom_ip, ov_ip, base = sys.argv[1:5]

def req(path, body, token=None):
    data = json.dumps(body).encode()
    headers = {"Content-Type": "application/json"}
    if token:
        headers["Authorization"] = f"Bearer {token}"
    r = urllib.request.Request(base + path, data=data, headers=headers, method="POST")
    with urllib.request.urlopen(r, timeout=10) as resp:
        res = json.loads(resp.read().decode())
    if res.get("code") != 0:
        raise SystemExit(f"API {path} failed: {res}")
    return res["data"]

tok = req("/api/login", {"username": "admin", "password": admin_pass, "platform": "windows"})["accessToken"]
nc = req("/api/admin/nodes", {"name": "cn-gz-nc-1", "role": "nc", "endpoint": f"{dom_ip}:51820", "wgListenPort": 51820}, tok)
ex = req("/api/admin/nodes", {"name": "overseas-exit-1", "role": "exit", "endpoint": f"{ov_ip}:51820", "expectedExitIp": ov_ip, "wgListenPort": 51820}, tok)
shop = req("/api/admin/exits", {"name": "海外1号店", "exitType": "kernel_wg", "ncNodeId": nc["node"]["id"], "exitNodeId": ex["node"]["id"], "guaranteedMbps": 10}, tok)

print(f"NC_TOKEN={nc['enrollToken']}")
print(f"EXIT_TOKEN={ex['enrollToken']}")
print(f"SHOP_SUBNET={shop['subnetCidr']}")
PY
)"

echo "节点与店铺绑定完成！店铺网段: $SHOP_SUBNET"
echo "正在本机启动国内 NC gateway-agent..."

SCRIPT_DIR=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
sh "$SCRIPT_DIR/install-gateway.sh" \
  --role nc \
  --control-url "http://${DOMESTIC_IP}:8080" \
  --enroll-token "$NC_TOKEN" \
  --endpoint "${DOMESTIC_IP}:51820"

echo ""
echo "============================================================"
echo "国内机全部就绪！现在登录海外机 ${OVERSEAS_IP} 执行下面这一行即可："
echo "sudo systemctl disable --now ugreen-account 2>/dev/null || true; cd /tmp && sudo sh install-gateway.sh --role exit --control-url http://${DOMESTIC_IP}:8080 --enroll-token ${EXIT_TOKEN} --endpoint ${OVERSEAS_IP}:51820"
echo "============================================================"
