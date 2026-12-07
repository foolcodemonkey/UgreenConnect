# UGREEN CONNECT 目标架构（合规纯软跨境组网方案）

日期：2026-12-03

## 一、定位与核心原则

面向中小跨境电商（多店铺防关联、TikTok 直播/矩阵、多端协同办公）的**纯软件合规跨境组网与出口管理方案（BYOL）**。底层跨境链路与海外静态 IP 由客户自行向运营商或云厂商（如阿里云 CEN/GA、腾讯云 CCN 等）合规采购，本系统只负责**控制面管控、极简接入与安全风控**。

核心设计原则：

1. **彻底去私有协议栈，服务端回归 Linux 内核标准件**：废弃旧版 `GLX`、`NEL` 路由头与 `MQTT` 拓扑发现；**客户端**统一使用开源 `sing-box`（负责跨平台 TUN、域名分流、DNS 与 Kill Switch），**服务端（国内 NC 与海外出口）**采用 **Linux 内核原生 `WireGuard` + 策略路由 + 轻量 Go Agent**，实现 0 毫秒不断流热增删用户与离职踢人。
2. **控制面与数据面分离**：控制中心部署在国内，只管账号、团队权限、节点配置与审计，**不转发数据包**；网关侧通过轻量 Agent 接收控制中心下发的用户凭证与出口路由。
3. **1 入口对 N 出口（防关联核心）**：1 台国内入口（NC）可挂载 N 个海外独享固定 IP 出口，按员工权限与所选店铺精准分流，既摊薄合规跨境链路成本，又确保多店铺 IP 严格隔离。
4. **网络层极简，业务层做厚**：把研发重点放在**一键部署、防 IP 泄漏（Kill Switch）、IP 漂移告警、离职一键踢人、三段可视化排障**，把售后与运维成本压到最低。

---

## 二、总体拓扑

```mermaid
flowchart LR
  subgraph office ["客户办公端 (PC / 手机)"]
    c1["客户端 A (Windows/macOS/移动)"]
    c2["客户端 B (Windows/macOS/移动)"]
  end

  subgraph domestic ["国内侧"]
    cc["控制中心 (HTTPS: 账号/权限/配额/审计)"]
    nc["国内入口网关 NC (Linux 内核 WireGuard + 策略路由 + Agent)"]
  end

  subgraph overseas ["海外多店铺独立出口"]
    e1["海外出口 1 (WireGuard + NAT + Agent / 固定IP-A)"]
    e2["海外出口 2 (WireGuard + NAT + Agent / 固定IP-B)"]
    e3["海外出口 3 (WireGuard + NAT + Agent / 固定IP-C)"]
  end

  net["海外公网目标站点"]

  c1 & c2 -->|"HTTPS 登录 / 心跳 / 拉取连接配置"| cc
  cc -.->|"HTTPS/WSS 热更新 Peer 与踢人指令"| nc
  cc -.->|"HTTPS/WSS 密钥同步与出口IP巡检"| e1 & e2 & e3

  c1 & c2 -->|"1. WireGuard 隧道 (UDP 主力 / TCP 443 兜底)"| nc
  nc -->|"2. 客户合规专线 / 云内网 (按子网段策略路由)"| e1 & e2 & e3
  e1 & e2 & e3 -->|"3. 内核 NAT 上公网"| net
```

---

## 三、各组件职能与技术选型

| 位置 | 组件 | 技术栈 | 核心职能 |
|---|---|---|---|
| 用户侧 | **客户端** | `apps/shell` (Tauri) + 内置 `sing-box` | 登录、改密、Token 刷新、心跳、店铺/出口切换；通过 `sing-box` TUN 接管流量，实现国内外分流、防环路、断线防泄漏（Kill Switch）与三段链路诊断。 |
| 国内 | **控制中心** | `account-server` (Go + HTTPS + SQLite/PG) | 多租户/团队管理、员工账号与店铺权限、商业化套餐配额校验（端类型/席位/出口数）、网关节点纳管、凭据下发与吊销、连接审计日志。**不转发业务流量。** |
| 国内 | **国内入口网关 (NC)** | Linux 内核 `WireGuard` + 策略路由 + `tc` 限速 + Go Agent（可选 `sing-box` 兜底） | 接收客户端 WireGuard 隧道，通过 `wg set` 动态热增删 Peer（0 毫秒不断流）；通过内核 `tc`（HTB+FQ-CoDel）按员工 `/32` 或店铺 `/24` 实施限速与直播带宽保障；按子网段策略路由转发至对应海外出口；仅在 TCP 443 兜底或挂接第三方住宅代理时局部启用 `sing-box`。 |
| 海外 | **海外出口网关** | Linux 内核 `WireGuard` + `iptables/nftables` + Go Agent | **无需部署 `sing-box`**。仅接收配对国内 NC 的隧道流量（防火墙源 IP 白名单），由 Linux 内核直接做 NAT 上公网并屏蔽私有内网段防 SSRF；Go Agent 定时上报心跳与当前出口公网 IP（防 IP 漂移）。 |

---

## 四、数据面与网络设计

### 1. 两段隧道、不断流热更新与 1 对 N 策略路由

- **为什么服务端用内核 `WireGuard` 而不是 `sing-box`？**
  - 开源 `sing-box` 修改用户配置需重启进程，会导致同一台 NC 上正在 TikTok 直播或操作店铺的其他员工瞬间断流；
  - Linux 5.6+ 内核原生内置 `WireGuard`，网关 Agent 通过 `wg set wg0 peer <pubkey> ...` / `remove` 即可毫秒级热增删员工与离职踢人，**完全不重启进程、0 断流**，且内核态转发内存与 CPU 极省。
- **地址规划与 1 对 N 分流**：
  - 控制中心为每个海外店铺出口分配独立 `/24` 虚拟内网段（如 `10.100.<出口ID>.0/24`）；员工连接某店铺时被分配该网段内的唯一 `/32` 地址（如 `10.100.1.2/32`）。
  - `国内 NC <-> 各海外出口` 走客户合规专线或云厂商内网（阿里云 CEN / 腾讯云 CCN），各自建立内核 WireGuard 隧道（`wg-exit-1`、`wg-exit-2`...），NC 侧通过静态策略路由（`ip rule from 10.100.<ID>.0/24 table <ID>`）精准转发。
  - 若客户采用阿里云 GA / 腾讯云 GAAP 等自带国内边缘加速的产品，可省略国内 NC 直接接入海外出口。
- **协议兜底、MTU 与特殊出口兼容**：
  - **TCP 443 兜底**：主力走 WireGuard（UDP，低延迟且对 OBS/TikTok 直播友好）；针对极少数封锁 UDP 的办公网络，在国内 NC 上由 `sing-box` 提供标准 TLS（TCP 443）降级兜底入口。
  - **MTU 规范**：客户端 TUN / WireGuard 的 MTU 统一设为 **`1280`**，彻底规避双层封装与宽带 PPPoE 引发的分片黑洞。
  - **第三方住宅代理兼容**：若客户购买的是无服务器的第三方海外静态住宅代理（仅提供 SOCKS5/HTTP IP:Port+账密），在国内 NC（或海外聚合机）上通过 `sing-box` 挂载即可无缝接入，客户端无感。

### 2. 客户端进程模型、防断网与防 IP 泄漏（Kill Switch）

- **权限与进程模型（Windows）**：
  - 采用**极简双进程模型**：普通用户态 `apps/shell`（Tauri UI）负责登录、选店铺与诊断展示；安装时一次性注册 SYSTEM 权限的极简 Windows Service（`ugreen-daemon`），专门负责托管 `sing-box.exe` 的启停与日志回传，平时使用**零 UAC 弹窗**。
  - UI 与守护服务通过本机 **Named Pipe**（如 `\\.\pipe\ugreen-connect-daemon`，ACL 仅限当前登录用户）通信。（Phase 1 调试期可先以管理员启动 Tauri 直接拉起 `sing-box.exe`，发布前迁入 Service。）
- **防断网清理铁律（崩溃/强杀不断网）**：
  1. **只走 TUN（`wintun`）**：绝不修改 Windows 系统代理（IE/WinINET 注册表）；
  2. **不污染物理网卡 DNS**：保持物理网卡 DHCP 原样，由 `sing-box` TUN 层 `hijack-dns` 接管 DNS；
  3. **Windows Job Object 强绑定**：守护服务拉起 `sing-box.exe` 时绑定 `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`，进程异常退出时内核自动回收 `sing-box.exe` 与 `wintun` 虚拟网卡，绑定的路由表项瞬间消失，电脑网络自动恢复。
- **路由防环路与三层 Kill Switch（0 IP 泄漏）**：
  1. **路由层锁死（禁止回落直连）**：控制中心地址、国内 NC 地址、国内局域网及国内办公软件（微信、钉钉、飞书、国内 ERP）走 `direct`；**所有海外流量及电商/社媒平台域名强制指向 `wireguard-exit`，绝不配置 `fallback` 回 `direct`**，隧道断开时目标流量直接丢弃，物理上绝不暴露国内真实 IP；
  2. **DNS 防泄漏（RealIP + 隧道内远端解析）**：采用 `RealIP + 隧道内 dns-remote (1.1.1.1 via wireguard-exit)` + Windows `gvisor` TUN 协议栈（避免 FakeIP 虚拟段特征与企业安全软件拦截 `system` 栈 TCP），海外业务域名全部经隧道解析真实海外 IP，绝不通过本地运营商 DNS 解析电商/社媒域名；
  3. **出口 IP 漂移熔断**：海外出口 Go Agent 检测到公网 IP 变更时立即上报控制中心，推送至客户端自动熔断连接并弹窗告警，防止误登触发店铺关联风控。

### 3. 黑白名单过滤与限速 / QoS 设计

- **黑白名单三层架构（合规默认 `whitelist_only` + 分层拉取 + 端网协同）**：
  1. **合规默认白名单模式（`whitelist_only`）**：严禁做成“全网无限制访问”通道。默认仅放行企业申报的合规业务包（跨境电商包：Amazon/TikTok Shop/Shopify/eBay/Shopee/PayPal；企业 AI & 研发包：OpenAI/Claude/Cursor/GitHub/AWS/Cloudflare）及自定义 `proxyDomains` 走出口；国内办公与 `directDomains` 直连；其余未授权海外站点默认 `block/reject`，确保用途与合规申报一致并节省跨境带宽。
  2. **企业自定义策略（登录成功后拉取 + 版本号增量刷新）**：老板在控制中心配置**强制直连白名单**（自建 ERP/内网 OA）、**强制代理名单**（海外供应商/独立站）与**禁止访问黑名单**（防摸鱼/禁视频下载 `reject`）。客户端登录成功后拉取并本地缓存（带 `policy_version`），后续心跳或 `/api/connect/lease` 仅在版本变化时增量刷新，并渲染进本地 `sing-box` 路由规则。
  3. **防 WebRTC / STUN 泄漏与海外出口安全兜底**：客户端默认拦截浏览器 WebRTC STUN 探测（UDP `3478` / `19302`），避免暴露真实国内 IP；安全级限制（私有内网段、云 Metadata IP、`TCP 25` 邮件端口防垃圾邮件污染出口 IP）在海外出口防火墙硬性拦截。
  4. **出口类型兼容（`kernel_wg` 与 `isp_proxy`）**：除洁净云主机/企业专线出口（`kernel_wg`）外，出口模型原生区分 `isp_proxy`（海外独享静态住宅 ISP IP），规避电商与 AI 平台对数据中心机房 ASN 的风控降权。
- **限速与直播 QoS（强制做在国内 NC 内核层）**：
  - 限速**不在客户端执法（防绕过），也不在海外出口才限（避免垃圾流量先塞爆昂贵的跨境专线）**，而是由国内 NC 的 Go Agent 调用 Linux 内核 **`tc`（HTB 分层令牌桶 + FQ-CoDel）** 实时生效（同样 **0 毫秒不断流热更新**）：
    - **按员工限速**：匹配员工唯一 `/32` 虚拟 IP（如 `10.100.1.2/32`）限制单人上限，防止单人刷满全公司带宽；
    - **按店铺/直播间 QoS 保障**：匹配店铺 `/24` 网段（如 `10.100.1.0/24`）配置保底带宽与突发借用，优先保障 TikTok 直播推流不卡顿。
  - 客户端仅用于界面展示实时速率与当前限速配额。

### 4. 出口侧安全底线

- **源 IP 白名单**：海外出口防火墙仅放行对应国内 NC 的源 IP，丢弃公网其余扫描与探测流量。
- **禁止内网探测与垃圾邮件（防 SSRF / 防 IP 进黑名单）**：出口防火墙（`iptables/nftables` FORWARD 链）强制 `DROP/REJECT` 来自隧道网段、目标为私有网段与云厂商元数据地址（`10.0.0.0/8`、`172.16.0.0/12`、`192.168.0.0/16`、`127.0.0.0/8`、`169.254.169.254`）以及 `TCP 25` 端口的流量。

---

## 五、控制面、安全与商业化预留

### 1. 传输与本地凭据安全（修正当前代码隐患）

- **全链路 HTTPS**：控制中心迁回国内后必须启用 TLS（Nginx/Caddy 反代 + 域名证书），严禁明文 HTTP 传输密码与 Bearer Token。
- **客户端安全存储**：取消 `localStorage` 明文保存密码，改为仅持久化 `refreshToken` 或使用系统凭据库（Windows Credential Manager）。
- **Token 自动续期**：客户端接入 `/api/token/refresh`，避免 2 小时 `accessToken` 过期导致意外掉线；一旦刷新失败或收到 401，立即同步停止本地 `sing-box` 数据面，保证控制面与数据面状态一致。

### 2. 多租户、钉钉/飞书企业 SSO 与 Freemium 模型

在控制中心数据模型中预留 `Team / Org` 与解耦的身份体系，避免后续加企业 SSO 和付费墙时返工：

- **身份与组织模型（强 To B 企业 KYC 门禁）**：
  - `teams`：企业/团队实体，包含企业合规字段（`company_name`、`credit_code`、`kyc_status: pending|approved|rejected`、`agreement_signed_at`，**未通过企业 KYC 拒绝签发连接租约**）、套餐配额字段（`plan`、`allowed_platforms`、`max_seats`、`max_exits`）、默认合规路由策略（`routing_mode: whitelist_only`、`business_packs: ecommerce,ai`、`block_webrtc_stun: true`），以及关联的钉钉 `corp_id` / 飞书 `tenant_key`（加密保存应用密钥）。
  - `audit_logs`：完整留痕登录、租约签发、显式断开（`POST /api/connect/disconnect`）、踢人、出口 IP 漂移告警，并记录接入时的 `client_ip`。
  - `users`：系统统一用户（`id`、`team_id`、`status: active|disabled`、部门标签），**核心鉴权、配额、连接租约与 WireGuard 授权全部只认内部 `user_id`**。
  - `user_identities`：认证绑定表（`user_id`、`provider: password|dingtalk|feishu|wecom`、`union_id`、`open_id`），支持账号密码与企业 SSO 并存。
- **钉钉 / 飞书桌面端授权流（系统浏览器 OAuth + `state` 换票）**：
  1. 客户端点击“钉钉/飞书登录”，请求 `POST /api/auth/sso/init` 获取短期 `state` 与官方 OAuth 授权链接；
  2. 拉起系统默认浏览器扫码确认（避免 WebView2 跨域/iframe 兼容坑），平台回调控制中心 `GET /api/auth/sso/callback/:provider`；
  3. 控制中心换取 `unionId` 与企业标识，校验在职状态与套餐配额后签发本系统 `accessToken/refreshToken`；
  4. 客户端通过 `GET /api/auth/sso/poll?state=...`（或自定义协议 `ugreenconnect://` 回调）换取 Token 登录。
  - *接入演进*：前期支持**企业自建应用**（客户填 `AppKey/AppSecret`，免商店审核立即可用）；后期上架钉钉/飞书应用商店实现一键开通与生态获客。
- **组织联动（Pro 付费核心卖点）**：
  - 订阅钉钉/飞书事件（员工离职、部门变更）：HR 在钉钉/飞书操作离职后，控制中心自动禁用用户、吊销 Token，并通知国内 NC Agent 立刻执行 `wg set wg0 peer <pubkey> remove`，实现**离职秒级断网**；支持按部门自动分配店铺出口权限。

### 3. 控制中心 ↔ 网关 Agent 通信与容灾设计

- **通信模式（Agent 主动外连 + Desired State Diff）**：
  - 网关跑在客户各自的云主机上，安全组策略不一，因此**永远由网关 Agent 主动通过 HTTPS（443）连向控制中心**，控制中心绝不反向连网关。
  - **一键注册**：Agent 启动时携带一次性 `enroll_token` 调用 `POST /api/agent/enroll`，自动生成节点 WireGuard 公私钥上报并换取长期 `node_token`（权限 `0600` 落盘）。
  - **增量同步**：Agent 每 10~15 秒发一次轻量心跳（携带 `config_version`、在线 Peer 数、海外出口当前公网 IP）；版本号落后时控制中心返回期望状态列表，Agent 本地做 Diff 后仅对变更项执行 `wg set`，天然幂等，无需引入 MQTT/Kafka 等重型中间件。（需要秒级踢人时可补轻量 WSS 仅作“触发立即拉取”信号。）
- **容灾底线（控制面宕机，数据面不断流）**：
  - **网关侧**：Agent 本地缓存最近一次合法配置（`/etc/ugreen-agent/state.json`），控制中心失联时只告警重试，**绝不清空已生效的 WireGuard Peer 与策略路由**。
  - **客户端侧**：心跳遇网络抖动或 `5xx` 时**绝不断开 `sing-box` 隧道**；仅收到明确的 `401`（离职被踢/改密/禁用）或出口 IP 漂移熔断指令时才强制断开数据面。

### 4. 跨平台连接契约边界与核心 API

- **配置下发边界（平台无关契约）**：
  - 控制中心**绝不下发写死的 `sing-box` 完整 JSON**（因 Windows `wintun`、macOS `utun`、Android `VpnService`、iOS `NetworkExtension` 的入站与路由差异极大）。
  - `POST /api/connect/lease` 统一返回结构化业务连接契约（包含 `exitId`、`expectedExitIp`、`primary(wireguard)`、`fallback(tls)`、`routing(mode/bypassCidrs/killSwitch)`），由各端客户端本地映射为本机 `sing-box` 配置，控制中心一套代码通吃全平台。
- **核心新增 API（在现有 `account-server` 基础上扩展）**：
  - `POST /api/auth/sso/init`、`GET /api/auth/sso/callback/:provider`、`GET /api/auth/sso/poll`：钉钉 / 飞书扫码登录授权。
  - `GET /api/exits`：返回当前员工有权限使用的店铺出口列表及实时状态（在线/延迟/出口 IP）。
  - `POST /api/connect/lease`：客户端携带 `platform` 与 `exitId` 请求连接租约，校验套餐配额与权限后返回平台无关连接契约。
  - `POST /api/admin/users/:id/kick`：老板手动踢人或钉钉/飞书离职事件触发，吊销会话并通知 NC Agent 执行 `wg set wg0 peer <pubkey> remove`（不影响其他在线员工）。
  - `POST /api/agent/enroll`、`POST /api/agent/heartbeat`、`GET /api/agent/config`：供 NC / 出口网关 Agent 一键注册、上报状态/出口 IP 及拉取最新期望配置。

### 5. 一键交付与低售后设计

- **网关一键接入**：NC 与海外出口打包为标准一键安装脚本（安装 `wireguard-tools` + 配置内核转发/防火墙 + 轻量 Go Agent）。客户在云厂商买好机器后，在后台复制一条带注册 Token 的命令运行，节点自动上线并接受配置下发。
- **三段可视化诊断**：客户端界面直接展示 `本机网络 -> 国内入口 -> 海外出口（含当前出口 IP）` 三段状态与延迟，异常时明确提示故障段，降低人工客服压力。

---

## 六、当前进度与分阶段落地计划

### 当前仓库现状

- **客户端**：`apps/shell`（Tauri）已打通登录、改密、退出与 60 秒心跳；连接按钮为空，尚未集成 `sing-box.exe` 与 Token 刷新。
- **控制中心**：`account-server`（Go + `account.json`）当前部署在海外测试机 `43.166.168.114`（明文 HTTP 8080）。
- **内核二进制**：`sing-box v1.14.4` 已下载至本地：
  - `sing-box/sing-box-1.14.4-linux-amd64/sing-box`
  - `sing-box/sing-box-1.14.4-windows-amd64/sing-box.exe`

### 分阶段实施路线

1. **Phase 1 — 最小闭环（MVP 跑通）**
   - 将控制中心迁回国内并套上 HTTPS；将 `43.166.168.114` 改造为首个海外出口节点（Linux 内核 `WireGuard` + `NAT` + 防火墙白名单 + 屏蔽内网段）。
   - 部署首台国内 NC 节点，用标准协议打通 `客户端 -> 国内 NC -> 海外出口 -> 公网`。
   - `account-server` 补充 `/api/exits` 与 `/api/connect/lease`；`apps/shell`（Rust 侧）托管 `sing-box.exe` 启停与异常退出清理，前端补齐 Token 自动刷新并点亮连接按钮。
2. **Phase 2 — 跨境电商核心能力与免运维**
   - 升级控制中心存储至 SQLite，支持 1 NC 对 N 海外出口、员工店铺权限分配与连接审计日志。
   - 补齐网关轻量 Agent，打通“一键安装接入”、“离职实时踢人”、“出口 IP 漂移检测告警”。
   - 客户端上线 Kill Switch（断线防 IP 泄漏）与三段链路诊断面板。
3. **Phase 3 — 企业 SSO、商业化与多端扩展**
   - 接入钉钉 / 飞书扫码登录（先支持企业自建应用，再上架应用市场），打通部门赋权与离职自动断网联动。
   - 启用多租户与 Freemium 配额控制（Windows 基础版免费引流，多端/多席位/多店铺/企业 SSO/风控功能收费）。
   - 扩展 macOS / Android / iOS 客户端支持，并在后台内置主流合规云/运营商链路的一键采购与接入引导。
