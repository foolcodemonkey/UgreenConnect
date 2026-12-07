# Proposal

## Why

面向中小跨境电商（多店铺防关联、TikTok 直播/矩阵、多端协同）的合规纯软跨境组网方案（BYOL）已完成架构定稿（见 `src/docs/ugreen-connect-target-architecture.md`）。需要基于“客户端 `sing-box` + 服务端 Linux 内核 `WireGuard` + 控制中心统一管控”的新架构，建立可落地的最小闭环（MVP）规范与分阶段任务清单，用 2 台云服务器（1 国内 + 1 海外）和 Windows 客户端跑通端到端验证。

## What Changes

- 彻底放弃旧版 `GLX`、`NEL` 路由头与 `MQTT` 拓扑发现，建立全新、洁净的合规纯软三端体系。
- 新增控制中心连接租约、多租户/套餐配额预留、店铺出口管理、企业黑白名单策略下发、离职/管理员实时踢人及网关 Agent 同步接口。
- 新增统一的 Linux 网关 Go Agent（支持 `-role=nc` 与 `-role=exit`），通过 Linux 内核原生 `WireGuard` + 子网段策略路由 + `tc` 限速实现 0 毫秒不断流热更新、1 入口对 N 出口分流、出口 NAT 安全隔离与公网 IP 漂移巡检。
- 新增 Windows 客户端数据面托管与风控能力（`apps/shell` + `sing-box`）：将平台无关连接契约本地渲染为 `sing-box` TUN 配置，实现国内外分流、防断网清理（Job Object）与三层 Kill Switch 防 IP 泄漏。

## Capabilities

### New Capabilities

- `control-plane-lease`: 控制中心多租户/身份解耦模型、店铺出口查询、平台无关连接租约签发、黑白名单策略版本管理与管理员踢人能力。
- `gateway-agent`: 国内入口（NC）与海外出口（Exit）统一的 Linux 网关代理，负责一键注册、HTTPS 增量 Diff 同步、内核 WireGuard 热增删 Peer、1 对 N 子网策略路由、`tc` 限速/QoS、出口 NAT 与安全防火墙兜底、IP 漂移上报及离线容灾。
- `windows-client-dataplane`: Windows 客户端连接契约渲染、`sing-box` TUN 生命周期托管、Job Object 防断网清理、三层 Kill Switch 防 IP 泄漏、Token 自动续期与三段链路诊断。

### Modified Capabilities

<!-- 无既有 spec 变更 -->

## Impact

- 服务端：扩展或重建 `account-server`（Go + SQLite + HTTPS），新增 `gateway-agent`（Go，编译为 Linux amd64 二进制与一键安装脚本）。
- 客户端：`apps/shell`（Tauri + Rust）集成 `sing-box.exe`（v1.14.4）及极简 Windows Service 守护进程（`ugreen-daemon`）。
- 基础设施：MVP 验证仅需 1 台国内云服务器（合署控制中心 + NC）与 1 台海外云服务器（`43.166.168.114` 改造为海外出口）。
