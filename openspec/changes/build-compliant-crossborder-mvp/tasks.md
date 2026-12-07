# Tasks: 合规纯软跨境组网 MVP 任务拆解

## 1. 工程骨架与控制中心基础（`server/control-plane`）

- [x] 1.1 初始化干净的 Go 模块 `server/control-plane`，接入 SQLite（WAL 模式）并建表：`teams`、`users`、`user_identities`、`sessions`、`nodes`、`exits`、`leases`、`policies`、`audit_logs`
- [x] 1.2 实现基础账号认证 API（`/health`、`/api/login`、`/api/token/refresh`、`/api/logout`、`/api/heartbeat`、`/api/account`、`/api/password`），确保全链路鉴权仅依赖内部 `user_id`
- [x] 1.3 实现管理员基础管理接口与 CLI 初始化工具（创建默认团队/管理员账号、添加国内 NC 与海外出口记录、配置用户出口权限、执行 `POST /api/admin/users/:id/kick` 踢人）

## 2. 连接租约、策略与 Agent 同步接口（`server/control-plane`）

- [x] 2.1 实现 `GET /api/exits` 与 `POST /api/connect/lease`：校验团队套餐配额（`allowed_platforms`、`max_seats`、`max_exits`）与出口授权，分配 `/24` 子网内唯一 `/32` 虚拟 IP 与 WireGuard 密钥对，返回平台无关连接契约，并递增 NC 的 `config_version`
- [x] 2.2 实现企业黑白名单策略管理接口（`GET /api/policy`、管理端配置接口）及 `policy_version` 增量校验
- [x] 2.3 实现网关 Agent 接入协议：`POST /api/agent/enroll`（一次性 `enroll_token` 换 `node_token`）、`POST /api/agent/heartbeat`（版本比对、公网 IP 漂移检测与告警记录）、`GET /api/agent/config`（下发 NC 期望 Peer/路由/限速列表或出口期望配置）
- [x] 2.4 编写控制中心核心单元测试（登录/刷新/踢人 401、配额拦截、租约虚拟 IP 分配、IP 漂移告警触发）

## 3. 统一网关代理与一键部署脚本（`server/gateway-agent`）

- [x] 3.1 初始化 Go 模块 `server/gateway-agent`，实现通用配置加载、本地状态缓存（`state.json` 离线容灾）、`enroll` 注册与周期 HTTPS 心跳/增量拉取框架
- [x] 3.2 实现国内 NC 角色（`-role=nc`）：初始化内核 `wg0` 与至各海外出口的 `wg-exit-*` 隧道、配置静态子网段策略路由与 TCP MSS Clamping、基于期望状态 Diff 执行 `wg set` 零断流热增删 Peer
- [x] 3.3 实现国内 NC 内核态限速（`tc` HTB + FQ-CoDel）：按员工 `/32` 限制单人上限、按店铺 `/24` 配置保底带宽，支持无断流热更新
- [x] 3.4 实现海外出口角色（`-role=exit`）：初始化出口 WireGuard、开启 `ip_forward` 与 `iptables/nftables` NAT、配置仅放行国内 NC 源 IP 白名单、拦截私有网段/`169.254.169.254`/`TCP 25`、定时探测公网 IP 并上报控制中心
- [x] 3.5 编写 Linux 一键安装与 systemd 托管脚本（`scripts/install-control-plane.sh` 含 Caddy HTTPS、`scripts/install-gateway.sh` 支持 `--role nc|exit`）

## 4. Windows 客户端数据面与风控（`client/desktop`）

- [x] 4.1 搭建/恢复 Tauri 客户端工程（复用现有 UI 设计），接入 HTTPS 控制中心、实现 `refreshToken` 自动续期与安全凭据存储（移除 `localStorage` 明文密码）
- [x] 4.2 实现连接契约到 Windows `sing-box`（v1.14.4）JSON 配置的本地渲染器：配置 `wintun`（`MTU=1280`）、内置国内直连基础规则库、叠加企业黑白名单、启用三层 Kill Switch（海外流量禁 fallback 回 `direct` + 远端/FakeIP DNS 防泄漏）
- [x] 4.3 实现客户端 `sing-box.exe` 托管与 Job Object 防断网清理（Phase 1 调试模式直接托管，Phase 2 抽离为极简 Windows Service `ugreen-daemon` + Named Pipe 通信）
- [x] 4.4 完善客户端主界面：店铺出口列表展示与切换、连接/断开状态联动、收到 `401` 或出口 IP 漂移熔断指令时立即断开 `sing-box` 并告警、展示“本机 -> 国内入口 -> 海外出口（含 IP）”三段诊断面板

## 5. 双机 MVP 实测与验收

- [x] 5.1 部署国内云服务器（控制中心 HTTPS + NC）与海外云服务器 `43.166.168.114`（海外出口），验证一键注册上线与 `wg` 隧道互通
- [x] 5.2 Windows 客户端端到端验收：登录 → 拉取出口列表 → 连接 → 验证海外站点出口 IP 为 `43.166.168.114`、国内办公站点直连、无 DNS 泄漏
- [ ] 5.3 核心风控与不断流验收：验证管理员踢人后 15 秒内断开隧道且不影响另一在线测试连接；验证断掉海外出口后 Kill Switch 阻止海外域名回落国内宽带；验证强杀客户端进程后电脑不断网；验证控制中心重启期间现有隧道不断流
