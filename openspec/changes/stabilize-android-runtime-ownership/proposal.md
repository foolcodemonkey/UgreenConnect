## Why

Android 真机验证已经确认首连可以成功走到代理数据面，但“断开后再次连接”仍会被旧的 Host 异步任务污染。

当前现场证据显示：

- 首连曾进入 `CONNECTED_CONTROL -> TUN attach -> full dataplane`
- 断开链路执行了 `detach + /api/host/disconnect`
- 断开后旧的 deferred route finalize goroutine 仍继续写 `ROUTE_TABLE_SYNCING / ROUTE_TABLE_PENDING`
- Android 侧再次连接时看到 Host 仍处在路由同步或 attach 未准备状态，导致 UI 卡在连接中或连接失败

这不是 UI 样式或按钮逻辑问题，而是 Android 过渡架构下的 runtime 生命周期所有权问题：

- `VpnService` 拥有 Android TUN fd
- Host 拥有连接状态机、route finalize、message pump、data-plane apply 等异步任务
- UI 通过 manager 间接驱动 Host 和 VpnService
- 断开时如果 Host 内部异步任务没有被严格取消，就会把已经断开的状态重新写回 pending/connect-like state

Windows 暂时没有暴露同样问题，不代表共享代码没有风险。Windows 的运行模型更接近单一服务进程 owner，UI 只 RPC 给服务，服务统一管理 route/Wintun/Core 生命周期；Android 当前则是 Host 与 VpnService 分担数据面所有权，天然更容易出现异步任务越权写状态。

因此本 change 同时解决两个层次的问题：

1. 近期止血：给 Host 连接/数据面异步任务增加 generation/cancel 语义，保证断开、退出、重连后旧任务不能污染新状态。
2. 中长期架构：明确 Android 目标架构应逐步迁移为 `VpnService` runtime owner，更接近 mihomo 原生 Android 客户端的开关体验。

## What Changes

### 1. Stabilize current Host async lifecycle

Host 必须为连接级、数据面级后台任务增加独立 generation 或 cancellation guard。

当前 `sessionGeneration` 只代表登录 session 生命周期，不足以覆盖用户点击断开、快速重连、VPN revoke、App 退出等连接生命周期变化。新的连接/数据面 generation 必须覆盖：

- `startDeferredRouteTableFinalize`
- foreground data-plane pending apply
- deferred data-plane apply
- route-table retry/backoff loop
- 任何会调用 `setConnectState()` 写入连接态的异步 worker

### 2. Preserve Windows compatibility

本 change 第一阶段不得改变 Windows 的进程模型、编译产物或 UI/服务边界。

Windows 仍保持：

- Windows 编译出既有 exe/service 产物
- Windows UI 通过现有服务/Host 控制 runtime
- Windows route/Wintun 生命周期继续由 Windows runtime owner 管理
- 共享 Host 修复必须用平台无关的 generation/cancel 语义实现，不引入 Android-only 条件破坏 Windows

### 3. Keep Android UI and business flow unchanged

第一阶段只修 runtime 内部状态污染，不改变：

- UI 样式
- UI 页面结构
- 登录、退出、连接、断开按钮的用户可见流程
- AppRootScreen 的可见行为

AndroidConnectionManager 和 ProcessRuntimeBackend 可以继续作为过渡层，但不得把 Host 专属细节重新泄漏到 UI public surface。

### 4. Define Android target architecture

Android 长期目标应从当前过渡模型：

`UI -> AndroidConnectionManager -> HostService -> Host -> Core`

逐步迁移为：

`UI -> AndroidConnectionManager -> UgreenConnectVpnService -> AndroidRuntime`

其中 `UgreenConnectVpnService` 是 Android runtime owner，负责：

- 启动/停止 runtime
- 创建和关闭 TUN fd
- attach/detach Core
- 取消 runtime scope 下所有连接/数据面任务
- 对 UI 暴露单一 snapshot

最终 JNI 形态应为：

- Android 编译出一个 runtime `.so`
- Host/Core 合并为 VpnService 内 native runtime
- JNI 边界只暴露 runtime lifecycle、connect/disconnect、status、protect/uid capability
- UI 不直接集成 Host/Core native 库

### 5. Keep cross-platform source strategy

同一份 Go/共享代码仍应支持多目标构建：

- Windows：编译为现有 Host/Core exe 或服务进程模型
- Android Phase 1：继续使用 ProcessRuntimeBackend 和 lib-as-executable 模型
- Android Final：编译为 VpnService 内 runtime `.so`

平台差异通过构建入口、platform adapter 和 runtime backend 隔离，不通过分叉业务逻辑解决。

### 6. Stabilize Android capability socket lifecycle

Android native runtime 验证中又暴露了一个新的真实边界：`protect(fd)` 和 owner uid 查询所依赖的 `LocalServerSocket` capability endpoint，不能在普通断开/重连中反复 stop/rebind。

真机证据显示，per-session cleanup 方案即使执行 `close()` + join，`accept()` 线程仍可能在设备上短时间存活，随后重连再次绑定同名 abstract socket 会触发：

- `Address already in use`
- 连接长期卡在连接中或直接失败

因此当前接受的过渡方案是：

- capability socket server 跟随 `VpnService` / app process 生命周期长驻
- 普通 disconnect 只执行 native dataplane detach、关闭 TUN fd、发布 disconnected 状态
- `protect` / owner uid socket 只在 `onRevoke()`、`onDestroy()` 或进程退出时释放
- `start()` 必须幂等，快速重连复用已有 capability endpoint

这不是兜底回多进程方案，而是对齐 mihomo 类 Android 客户端的关键所有权：TUN fd 是每次连接的短生命周期资源，capability endpoint 是 VpnService runtime 的长生命周期能力。

## Capabilities

### New Capabilities

- `android-runtime-ownership`: 规范 Android 当前过渡修复、Host 异步任务 cancellation、Windows 兼容边界，以及未来 VpnService-owned runtime 目标架构

### Related Capabilities

- `cross-platform-host-core-runtime-contract`: 提供 Host/Core 共享连接语义、状态模型、诊断和保护态约束
- `android-end-to-end-integration`: 承接 Android 平台集成、真机验证和回归测试

## Impact

- `UgreenConnectHost/main.go`
  - 新增连接/数据面 generation 或 cancel guard
  - 断开、退出、重连时使旧异步任务失效
  - 旧任务写状态前必须验证 generation
- `UgreenConnectHost/*_test.go`
  - 补 reconnect / stale async worker 回归测试
  - 覆盖 deferred route finalize 断开后不能写回 pending state
- `android_ugreenconnect/app/src/main/java/.../runtime/android/*`
  - 保持 manager/backend 过渡抽象，不暴露 Host 专属状态
- `android_ugreenconnect/app/src/main/java/.../vpn/*`
  - 目标架构阶段逐步收敛到 VpnService runtime owner
  - `protect` / owner uid capability socket 采用 VpnService/app process 长生命周期，不在普通断开/重连中反复 bind
- Windows
  - 不改变第一阶段运行时模型
  - 需要跑 Host Go 测试，确认共享修复不破坏 Windows 语义
