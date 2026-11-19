## Why

当前 `UgreenConnect` 的 Android 和 Windows 最终都建立在同一套 `Host + Core` 运行模型之上，但两端对“连接成功”“数据面可用”“诊断失败”“运行时回滚”和“测试覆盖”的口径仍然不一致。

最近的 Android 运行时调试已经暴露出几个高风险信号：

- 控制面、`VpnService`、TUN attach 都成功后，真实外网仍然可能不可达
- 诊断请求与真实连接链路不一致，导致诊断结论失真
- 全局路由接管后缺少健康闸门和失败回滚，可能直接造成整机断网
- Android 当前登录态先由 App 直接写入自身存储，再通过 `HostSessionSync` 旁路同步给 Host，导致 `Host` 与平台 App 的 session 生命周期分叉
- 当 Android 侧尝试使用并不存在的 `/api/host/session` 时，会触发 `404 -> 重启 Host` 的兜底路径，进一步污染二次连接稳定性和本地端口占用行为
- 平台层已经开始补状态机和兜底逻辑，但这些语义没有上升为跨平台共享契约
- Android 端与 Windows 端都缺少针对 Host/Core 共享语义的单元测试和集成测试

如果继续按平台分别修补，会产生以下长期问题：

- Android 和 Windows 的“已连接”口径继续漂移
- 某个平台修复数据面健康问题后，另一个平台继续保留同类风险
- 诊断链路不能作为可信事实源
- 登录态事实源和连接事实源继续分裂，`Host` 无法稳定驱动 message pump、warmup、runtime cache 和 stale-session 清理
- 共享层回归缺少自动化测试，后续每次改动都需要靠手工联调兜底

## What Changes

### 1. Define a unified cross-platform Host/Core runtime contract

为 Android 和 Windows 引入统一的 Host/Core 连接与运行时契约，至少收敛以下共享概念：

- 控制面就绪
- 数据面允许 attach
- 数据面已 attach
- 数据面已通过健康校验
- 已进入回滚/降级/保护态

该契约要求平台层不得各自发明另一套“已连接”语义。

### 2. Add shared dataplane health validation before claiming full connectivity

把“数据面真实可用性”上升为共享层要求，`Host` 在宣告完整连接成功前，必须具备统一的数据面健康校验语义。

至少需要约束：

- 控制面 ready 不等于完整连接成功
- attach 成功不等于完整连接成功
- 路由接管成功不等于完整连接成功
- 真实探活失败时必须能进入明确的失败或降级态

### 3. Align diagnostics with the real connection path

所有平台的运行时诊断必须与真实连接链路保持一致，避免：

- 真实连接走本地 Host API，诊断却走远端 HTTP
- 真实控制面和诊断控制面引用不同路径
- 诊断输出无法反映数据面真实状态

### 4. Introduce runtime protection and rollback requirements

对所有平台统一规定运行时保护原则：

- 路由/VPN 接管后如果健康探测失败，必须进入保护态
- 保护态必须能区分“控制面存活但数据面不可用”
- 平台层必须执行适合自身的回滚动作，例如撤销 VPN、恢复默认路由、detach 数据面、停止会话或进入 degraded/stub

### 5. Define a shared testing strategy for Host/Core semantics

建立一套跨平台测试分层：

- Host/Core 共享单元测试
- 平台适配层测试
- Android/Windows 端到端联调测试

要求对以下共享问题补测试：

- 连接状态机
- 数据面健康闸门
- 诊断路径一致性
- 运行时保护与回滚
- 二次连接/残留会话清理

### 6. Make Host the owner of runtime auth/session lifecycle

为 Android 和 Windows 统一规定：运行时登录态必须由本地 `Host` 持有和驱动，而不是由平台 App 在外部维护一份独立 session 再尝试回灌。

该变更至少要求：

- 平台登录、刷新、退出等运行时认证动作优先走本地 `Host` API
- `Host` 成功获取 token 后，必须由 `authGateway` 统一更新内存 session、持久化 `auth-session.json` 并触发现有 session change 回调
- 平台层可以缓存展示所需的账号信息，但不得绕过 `Host` 发明第二套运行时登录态
- Android 需要从 `App -> remote /login -> HostSessionSync` 迁移为 `App -> local Host /api/login|/api/token/refresh|/api/logout`

### 7. Converge platform business entrypoints on local Host APIs

跨平台对齐的目标不应是把 Android `VpnService`、Windows 路由壳、页面跳转等平台动作强行搬进 `Host`，而是把会影响运行时语义的一组业务入口统一收敛到本地 `Host`。

这意味着：

- `Host` 应成为 Android 和 Windows 的统一业务入口，至少覆盖登录上下文、认证、账号、心跳、连接状态与版本/终端码等请求
- Android 当前仍由 App 直连远端的 `terminal`、`version` 等登录上下文请求，应继续迁移为 `App -> local Host -> remote business API`
- 平台层保留自己的壳动作，例如 Android `VpnService` 授权、TUN fd 传递、前台服务生命周期，以及 Windows 桌面导航和窗口交互
- 平台 UI 不应继续以“自己直连远端并自行推断运行时状态”的方式定义连接/登录事实源

### 8. Make local NEL pending and logout cleanup semantics explicit

最近一轮 Android 真机验证暴露出两个新的共享/平台边界问题：

- Host 在 `links` 已到位但 `local NEL` 仍异步解析时，会过早进入 `ROUTE_TABLE_PENDING`，导致 UI 只能看到“连接中/路由未就绪”，却无法区分真正卡在 `local NEL` 还是卡在路由表
- Android 普通退出登录当前仍绑定 `detach + vpn stop + disconnect + stopCore` 串行清理链，明显重于 Windows 的 `logout + best-effort disconnect`，在失败场景下会把“退出成功”误伤成“退出卡住”

因此本次 change 继续补充两条约束：

- `Host` 必须把 `LOCAL_NEL_PENDING` 与 `ROUTE_TABLE_PENDING` 区分暴露，并提供 `localNELReady/localNELUpdatedAt/localNELPendingReason/routeFinalizeWaitingOn` 一类可观测字段
- Android 普通 `logout` 必须以 Host-owned auth/session 清理成功为准，平台壳与 Host 断连清理降级为后台 best-effort；`stopCore` 不再作为普通退出登录的成功前提

## Capabilities

### New Capabilities

- `cross-platform-host-core-runtime-contract`: 规范 Android 和 Windows 共用的 Host/Core 连接语义、数据面健康校验、诊断一致性、运行时保护和测试矩阵

### Modified Capabilities

- `android-end-to-end-integration`: 需要对齐新的共享运行时契约和测试要求
- `cross-platform-host-core-runtime-contract`: 需要显式纳入 Host-owned auth/session lifecycle 约束

## Impact

- `UgreenConnectHost/*` - 共享连接状态机、数据面健康校验、保护态和错误模型
- `UgreenConnectCore/*` - 共享数据面健康探针、attach 后可用性语义和失败回传
- Android 宿主 App - `VpnService`、本地 API 接线路径、登录态接入、登录上下文入口 Host 化、attach 后健康校验与回滚
- Windows Host/UI - 本地服务连接语义、Host-owned login/session 生命周期、健康态展示、数据面失败保护与恢复
- Android / Windows 调试和日志体系 - 统一诊断路径与运行态字段
- 自动化测试工程 - 共享单元测试、平台层测试、端到端测试矩阵
