# Design: 合规纯软跨境组网 MVP

## Context

当前工作区正从旧版重型 `GLX / NEL / MQTT` 架构转向面向中小跨境电商（5~30 店铺 / TikTok 直播与多端运营）的**合规纯软 BYOL 架构**（详见 `src/docs/ugreen-connect-target-architecture.md`）。本设计聚焦于如何用最小成本（**2 台云服务器：1 台国内合署控制中心+NC，1 台海外出口 `43.166.168.114`** + **Windows 客户端**）落地高稳定、零断流、防 IP 泄漏的 MVP 闭环，并为后续多端收费与钉钉/飞书 SSO 留好干净的扩展边界。

## Goals / Non-Goals

**Goals:**
- 跑通 `Windows 客户端 (sing-box) -> 国内 NC (Linux 内核 WireGuard) -> 海外出口 (Linux 内核 WireGuard + NAT) -> 海外公网` 全链路。
- 实现国内 NC 侧 0 毫秒不断流热增删 Peer、1 对 N 子网策略路由与内核 `tc` 限速/QoS。
- 实现海外出口零 `sing-box` 依赖的纯内核 NAT、源 IP 白名单、防 SSRF/禁 25 端口与公网 IP 漂移上报。
- 实现 Windows 客户端平台无关契约渲染、Job Object 防断网、三层 Kill Switch、Token 自动续期与三段诊断。
- 控制中心数据结构一次性预留多租户（`teams`）、解耦身份（`user_identities`）与 Freemium 配额字段。

**Non-Goals (本 MVP 阶段不做):**
- 不实现抗审查混淆协议（如 VLESS+Reality / XHTTP），底层默认客户合规云内网或运营商专线。
- 不在本阶段对接钉钉/飞书正式开放平台 OAuth 回调与事件订阅（仅预留 `user_identities` 表与接口路径，Phase 3 接入）。
- 不在本阶段交付 macOS / Android / iOS 客户端（通过平台无关连接契约确保后续扩展无需改服务端）。

## Decisions

### 1. 服务端数据面：Linux 内核 `WireGuard` + 子网段策略路由 + `tc`
- **选择**：国内 NC 与海外出口均使用 Linux 5.6+ 内核原生 `WireGuard`，由轻量 Go Agent（单一二进制支持 `-role=nc` / `-role=exit`）管理。
- **原因**：开源 `sing-box` 修改用户配置需重启进程，会导致同一 NC 上正在直播的员工瞬间断流；内核 `wg set` 支持毫秒级热增删 Peer 且 0 断流，同时海外出口免装 `sing-box` 极大降低 1C1G 小机内存开销与故障点。
- **地址编码**：控制中心为每个海外出口分配独立 `/24` 网段 `10.100.<exit_id>.0/24`，员工连接该出口时分配唯一 `/32` 地址（如 `10.100.1.2/32`）。NC 上静态配置 `ip rule from 10.100.<exit_id>.0/24 table <100+exit_id>` 转发至对应 `wg-exit-<exit_id>` 隧道，并用 `tc`（HTB + FQ-CoDel）按 `/32` 与 `/24` 实施限速/保底。

### 2. 控制中心 ↔ 网关 Agent：主动 HTTPS 轮询 + Desired State Diff
- **选择**：Agent 每 10~15 秒主动向控制中心发起 HTTPS 心跳（携带 `config_version` 与出口公网 IP），版本落后时拉取全量期望状态并在本地做增量 Diff 后执行 `wg set` / `tc`。
- **原因**：网关部署在客户各自云主机上，避免开放额外管理入站端口；Desired State Diff 天然幂等，无需引入 MQTT/Redis/Kafka；本地缓存 `state.json` 保证控制中心重启期间数据面 100% 不断流。

### 3. 控制中心存储与部署：SQLite + 单机合署 MVP
- **选择**：控制中心采用 Go + SQLite（WAL 模式）+ Caddy/Nginx 自动 HTTPS。MVP 阶段与国内 NC 合署在同一台 2C2G 国内轻量服务器上（控制中心 443/TCP，NC 51820/UDP）。
- **原因**：相比 `account.json` 支持事务、多表关联（`teams`、`users`、`user_identities`、`nodes`、`exits`、`leases`、`audit_logs`）且零外部数据库运维负担。

### 4. 客户端架构：平台无关契约 + `sing-box` TUN（MTU=1280）+ 极简守护服务
- **选择**：控制中心 `POST /api/connect/lease` 仅返回业务连接契约，客户端本地渲染 `sing-box` JSON；Windows 侧通过 `ugreen-daemon`（Windows Service + Named Pipe + Job Object）托管 `sing-box.exe`（Phase 1 调试期允许先由管理员模式 Tauri 直接拉起，Phase 2 切入 Service）。
- **Kill Switch**：海外流量及电商/社媒域名强制走 `wireguard-exit` 且无 `direct` fallback；非国内 DNS 经隧道解析（`fakeip`）；收到出口 IP 漂移告警立即熔断。

## Risks / Trade-offs

- **UDP 偶发被办公网封锁**：WireGuard 基于 UDP，极少数严格写字楼网络可能拦截 UDP。缓解：架构预留 `fallback` 字段，后续可在国内 NC 局部启用 `sing-box` TCP 443 TLS 兜底入口，海外出口仍无需改动。
- **双层封装 MTU 分片黑洞**：`客户端 -> NC -> 海外出口` 经过两次 WireGuard 封装。缓解：强制统一客户端 TUN / WireGuard `MTU=1280`，并在部署脚本中开启 TCP MSS Clamping（`iptables -t mangle -A FORWARD -p tcp --tcp-flags SYN,RST SYN -j TCPMSS --clamp-mss-to-pmtu`）。
- **开发起步仓库现状**：当前工作区 `src/` 下旧工程已归档至 `src.7z`，仅保留 `src/docs/`，本 MVP 可直接在全新、干净的目录结构（`server/control-plane`、`server/gateway-agent`、`client/desktop`）下从零搭建，彻底与旧私有代码隔离。
