## Current Diagnosis

### Observed Android failure

首连成功后，用户点击断开，再次点击连接失败或长期卡在连接中。

真机现场显示：

- Host/Core 进程存在且 ready
- `host-runtime.json` 中 `ready=true`
- `dataplane-spec.json` 中 `controllerMeta.state=ROUTE_TABLE_SYNCING`
- `controllerMeta.errorCode=ROUTE_TABLE_PENDING`
- `controllerMeta.errorMessage=attempt=N err=route pending: local nel not ready`
- `controllerMeta.androidTunAttachMode=stub`
- `core-tun-bridge.json` 中 `attached=false`

Host 日志显示首连已经到达 attach-ready/full-like 状态，随后断开进入 `DISCONNECTED`，但旧的 route finalize retry loop 又继续把状态写回 `ROUTE_TABLE_SYNCING`。

### Root cause

`startDeferredRouteTableFinalize()` 使用 `sessionGeneration` 保护异步任务。但 `sessionGeneration` 表达的是登录 session 生命周期，不表达一次连接生命周期。

用户点击断开时：

- `disconnectOrchestrate()` 会设置 `DISCONNECTED`
- `resetDataPlaneRuntimeState()` 会清理部分内存字段
- 但已经启动的 goroutine 不会被真正取消
- 因为 session 没变，旧 goroutine 的 `sessionGeneration` 检查仍然通过
- 旧 goroutine 睡醒后继续调用 `setConnectState("ROUTE_TABLE_SYNCING", "ROUTE_TABLE_PENDING", ...)`

所以 Android 第二次连接读到的是旧 worker 写回的 pending state，而不是干净的 disconnected state。

## Phase 1 Design: Host Connection Generation

### Add connection/data-plane generation

在 Host supervisor 中新增连接级 generation，例如：

```go
connectionGeneration uint64
```

或更明确地命名为：

```go
dataPlaneGeneration uint64
```

推荐语义：

- `sessionGeneration`: 登录 session 生命周期
- `connectionGeneration`: 用户一次连接/断开生命周期
- `dataPlaneGeneration`: 数据面 attach/apply/finalize 生命周期

第一阶段可以只加一个 `connectionGeneration`，覆盖当前 bug；如果实现时发现 data-plane worker 与 connect worker 差异明显，再拆成两个。

本轮实现采用单一 `connectionGeneration`，并额外记录 pending data-plane apply 所属 generation，保证旧 timer 不会挡住新 generation 的调度。

### Increment generation on lifecycle boundaries

必须在以下边界推进 generation：

- connect orchestration 开始前
- disconnect orchestration 开始时
- logout/session replacement 清理前
- shutdown runtime / stop core 前
- Android detach/stop tunnel 会触发 Host disconnect 时

目标是：任何旧连接遗留 worker，在用户明确断开或新连接开始后都不能再写入当前状态。

### Guard async workers

所有异步 worker 启动时捕获 expected generation：

```go
generation := s.currentConnectionGeneration()
go func(expected uint64) {
    if !s.isConnectionGenerationCurrent(expected) {
        return
    }
    ...
}(generation)
```

并且在每次关键写状态前重新检查：

- `setConnectState`
- `tryApplyDataPlaneAfterRuntimeUpdate`
- `tryApplyDataPlaneAfterACCPush`
- 写 `dataplane-spec.json`
- 修改 `tunAllowed`
- 触发 rerun/pending apply

### Make stale worker exit silent and observable

旧 worker 应该：

- 不再写 pending/degraded/connected 状态
- 不再触发 rerun
- 记录 info/debug 日志，例如 `route finalize discarded: stale connection generation`
- 不作为错误返回给 UI

### Preserve state semantics

断开完成后终态必须稳定为：

- `DISCONNECTED`
- `androidTunAttachReady=false`
- `routeTableReady=false`
- `attachMode=blocked` 或等价 disconnected/stub 状态

旧任务不得把该终态回写为：

- `ROUTE_TABLE_SYNCING`
- `CONNECTED_CONTROL`
- `APPLYING_CORE_CONFIG`
- `DATA_PLANE_CONNECTING`

## Phase 1 Windows Compatibility

本修复必须是共享 Host 状态机层面的 lifecycle guard，不应改变 Windows 的平台模型。

Windows 不应受到以下影响：

- 不改变 exe 数量
- 不改变服务进程模型
- 不改变 UI 到服务的调用方式
- 不改变 Wintun/route owner
- 不引入 Android-only 编译分支作为主要机制

Windows 受益点：

- 快速断开/重连时旧 worker 更难污染状态
- 共享状态机对 stale async work 更稳

验证要求：

- `go test .` in `UgreenConnectHost`
- 如有 Windows 专属 Host/Core 测试，继续跑对应测试
- 若修改触及共享连接状态机，补测试不能只覆盖 Android case

## Phase 2 Design: Stronger Android Orchestration Boundary

在 ProcessRuntimeBackend 仍存在的阶段，Android 应保持以下边界：

- UI 只依赖 `AndroidConnectionManager`
- manager 只消费 `AndroidRuntimeBackend`
- `ProcessRuntimeBackend` 内部可以使用 `HostConnectApi`、`UgreenConnectHostService`、`UgreenConnectCoreTunBridge`
- Host/Core 专属模型不得进入 UI public surface
- 登录、退出、连接、断开的用户可见流程保持不变

需要继续收口：

- `afterLogin()` 仍是阶段性折中，不代表认证编排长期属于 connection manager
- `restore()` 继续保持轻量恢复，不自动修复
- `UgreenConnectApp` 强启动策略后续在所有 runtime entrypoint 覆盖后再删

## Phase 3 Target Architecture: VpnService Runtime Owner

目标 Android 架构应类似 mihomo 原生 Android 客户端：

```text
UI
  -> AndroidConnectionManager
    -> UgreenConnectVpnService
      -> AndroidRuntime
        -> NativeRuntimeBackend / ProcessRuntimeBackend
          -> Core runtime
```

### Ownership

`UgreenConnectVpnService` 应成为 Android runtime owner：

- 拥有 TUN fd 生命周期
- 拥有 runtime coroutine/scope lifecycle
- 负责启动/停止 native/process runtime
- 负责 attach/detach
- 负责 cleanup/rollback
- 向 manager 暴露 snapshot

Host/Core 不应在 Android 上继续作为远离 VpnService 的独立 lifecycle owner。

### Owner contract vs JNI contract

这里必须分成两层：

- `AndroidRuntimeOwner`: Android/VpnService 生命周期所有权接口
- `NativeRuntimeBackend`: JNI/native runtime 调用接口

`AndroidRuntimeOwner` 负责：

- VPN 授权前置检查
- TUN fd 创建、持有、关闭
- runtime scope/generation/cancel
- disconnect/revoke/shutdown cleanup
- 输出 VpnService-owned snapshot

`NativeRuntimeBackend` 只负责：

- 启动或停止 native runtime
- 把 `dataplaneSpecJson` 和 `tunFd` 交给 `.so`
- 返回 native runtime status
- 通过 capability 注册拿到 `protect(fd)` 和 owner uid 查询能力

禁止让 UI 或 `AndroidConnectionManager` 直接持有 JNI surface；JNI surface 必须被 VpnService runtime owner 包住。这样后续 `ProcessRuntimeBackend` 切到 `NativeRuntimeBackend` 时，上层连接流程不需要再次重写。

当前代码先新增 contract，不立即替换现有 ProcessRuntimeBackend 路径：

```kotlin
interface AndroidRuntimeOwner {
    suspend fun prepare(activity: Activity): BackendResult
    suspend fun startRuntime(context: Context): BackendResult
    suspend fun connectDataplane(context: Context): VpnServiceRuntimeSnapshot
    suspend fun disconnect(context: Context): VpnServiceRuntimeSnapshot
    suspend fun restore(context: Context): VpnServiceRuntimeSnapshot
    suspend fun shutdown(context: Context): BackendResult
}

interface NativeRuntimeBackend {
    fun registerCapabilities(capabilities: NativeRuntimeCapabilities): BackendResult
    fun startRuntime(bootstrapJson: String): BackendResult
    fun connect(dataplaneSpecJson: String, tunFd: Int): BackendResult
    fun disconnect(): BackendResult
    fun stopRuntime(): BackendResult
    fun status(): BackendStatus
}
```

过渡实现采用 `ProcessVpnServiceRuntimeOwner`：

- `AndroidConnectionManager` 通过 owner 调用 VPN prepare/start/attach/detach/stop/shutdown
- `ProcessRuntimeBackend` 继续封装当前 Host/Core 进程和 bridge 细节
- 用户可见连接、断开、退出流程不变
- 这一步先把 manager 到 runtime 的入口收拢到 owner，不代表 `UgreenConnectVpnService` 已经完全拥有 runtime scope
- 后续再把 owner 实现移动到真实 `UgreenConnectVpnService` 生命周期内，并处理 service revoke、scope cancel、foreground lifecycle

### UI control responsiveness

目标体验：

- UI 点击连接：启动 VpnService runtime，创建 TUN，启动/attach runtime
- UI 点击断开：VpnService 立即关闭 TUN fd，取消 runtime scope，停止/park runtime
- UI 状态以 VpnService/runtime snapshot 为准

这会比当前 `UI -> manager -> Host API -> VpnService fd attach -> Host async finalize` 少一层异步协调，开关 VPN 网卡更直接。

### JNI final form

最终 JNI 形态：

- Host/Core 合并为一个 Android runtime `.so`
- `.so` 集成在 VpnService runtime 内，不塞进 UI
- JNI surface 最小化：
  - `startRuntime(bootstrapJson)`
  - `connect(dataplaneSpecJson, tunFd)`
  - `disconnect()`
  - `stopRuntime()`
  - `status()`
  - capability registration for `protect` and owner uid query
- `protect` / `owner uid` capability 必须明确通过 bootstrap/spec 或 JNI callback 注册，不允许临时从 Kotlin/native 两边互相穿透

### Capability socket lifecycle

native runtime 真机验证后，Android capability endpoint 的生命周期需要明确独立于一次连接。

被拒绝的方案：

- 普通 disconnect 时 stop `UgreenConnectVpnProtectServer` / `UgreenConnectVpnOwnerUidServer`
- `LocalServerSocket.close()` 后 join accept thread
- 下一次 connect 再重新 bind `@ugreenconnect_vpn_protect` / `@ugreenconnect_vpn_owner_uid`

拒绝原因：

- 真机日志显示 `close()` 后 accept thread 仍可能没有及时退出
- 下一次 connect 重新 bind 同名 abstract socket 时触发 `Address already in use`
- 这会让 TUN fd 已经清掉，但 runtime capability endpoint 被旧 accept loop 卡住，表现为断开后重连失败

当前接受的方案：

- `protect` / owner uid capability server 跟随 `VpnService` / app process 长生命周期
- 普通 disconnect 不 stop capability server，只 detach native dataplane 并关闭本次 TUN fd
- reconnect 时 `start()` 幂等复用已有 socket
- capability server 只在 `onRevoke()`、`onDestroy()` 或进程退出时释放

该决策的边界：

- TUN fd 仍然是每次 connect 的短生命周期资源，必须在 disconnect/revoke 时关闭
- native runtime dataplane 仍然必须在关闭 TUN fd 前 best-effort detach
- capability server 只能提供 `protect(fd)` / owner uid 查询能力，不能被当作连接状态源
- 后续需要验证 `ACTION_STOP` 后 foreground service/notification 生命周期没有残留或 ANR

### Cross-platform build plan

同一份 Host/Core 业务代码应支持不同平台产物，而不是把 Windows 也强行改成 Android 模型。

当前 Android 构建是过渡态：

- `GOOS=android GOARCH=arm64 CGO_ENABLED=0`
- 构建 `UgreenConnectHost` 和 `UgreenConnectCore` 两个 ELF 可执行文件
- 复制成 `libugreenconnect_host.so` / `libugreenconnect_core.so` 以便 APK 打包
- App 运行时仍通过进程模型启动 Host/Core

目标 Android 构建：

- 新增 Android runtime package，例如 `UgreenConnectAndroidRuntime`
- `GOOS=android GOARCH=arm64 CGO_ENABLED=1`
- 使用 `-buildmode=c-shared`
- 输出单个 `libugreenconnect_runtime.so`
- `.so` 内聚合 Host 编排和 Core 数据面入口
- `NativeRuntimeBackend` 通过 JNI 调用该 `.so`
- `UgreenConnectVpnService` 仍然拥有 TUN fd、protect、owner uid capability

Windows 构建保持：

- 继续输出现有 Host/Core exe 或服务产物
- 继续由 Windows UI/服务边界管理 Wintun/route owner
- 不引入 Android `VpnService`、JNI、`protect(fd)` capability
- 如需共享新代码，只共享 platform-neutral runtime logic 和状态模型，不共享 Android owner 实现

建议的源码组织：

```text
shared runtime/business logic
  -> android adapter package      -> libugreenconnect_runtime.so
  -> windows adapter packages     -> existing exe/service outputs
```

这样 Android 可以走 native runtime 终局，Windows 仍保持两个 exe/service 的产品形态。

## Migration Strategy

### Step A: Stop the bleeding

先修 Host async generation/cancel，保证当前 APK 可以稳定首连、断开、二次连接、退出。

### Step B: Consolidate Android orchestration

继续整理 manager/backend/snapshot，确保 UI 和业务流程不变，但平台编排集中。

### Step C: Move runtime ownership toward VpnService

逐步把 TUN fd lifecycle、runtime start/stop、attach/detach 的事实源迁到 VpnService。

本轮继续推进的最小真实切片：

- 新增 `VpnServiceRuntimeController` 作为 Android runtime owner 的执行体
- 所有 dataplane connect/disconnect/shutdown 先进入 controller 的串行 `Mutex`
- controller 每次 start/connect/disconnect/shutdown 推进 operation generation，用于让旧动作失效
- disconnect/shutdown/failure rollback 固定执行顺序为 `detach runtime dataplane -> close/stop VpnService TUN -> backend control disconnect/shutdown`
- `UgreenConnectVpnService.teardownVpn()` 在关闭 TUN fd 前做 best-effort bridge detach，覆盖系统 revoke、stopSelf、service destroy 等不经 manager 的路径
- 当前 backend 仍是 `ProcessRuntimeBackend`，但它只作为被 VpnService owner 驱动的过渡实现；后续可替换为 `NativeRuntimeBackend`

这一步不再把“再次连接失败”当成旧多进程模型内的局部 bug 继续打补丁；它承认当前 Host/Core 多进程与 Android fd lifecycle 分裂会持续产生 cleanup 时序风险，因此把后续努力转向 VpnService-owned runtime。

### Step D: Replace process backend with native backend

在接口稳定后引入 `NativeRuntimeBackend`，使 Android 编译为 `.so`，Windows 仍编译为 exe/service。

当前 8.11 先落最小可推进切片：

- 新增 `UgreenConnectAndroidRuntime` Android-only Go module
- 新增独立 `build-android-runtime-arm64.ps1` / `.sh`，使用 `GOOS=android GOARCH=arm64 CGO_ENABLED=1 -buildmode=c-shared`
- 输出目标为 `jniLibs/arm64-v8a/libugreenconnect_runtime.so`
- `.so` 先暴露最小 C ABI/JNI surface：capability registration、start、connect、disconnect、stop、status
- Kotlin 新增 `JniNativeRuntimeBackend` 与 `NativeAndroidRuntimeBackend` 骨架
- 默认运行路径仍保持 `ProcessRuntimeBackend`，不改变当前 APK 的 UI、登录、退出、连接、断开流程
- 新增 `UgreenConnectRuntimeContract`，让当前 Host 与未来 Android `.so` 共享 bootstrap/status/dataplane/native response JSON schema
- `AndroidRuntimeBackend.attachTun()` 已改为显式接收 VpnService 当前 TUN fd；process backend 继续走现有 bridge，native backend 使用该 fd 调用 JNI
- 新增 `ugreenconnect.includeNativeRuntime` Gradle 实验开关。默认关闭时只打包现有 Host/Core；显式开启时从独立 output 打包 `libugreenconnect_runtime.so`，并通过 BuildConfig 选择 native backend
- `libugreenconnect_runtime.so` 的实验来源已从纯 stub 切到真实 `UgreenConnectHost` 包：JNI/C ABI 现在启动并持有 Host `supervisor`，旧 HTTP handler 与 JNI surface 共享同一组 runtime API 方法
- `UgreenConnectCore` 新增可嵌入 `runtime` package；Android native runtime 可在 `.so` 内启动 Core、复用 protect hook、并直接对 VpnService 传入的 TUN fd 执行 attach/detach
- Host supervisor 新增默认关闭的 embedded core runner；只有 native runtime bootstrap 打开该模式，普通 Android process backend 和 Windows Host/Core exe 输出仍保持原模型

这一步的目的不是立刻把 native runtime 设为生产默认路径，而是先把 Android native runtime 的构建、JNI 调用、Host 编排、Core 数据面入口变成同一个 `.so` 内的代码事实。后续还需要完成真机 native backend 验证，再逐步移除 Android 对 Host/Core 双进程的强依赖；Windows 仍保持现有 exe/service 产物。

## Non-Goals

- 不在第一阶段重写 UI
- 不在第一阶段改登录/退出/连接/断开的用户可见流程
- 不在第一阶段强行把 Windows 改成单进程或合并 exe
- 不在第一阶段把 JNI native runtime 切成默认生产路径
- 不通过删除现有 Host/Core 逻辑来掩盖 stale worker 问题
