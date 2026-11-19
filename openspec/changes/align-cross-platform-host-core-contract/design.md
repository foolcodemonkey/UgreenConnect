## Context

当前项目的 Android 和 Windows 路径虽然平台外壳不同，但底层都依赖同一套 `Host + Core` 能力：

- `Host` 负责控制面编排、状态机、启动/停止和本地 API
- `Core` 负责真实数据面、规则、DNS、raw-ip、写回等执行
- 平台层只负责各自的 VPN/TUN/驱动外壳、前台服务或桌面进程集成

最近 Android 调试暴露出来的问题，并不只是 Android 平台问题，而是共享契约缺失的表现：

- `CONNECTED_CONTROL`、TUN attach、route 接管与“真实可上网”之间没有统一口径
- 诊断链路与真实连接链路不一致，导致误报
- 数据面接管后失败缺少统一保护与回滚策略
- 连接/断开/二次连接的成功标准没有共享测试兜底

因此，本次 change 的目标不是只修 Android 一侧，而是把这些问题上升为跨平台共享能力，再由 Android 和 Windows 做各自平台适配。

## Goals / Non-Goals

**Goals:**

- 定义 Android 和 Windows 共用的 Host/Core 连接状态语义
- 定义 Android 和 Windows 共用的 Host-owned auth/session 生命周期语义
- 统一“完整连接成功”的判断标准，引入数据面真实可用性校验
- 统一运行时诊断路径，确保诊断与真实连接链路一致
- 引入跨平台运行时保护和失败回滚要求
- 建立共享测试矩阵，覆盖共享语义和平台适配语义

**Non-Goals:**

- 本 change 不要求 Android 和 Windows 立即共用同一套平台外壳实现
- 本 change 不直接重写 Android `VpnService` 或 Windows 驱动/TUN 创建方式
- 本 change 不在第一阶段内承诺一次性解决所有 ROM、驱动和系统兼容性问题
- 本 change 不要求把所有现有调试日志立刻统一为同一格式，但要求统一关键语义

## Decisions

### 1. Separate control readiness, attach readiness, and dataplane health

共享运行时状态必须至少能区分以下阶段：

- 控制面未就绪
- 控制面已就绪
- 数据面允许 attach
- 数据面已 attach
- 数据面已通过健康校验
- 数据面失败并进入保护/降级/回滚

这意味着：

- `CONNECTED_CONTROL` 不是完整连接成功
- attach 成功不是完整连接成功
- route/VPN 接管成功不是完整连接成功

平台层可以有自己的展示字段，但不得改变上述共享语义。

### 2. Full connectivity MUST require a shared dataplane health gate

所有平台都必须遵守一个统一原则：

- 只有当共享健康检查通过时，才允许进入完整“已连接可用”语义

该健康闸门至少要能覆盖：

- 控制面信息是否足以支撑真实数据面
- attach 后数据面是否完成最小流量闭环
- 平台接管后的默认流量是否能成功出站并拿到有效回包或探活结果

如果健康闸门未通过，系统必须进入：

- `degraded`
- `stub`
- `protected rollback`

中的某一种，而不是继续伪装成完整连接成功。

### 3. Diagnostics MUST use the same logical route as production connectivity

诊断系统必须遵循“与真实链路同路径”的规则。

具体要求：

- 如果共享运行时通过本地 Host API 暴露状态，诊断也必须通过该本地 Host API 读取
- 如果某些状态来自共享 runtime 文件或本地 sidecar，诊断必须显式读取同一来源
- 诊断不得把“远端 HTTP 成功/失败”误当作“本地 Host/Core 成功/失败”

该原则的目的是让诊断成为可信事实源，而不是另一套旁路逻辑。

### 4. Runtime protection is a shared Host/Core responsibility

无论 Android 还是 Windows，只要平台层已经把用户流量接管到共享数据面，就必须有统一保护原则：

- 数据面探活失败时，`Host` 必须能识别失败并上报保护态
- `Core` 必须能把数据面不可用、无出口、无回包、attach 失败等信号回传给 `Host`
- 平台层必须根据共享保护态执行本平台动作

平台动作可以不同：

- Android 可撤销 `VpnService`、detach fd、恢复默认网络
- Windows 可回滚路由、停止隧道、恢复本地网络出口

但保护触发条件、状态语义和错误分层必须统一。

### 5. Shared tests come first; platform tests follow

测试策略分为三层：

1. Host/Core 共享单元测试
2. 平台适配层测试
3. Android/Windows 端到端测试

优先级上，必须先把共享语义通过自动化测试固定下来，再补平台测试。否则会出现 Android 修一套、Windows 修一套、两边都不稳定的问题。

共享单元测试至少应覆盖：

- 连接状态机迁移
- 健康校验状态迁移
- 诊断路径选择
- 保护态与回滚条件
- 二次连接和残留会话清理

### 6. Existing Android change becomes a platform-specific realization of this contract

此前的 `android-end-to-end-integration` change 仍然有效，但应被视为平台实现层 change，而不是共享语义最终来源。

今后应形成两层关系：

- 本 change：共享层契约、测试矩阵、保护原则
- Android change：Android 如何实现该契约
- Windows 后续 change：Windows 如何实现该契约

### 7. Host MUST own runtime auth/session lifecycle

跨平台运行时层必须统一一个原则：

- 本地 `Host` 才是运行时登录态的事实源

Windows 目前已经基本遵守这一点：

- UI 直接调用本地 `Host` 的 `/api/login`
- `Host` 在 `handleLogin()` 中转发远端认证请求
- `authGateway.captureTokens()` 统一更新内存 session、持久化 `auth-session.json`、触发 `onSessionChanged`

Android 当前则存在明显偏差：

- App 先直接调用远端 `/login`
- token 先落在 `AuthStore`
- 再通过 `HostSessionSync` 尝试把 session 旁路同步给 `Host`

这种模式的主要问题是：

- `Host` 与 App 会持有两份 session 生命周期
- `Host` 内存态是否已拿到登录态，取决于额外同步是否成功
- `message pump`、warmup、runtime cache hydrate、stale-session 清理等 Host 副作用无法稳定绑定到登录成功这个事实
- 当旁路同步接口缺失或失败时，平台只能通过重启 Host 的方式强制重新读盘，放大二次连接风险

因此，本 change 规定：

- 平台登录、刷新、退出等运行时认证动作必须优先通过本地 `Host` API 驱动
- `Host` 必须负责：
  - 远端认证请求转发
  - token 内存更新
  - `auth-session.json` 持久化
  - `onSessionChanged` 回调触发
  - 与 session 变化绑定的 message pump / warmup / runtime cache 副作用

### 8. Android MUST migrate from session sync to host-owned auth flow

Android 迁移到方案 B 时，建议按以下顺序落地：

1. 保留现有 Host 侧 `/api/login`、`/api/token/refresh`、`/api/logout`、`/api/account`、`/api/password` 语义作为统一入口
2. 让 Android `LoginApi`、`AuthApi`、`AccountApi`、`HeartbeatManager` 优先改走本地 Host 路径
3. 让 App 侧 `AuthStore` 从“运行时事实源”降级为“展示和冷启动缓存”，避免再作为 Host 连接前提
4. 将 `HostSessionSync` 标记为过渡期兼容逻辑，最终从 steady-state 连接链路移除

迁移完成后，Android 应满足：

- 登录成功时不再依赖额外 `/api/host/session`
- `runtime/status.loginState` 与平台 UI 登录态一致
- 二次连接时不会再出现 `404 -> Host 重启` 的旁路噪音
- 会话变更后的 warmup、message pump、runtime cache 动作都由 `Host` 统一触发

### 9. Platform-owned cache is allowed, platform-owned runtime session is not

平台层仍可以保留少量本地缓存，但职责要重新收窄：

- 允许缓存：
  - 用户名
  - 显示昵称
  - 终端码
  - 只用于 UI 首屏展示的最近一次登录信息
- 不允许缓存并直接支配运行时语义：
  - “Host 当前是否已登录”
  - “是否可以开始连接”
  - “是否应启动 message pump / warmup”
  - “会话刷新是否已经生效”

统一原则是：

- 平台缓存可以服务 UI
- 运行时 session 必须服务 `Host + Core` 真实控制链路

### 10. Platform business entrypoints SHOULD converge on local Host APIs

Android 和 Windows 的平台壳实现可以不同，但凡是会影响运行时登录、连接前置条件、账号语义或版本/终端上下文的业务请求，都应优先通过本地 `Host` 统一发起。

具体边界如下：

- 应收敛到本地 `Host` 的入口：
  - `/api/login`
  - `/api/token/refresh`
  - `/api/logout`
  - `/api/account`
  - `/api/heartbeat`
  - `/api/terminal`
  - `/api/version/{app}/{platform}`
- 应继续保留在平台壳的动作：
  - Android `VpnService` 授权
  - Android TUN fd/bridge attach、detach
  - Android 前台服务和进程保活控制
  - Windows 页面导航、窗口状态和桌面交互

这样设计的原因是：

- 统一业务入口后，Android 和 Windows 可以复用同一套 Host outbound、鉴权、cookie/header、日志与错误分层
- 登录上下文和运行时上下文都走同一本地入口，诊断更容易做到“同链路、同事实源”
- 平台层仍可保留自己必须掌握的系统集成动作，不会为了“对齐”而破坏 Android/Windows 各自的系统职责边界

对 Android 的直接影响是：

- 除平台壳动作外，App 不应继续直接调用远端业务 API
- `TerminalApi`、`VersionApi` 需要与已迁移的 `LoginApi`、`AuthApi`、`AccountApi`、`HeartbeatManager` 一样，优先走本地 Host 路径
- UI 是否已登录、是否可以继续连接、是否应启动心跳，仍应以 Host 暴露的 runtime/connect 状态为准，而不是以 App 本地网络请求结果自行推断

### 11. Host MUST distinguish local NEL pending from route-table pending

连接时序继续收敛后，`links`、`route target` 和 `local NEL` 不再被视为同一种 pending。

约束如下：

- 当 `links` 已到位、延迟 route finalize 已启动，但 `local NEL` 仍未解析完成时，`Host` 必须暴露 `LOCAL_NEL_PENDING`
- 当 `local NEL` 已就绪，但 route-table finalize/apply 仍待完成时，`Host` 才暴露 `ROUTE_TABLE_PENDING`
- `Host` 对外状态至少要补以下字段：
  - `localNELReady`
  - `localNELUpdatedAt`
  - `localNELPendingReason`
  - `routeFinalizeWaitingOn`
- 当异步 `resolveAndRegisterLocalNEL()` 成功写入 `lastNELRaw` 后，`Host` 必须主动触发一次 deferred finalize rerun，而不是只等待下一次 backoff

这样做的目的有两点：

- 让 Android/Windows/UI/diagnostics 能区分“本地 NEL 尚未产出”和“路由表仍在收敛”
- 缩短 `local NEL` 刚到位但 route finalize 仍在退避睡眠中的额外等待时间

### 12. Android logout MUST converge on auth-first, cleanup-best-effort semantics

Android 平台仍需要保留自己的 `VpnService`/TUN 清理动作，但普通 `logout` 的成功语义必须向 Windows 收敛。

具体要求：

- 普通 `logout` 的成功判定只绑定 Host `/api/logout`
- `/api/logout` 成功后，UI 必须立即停止 heartbeat、清理平台登录态并回到登录页
- 后续 `detach + vpn stop + /api/host/disconnect` 作为后台 best-effort cleanup 执行
- `HostConnectApi.stopCore()` 必须从普通 `logout` 主链移出，只保留给 `quit app`、显式故障恢复或维护/reset 路径
- cleanup 失败或超时应表现为 warning，而不是重新定义“退出登录失败”

这样既能保留 Android 的平台壳职责，也能避免把 Windows 没有的重清理链错误绑定成普通退出登录的成功条件。

## Risks / Trade-offs

**Risk: 共享语义收得太大，短期落地成本上升**
如果一次性把所有平台细节都纳入共享契约，change 会失控。
-> 缓解：只统一语义和验证标准，不统一所有平台 API 细节。

**Risk: 平台层已有逻辑与共享语义不完全一致**
Android 和 Windows 已有实现可能会出现历史包袱。
-> 缓解：允许短期平台内部保留过渡逻辑，但对外状态和测试口径必须统一。

**Risk: 健康探测定义过弱或过强**
定义过弱无法解决“已连接但不可用”，定义过强会导致误判。
-> 缓解：先定义最小健康闭环，再按平台逐步扩展。

**Trade-off: 先补共享测试会推迟部分平台 UI 调整**
短期内看起来不像“功能交付”，但长期回报更高。
-> 取舍：优先把 Host/Core 契约和测试收住，再放大平台优化。

**Risk: Android 登录路径切到本地 Host 后，Host 启动时序会暴露更多 readiness 问题**
平台登录以前直接打远端，迁移后会先依赖本地 Host API 可用。
-> 缓解：把 `/health` 与 `/runtime/status` 的 Host readiness 校验纳入登录前置流程，并补启动/冷启动测试。

**Trade-off: 方案 B 会让 Android 短期改动面扩大**
不仅要动连接链路，还会动登录、刷新 token、退出和部分 UI 状态来源。
-> 取舍：用更大的改动面换取长期统一的 Host-owned session 契约，减少额外 session sync 和重启兜底。 
