# Windows Client Dataplane Specification

## ADDED Requirements

### Requirement: 连接契约本地渲染与 sing-box 托管
Windows 客户端（`apps/shell`）SHALL 将控制中心 `POST /api/connect/lease` 返回的平台无关连接契约本地渲染为适配 Windows `wintun` 的 `sing-box`（v1.14.4）配置（统一 `MTU=1280`），并管理 `sing-box.exe` 的启动、停止与状态回传。

#### Scenario: 用户点击连接并访问海外站点
- **WHEN** 用户在 Windows 客户端选择已授权的店铺出口并点击“连接”
- **THEN** 客户端 SHALL 拉取最新连接租约，生成本地 `sing-box` 配置并启动 TUN 隧道，使海外业务流量经国内 NC 与指定海外出口发出，且控制中心与国内办公流量保持直连

### Requirement: 极简守护服务与崩溃防断网清理
正式发布版 Windows 客户端 SHALL 采用“普通用户态 Tauri UI + SYSTEM 权限极简守护服务（`ugreen-daemon`，Named Pipe 通信）”模型以避免日常 UAC 弹窗；守护进程启动 `sing-box.exe` 时 MUST 绑定 Windows Job Object（`JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`），且 MUST NOT 修改 Windows 系统代理注册表或物理网卡静态 DNS。

#### Scenario: 客户端或守护进程异常强杀后电脑不残留断网
- **WHEN** 守护进程或客户端发生崩溃或被强制结束
- **THEN** 操作系统内核 MUST 随 Job Object 自动销毁 `sing-box.exe` 与 `wintun` 虚拟网卡，相关路由自动清除，用户物理网卡网络立即恢复正常

### Requirement: 三层 Kill Switch、合规白名单与防 WebRTC 泄漏
客户端渲染的 `sing-box` 路由与 DNS 策略 MUST 采用 `gvisor` TUN 协议栈与 `RealIP + 隧道内 dns-remote`（规避 FakeIP 特征及企业安全软件拦截 `system` 栈 TCP），默认支持合规 `whitelist_only` 模式（仅放行跨境电商与企业 AI/研发业务包及自定义 `proxyDomains` 走 `wireguard-exit`，国内办公直连，未授权海外站点在 DNS 层默认 `reject`）并实施防泄漏：业务流量禁止回落 `direct`；海外域名 DNS 强制经隧道解析；默认拦截 WebRTC STUN（UDP `3478` / `19302`）防止暴露真实国内 IP；收到控制中心出口 IP 漂移熔断指令时立即断开连接并向用户弹窗告警；手动断开时 MUST 上报 `POST /api/connect/disconnect` 完成源 IP 审计留痕。

#### Scenario: 合规白名单模式下拦截未授权海外站点与 WebRTC 探测
- **WHEN** 客户端收到 `routing.mode=whitelist_only` 与 `blockWebrtcStun=true` 的连接契约
- **THEN** 渲染出的 `sing-box` 配置 MUST 使用 `stack=gvisor`，将 `amazon.com`、`openai.com`、`google.com` 等业务包域名经 `wireguard-exit` 隧道解析并路由，将 UDP `3478`/`19302` 标记为 `reject`，且未命中白名单的域名在 DNS 层返回 `reject`

#### Scenario: 隧道中断时阻止海外店铺域名回落国内宽带
- **WHEN** 用户已连接美国 1 号店且海外出口或跨境链路突然中断
- **THEN** 发往 Amazon/TikTok 等海外域名的流量 MUST 在隧道内丢弃而非回落至国内本地宽带，避免暴露国内真实 IP

### Requirement: Token 自动续期与控制面异常容灾
客户端 SHALL 在 `accessToken` 临近过期时调用 `/api/token/refresh` 自动续期，且 MUST NOT 在 `localStorage` 中明文保存用户密码；心跳遇网络抖动或 `5xx` 时 MUST NOT 断开已建立的 `sing-box` 隧道，仅在收到明确 `401`（离职被踢/改密/禁用）时立即停止 `sing-box` 并退回登录页。

#### Scenario: 离职被踢后客户端立即切断数据面
- **WHEN** 管理员踢出该用户且客户端下次心跳或刷新收到 `401 Unauthorized`
- **THEN** 客户端 MUST 立即停止本地 `sing-box.exe` 进程、清理会话并跳转回登录页

### Requirement: 三段链路可视化诊断
客户端主界面 SHALL 展示 `本机网络 -> 国内入口 NC -> 海外出口（含当前出口 IP）` 三段连通性与延迟状态，当任意一段异常时明确提示故障位置。

#### Scenario: 出口异常时界面准确指出故障段
- **WHEN** 本机到国内 NC 正常但国内 NC 到海外出口超时
- **THEN** 客户端诊断面板 SHALL 将第 1 段显示正常、第 2 段标红并给出清晰排查提示
