# Android Native Runtime Architecture

本文档记录 Android debug 包当前应遵守的 native runtime 架构。它以当前代码为准，同时给出后续 UI 改造和鸿蒙手机兼容的落地方向。

## 当前结论

Android 主路径是 **单 APK、单 App 进程、单 native runtime `.so`、Host 进程内 embedded mihomo core**。

当前 APK 通过 `System.loadLibrary("ugreenconnect_runtime")` 加载 `libugreenconnect_runtime.so`。Compose UI、`UgreenConnectVpnService`、Kotlin runtime manager、Go Host supervisor、embedded mihomo core 都在 `com.oceanbluecloud.ugreenconnect` 同一个 Android app 进程内。主路径不再通过 `/system/bin/linker64` 拉起独立 Host/Core 子进程。

Android 上 TUN 的所有权必须在 Android 宿主侧：

- Android `VpnService.Builder.establish()` 创建系统 TUN，并返回 `ParcelFileDescriptor`。
- Kotlin duplicate 这个 fd，并通过 JNI 把 duplicated fd 交给 native。
- Go Host/Core 把 duplicated fd 写入 mihomo `tun.file-descriptor`，然后重建 mihomo TUN listener。
- 原始 `ParcelFileDescriptor` 由 `UgreenConnectVpnService` 持有并在 teardown 时关闭。

认证所有权必须在 Host 侧：

- UI 不再先走 Android 云端 `LoginApi.login()` 再把 token `syncSession` 给 Host。
- UI 登录、登出、刷新 token、账号信息、心跳都应走 `AndroidHostAuth`。
- `AndroidHostAuth` 通过 JNI 调 `nativeLogin/nativeLogout/nativeRefreshToken/nativeGetAccount/nativeHeartbeat`，由 Host auth gateway 统一管理 token 和 session。
- `nativeSyncSession` / `HostSessionSync` 是兼容旧接口，不应作为新流程主路径。

## 核心原则

1. **UI 不直接调 JNI。** UI 只调用 `AndroidHostAuth` 或 `AndroidConnectionManager`。
2. **认证归 Host。** Android 本地 `AuthStore` 只保存 UI 展示、记住账号、登录标记和账号快照，不是 Host session 的权威来源。
3. **TUN 归 `VpnService`。** Host/Core 只能消费 Android 给出的 fd，不能自己创建 Android TUN。
4. **控制面先就绪，数据面后 attach。** 只有 Links、route、local NEL、VNet IP 和 dataplane spec 都准备好后，才允许启动 `VpnService` 并 attach fd。
5. **dataplane spec 是 TUN 合同。** `VpnSpec` 和 `TunAttachSpec` 的地址、路由、DNS、gateway、portal 发生实质变化时，必须重建 Android TUN 并重新 native attach。
6. **登出/退出必须清理系统资源。** 退出账号或退出 App 时要先停止数据面、断开 control plane，再执行 Host logout / runtime shutdown，避免旧账号状态污染下一次登录。

## 关键源码位置

| 模块 | 文件 |
| --- | --- |
| UI 根编排 | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt` |
| Host auth JNI facade | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/android/AndroidHostAuth.kt` |
| UI runtime 编排 | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/android/AndroidConnectionManager.kt` |
| Runtime owner/controller | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/android/AndroidRuntimeOwner.kt`, `VpnServiceRuntimeController.kt` |
| Android backend | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/android/NativeAndroidRuntimeBackend.kt` |
| JNI 声明和解析 | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/android/NativeRuntimeBackend.kt` |
| TUN 创建 | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/service/UgreenConnectVpnService.kt` |
| TUN fd duplicate + JNI attach | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/android/UgreenConnectNativeTunnel.kt` |
| dataplane spec 读取 | `android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/vpn/UgreenConnectDataplaneSpecStore.kt` |
| Go JNI export | `UgreenConnectHost/android_runtime_export.go` |
| Android dataplane spec 生成 | `UgreenConnectHost/android_dataplane_spec.go` |
| Host control-plane 状态机 | `UgreenConnectHost/main.go`, `UgreenConnectHost/host_runtime_api.go` |
| embedded mihomo 启动 | `UgreenConnectHost/embedded_core_android.go` |
| mihomo Android TUN bridge | `UgreenConnectCore/runtime/android_tun_bridge.go` |
| runtime contract | `UgreenConnectRuntimeContract/contract.go` |

## 进程和模块模型

```mermaid
flowchart TB
    subgraph App["Android app process: com.oceanbluecloud.ugreenconnect"]
        UI["Compose UI / AppRootScreen"]
        Auth["AndroidHostAuth"]
        CM["AndroidConnectionManager"]
        Owner["VpnServiceRuntimeOwner"]
        Controller["VpnServiceRuntimeController"]
        Backend["NativeAndroidRuntimeBackend"]
        JNI["NativeRuntimeBridge / JniNativeRuntimeBackend"]
        VPN["UgreenConnectVpnService"]
        Tunnel["UgreenConnectNativeTunnel"]
        Protect["UgreenConnectVpnProtectServer"]
        OwnerUid["UgreenConnectVpnOwnerUidServer"]

        subgraph SO["libugreenconnect_runtime.so"]
            GoJNI["Go JNI wrappers"]
            Host["UgreenConnectHost supervisor"]
            Core["embedded mihomo core"]
            Bridge["Android TUN bridge"]
            AuthGateway["Host auth gateway"]
        end
    end

    OS["Android / Harmony Android-compatible VPN framework"]

    UI --> Auth
    UI --> CM
    Auth --> JNI
    CM --> Owner
    Owner --> Controller
    Controller --> Backend
    Backend --> JNI
    JNI --> GoJNI
    GoJNI --> Host
    Host --> AuthGateway
    Host --> Core
    Host --> Bridge

    Controller --> VPN
    VPN --> OS
    OS --> VPN
    VPN --> Tunnel
    Tunnel --> JNI
    Bridge --> Core

    Core -. protect socket fd .-> Protect
    Core -. owner uid query .-> OwnerUid
```

`AndroidManifest.xml` 中 `UgreenConnectVpnService` 没有配置 `android:process`，因此默认和 Activity 运行在同一进程。`UgreenConnectHostService`、`ProcessRuntimeBackend`、`UgreenConnectTunFdTransfer`、`core-tun.sock` 仍保留在代码里，但属于 legacy 进程模式，不是当前 native debug 包主路径。

## 通信方式

| 通信双方 | 当前主路径 | 说明 |
| --- | --- | --- |
| UI -> `AndroidHostAuth` | Kotlin suspend 调用 | 登录、登出、刷新 token、账号、心跳 |
| UI -> `AndroidConnectionManager` | Kotlin suspend 调用 / `StateFlow` | 连接、断开、恢复状态 |
| `AndroidHostAuth` / backend -> `.so` | JNI | `NativeRuntimeBridge.external fun` |
| Go JNI wrapper -> Host | Go 进程内函数调用 | `nativeRuntime.supervisor` 持有 Host |
| Host -> embedded mihomo core | Go 进程内函数调用 | `coreruntime.Start(...)` |
| `VpnService` -> native TUN attach | JNI + duplicated fd int | `UgreenConnectNativeTunnel.attach(...)` 调 `nativeStartTunnel` |
| mihomo -> Android socket protect | Android LocalSocket / SCM_RIGHTS | core 传 socket fd，Kotlin 调 `VpnService.protect(fd)` |
| mihomo -> Android owner UID 查询 | Android LocalSocket JSON line | Kotlin 调 `ConnectivityManager.getConnectionOwnerUid(...)` |

## JNI 接口清单

Kotlin JNI 声明位于 `NativeRuntimeBridge`，Go JNI wrapper 位于 `UgreenConnectHost/android_runtime_export.go`。所有 Kotlin JNI 方法返回 `String`，内容是 `NativeRuntimeResponse` JSON。

| Kotlin JNI | Go wrapper / C export | 推荐调用方 | 状态 |
| --- | --- | --- | --- |
| `nativeStartRuntime(bootstrapJson)` | `UgreenConnectRuntimeStart` | `NativeAndroidRuntimeBackend.ensureRuntimeStarted` | 主路径 |
| `nativeLogin(loginJson)` | Host auth gateway login | `AndroidHostAuth.login` | 主路径 |
| `nativeLogout()` | Host auth gateway logout | `AndroidHostAuth.logout` | 主路径 |
| `nativeRefreshToken()` | Host auth gateway refresh | `AndroidHostAuth.refreshToken` | 主路径 |
| `nativeAuthStatus()` | Host auth status | `AndroidConnectionManager.ensureRuntimeReady` / `AndroidHostAuth.authStatus` | 主路径 |
| `nativeGetAccount()` | Host account API | `AndroidHostAuth.getAccount` | 主路径 |
| `nativeHeartbeat()` | Host heartbeat API | `HeartbeatManager` -> `AndroidHostAuth.heartbeat` | 主路径 |
| `nativeConnectControlPlane()` | `UgreenConnectRuntimeConnectControlPlane` | `NativeAndroidRuntimeBackend.connectControlPlane` | 主路径 |
| `nativeStartTunnel(dataplaneSpecJson, tunFd, capabilitiesJson)` | `UgreenConnectRuntimeStartTunnel` | `UgreenConnectNativeTunnel.attach` | 主路径 |
| `nativeStopTunnel()` | `UgreenConnectRuntimeStopTunnel` | `UgreenConnectNativeTunnel.detach` / backend `detachTun` | 主路径 |
| `nativeDisconnect()` | `UgreenConnectRuntimeDisconnect` | backend `disconnectControlPlane` | 主路径 |
| `nativeStopRuntime()` | `UgreenConnectRuntimeStop` | `shutdownRuntime` | 主路径 |
| `nativeStatus()` | `UgreenConnectRuntimeStatus` | backend `status` / `verifyDataplane` | 主路径 |
| `nativeRegisterCapabilities(capabilityJson)` | `UgreenConnectRuntimeRegisterCapabilities` | `JniNativeRuntimeBackend.registerCapabilities` | 能力声明 |
| `nativeSyncSession(sessionJson)` | `UgreenConnectRuntimeSyncSession` | 旧 `syncSession` | Deprecated |
| `nativeConnect(dataplaneSpecJson, tunFd)` | `UgreenConnectRuntimeConnect` | 旧 attach 兼容 | Deprecated/compat |

新代码不要从 Composable 直接调用 `NativeRuntimeBridge.native*`。如果 UI 需要新 native 能力，先加 Kotlin facade 或 manager 方法，再由 facade/manager 调 JNI。

## 启动和登录时序

```mermaid
sequenceDiagram
    participant UI as AppRootScreen
    participant CM as AndroidConnectionManager
    participant Auth as AndroidHostAuth
    participant JNI as NativeRuntimeBridge
    participant Host as Go Host
    participant AG as Host auth gateway

    UI->>CM: ensureRuntimeReady(context)
    CM->>JNI: nativeStartRuntime(bootstrapJson)
    JNI->>Host: start supervisor + embedded core
    CM->>Auth: authStatus()
    Auth->>JNI: nativeAuthStatus()
    JNI-->>CM: runtime ready / loginState

    UI->>Auth: login(context, username, password)
    Auth->>Auth: get terminalCode + encrypt password
    Auth->>JNI: nativeLogin(loginJson)
    JNI->>AG: login through Host
    AG-->>JNI: token/session
    JNI-->>Auth: BackendResult
    UI->>CM: afterLogin(context)
    CM->>JNI: nativeStartRuntime if needed
    UI->>Auth: getAccount()
    Auth->>JNI: nativeGetAccount()
```

登录要点：

- `LoginScreen` 只负责采集账号、密码、记住密码和协议勾选。
- `AppRootScreen` 负责 loading、防重复点击、toast、页面跳转。
- `AndroidHostAuth.login` 负责 terminal code、密码加密、拼 `LoginRequest`、调用 `nativeLogin`。
- Host auth gateway 负责真正登录、token、refresh、账号状态。
- `AuthStore.setLoggedIn` 是 UI 快照，不是 Host 的权威 session。

## 连接和 attach 时序

```mermaid
sequenceDiagram
    participant UI as AppRootScreen
    participant CM as AndroidConnectionManager
    participant Owner as VpnServiceRuntimeOwner
    participant Backend as NativeAndroidRuntimeBackend
    participant JNI as NativeRuntimeBridge
    participant Host as Go Host
    participant VPN as UgreenConnectVpnService
    participant Core as embedded mihomo

    UI->>CM: connect(activity, messages)
    CM->>Owner: prepare(activity)
    Owner->>VPN: VpnService.prepare(activity)
    CM->>Owner: startRuntime(context)
    Owner->>Backend: ensureRuntimeStarted(context)
    Backend->>JNI: nativeStartRuntime(bootstrapJson)
    CM->>Backend: status(context)
    Backend->>JNI: nativeStatus()
    CM->>Backend: connectControlPlane(context)
    Backend->>JNI: nativeConnectControlPlane()
    JNI->>Host: runtimeConnectControlPlane()
    Host->>Host: Links ready + route ready + local NEL ready + VNet IP ready
    Host->>Host: write dataplane-spec.json
    Host-->>CM: tunAttachReady=true
    CM->>Owner: connectDataplane(context)
    Owner->>VPN: start foreground VpnService
    VPN->>VPN: Builder.establish()
    VPN->>VPN: duplicate TUN fd
    VPN->>JNI: nativeStartTunnel(specJson, duplicatedFd, capabilitiesJson)
    JNI->>Core: ApplyAndroidTunBridgeAttachSpec
    Core-->>JNI: dataplane ready
    CM->>Backend: verifyDataplane()
    Backend->>JNI: nativeStatus()
    CM-->>UI: dataplaneReady=true
```

控制面 gating 必须严格：

```text
Links ready
  + route ready
  + local NEL ready
  + VNet IP ready
  + dataplane-spec.json ready
  => tunAttachReady=true
  => Android 才能 establish + native attach
```

如果这些条件没齐，Host 应返回 `tunAttachReady=false`，UI 只能显示连接中/失败，不能提前建立 TUN。

## TUN fd 所有权

当前 fd 链路：

```text
UgreenConnectVpnService.establishVpn()
  -> VpnService.Builder.establish()
  -> 保存原始 ParcelFileDescriptor 到 tunInterfaceRef
  -> UgreenConnectNativeTunnel.attach(context, fd)
  -> ParcelFileDescriptor.fromFd(fd).detachFd()
  -> nativeStartTunnel(dataplaneSpecJson, duplicatedFd, capabilitiesJson)
  -> UgreenConnectRuntimeStartTunnel(...)
  -> coreruntime.ApplyAndroidTunBridgeAttachSpec(dataplaneSpecJson, duplicatedFd)
  -> patch mihomo YAML: tun.file-descriptor = duplicatedFd
  -> executor.ApplyConfig(...)
  -> listener.ReCreateTunWithError(...)
```

所有权规则：

- 原始 fd 由 `UgreenConnectVpnService` 持有，关闭原始 `ParcelFileDescriptor` 会释放系统 TUN。
- duplicated fd 由 native 接管，`capabilitiesJson.fdOwnership = native-owns-duplicated-fd`。
- Kotlin duplicate 后如果 native library 不可用，要关闭 duplicated fd。
- teardown 顺序是先 `nativeStopTunnel()`，再关闭原始 `ParcelFileDescriptor`，最后 `UgreenConnectVpn.markDisconnected()`。

## Dataplane Spec 合同

`dataplane-spec.json` 是 Host 和 Android `VpnService` 的合同，至少包含：

- `runtimeConfig.controllerMeta`
- `vpnSpec`
- `tunAttachSpec`
- `hash`
- `version`

`vpnSpec` 给 Android `VpnService.Builder` 使用：

- session name
- MTU
- IPv4/IPv6 地址
- route
- DNS
- app allow/disallow
- metered/blocking/bypass

`tunAttachSpec` 给 native/mihomo 使用：

- fd attach 语义
- gateway / portal
- DNS hijack
- stack
- protect socket / owner UID socket 名称

规则：

- `hash` 必须反映 `VpnSpec + TunAttachSpec` 的实质内容，不能只用 bridge identity、generation 或连接 id。
- Android 已 attach 的 spec key 与新 spec key 不一致时，`UgreenConnectVpnService` 必须 teardown 当前 TUN，然后按新 spec 重新 `establish()` 和 `nativeStartTunnel()`。
- Host 写 spec 应避免让 `FileObserver` 读到半写入 JSON；优先采用临时文件 + rename 的原子写入方式。
- `routeTableReady=false` 或 `androidTunAttachMode=blocked` 时，Android 不应启动 TUN。

## 断开、登出、退出应用

### 用户断开连接

```text
AppRootScreen
  -> AndroidConnectionManager.disconnectSession(context)
  -> VpnServiceRuntimeController.disconnect(context)
  -> backend.detachTun(context)
      -> nativeStopTunnel()
  -> UgreenConnectVpn.stop(context)
      -> UgreenConnectVpnService.ACTION_STOP
      -> teardownVpn()
  -> backend.disconnectControlPlane(context)
      -> nativeDisconnect()
```

### 用户退出账号

当前合理顺序：

```text
AppRootScreen.onLogoutClick
  -> HeartbeatManager.stop()
  -> AndroidConnectionManager.cleanupAfterLogout(context)
      -> nativeStopTunnel()
      -> stop VpnService
      -> nativeDisconnect()
  -> AndroidHostAuth.logout()
      -> nativeLogout()
      -> Host auth gateway logout
      -> Host 清理账号相关 runtime cache/artifacts
  -> navigateToLogin()
      -> AuthStore.logout()
      -> clear Authorization header
      -> currentScreen = Login
```

注意：先清数据面/控制面，再 Host logout，可以避免旧账号的 TUN、route、dataplane spec、bridge 状态残留到下一次登录。

### 用户退出应用

退出应用应比退出账号更彻底：

```text
HeartbeatManager.stop()
AndroidConnectionManager.cleanupAfterLogout(context)
AndroidHostAuth.logout()
AuthStore.logout()
AndroidConnectionManager.shutdownRuntime(context)
Activity.finishAffinity()
```

`nativeStopRuntime()` 是幂等的。重复调用应返回成功，不应让 UI 卡住。

## UI 与 JNI 调用边界

推荐调用层级：

```text
Composable 页面组件
  -> AppRootScreen 组装业务动作
  -> AndroidHostAuth / AndroidConnectionManager
  -> AndroidRuntimeBackend / UgreenConnectNativeTunnel
  -> JniNativeRuntimeBackend
  -> NativeRuntimeBridge external fun
  -> Go JNI wrapper
  -> Host supervisor / Host auth gateway / embedded core
```

页面组件职责：

| 组件 | 应做 | 不应做 |
| --- | --- | --- |
| `LoginScreen` | 输入、校验提示、按钮回调 | 直接调 JNI、保存 Host session |
| `MainHomeScreen` | 展示连接状态、按钮回调 | 直接 start service、直接调 `nativeConnectControlPlane` |
| `SettingScreen` | 展示设置、登出/退出回调 | 自己清 token 或 stop runtime |
| `AppRootScreen` | 页面状态、toast、loading、防重复点击、调用 manager/facade | 直接拼 dataplane spec 或操作 fd |
| `AndroidConnectionManager` | runtime 连接编排、状态机、rollback | 做登录 API 细节 |
| `AndroidHostAuth` | Host auth JNI facade | 操作 VPN/TUN |
| `UgreenConnectVpnService` | 系统 TUN 生命周期和 fd 所有权 | 处理业务登录、UI toast |

## 后续 UI 改造建议

当前 `AppRootScreen` 已经承担登录、连接、设置、登出、退出、版本检查、语言切换等多种职责。后续应逐步拆分，但不要改坏调用边界。

建议拆分方向：

1. 新增 `AuthViewModel`：管理登录 loading、登录错误、账号展示、登出/退出账号流程。内部只调 `AndroidHostAuth` 和 `AndroidConnectionManager.cleanupAfterLogout`。
2. 新增 `ConnectionViewModel`：订阅 `AndroidConnectionManager.state`，暴露 `uiState`、`connect()`、`disconnect()`、`restore()`。
3. 新增 `SettingsViewModel`：管理版本检查、语言切换、退出应用。
4. `AppRootScreen` 收敛为导航容器：只决定显示 Login、Network、Setting 和底部菜单。
5. 所有 JNI 错误统一映射成 UI 文案，页面不要直接展示底层 error code，除非进入诊断页。

推荐 UI 状态模型：

```kotlin
data class ConnectionUiState(
    val phase: AndroidConnectionPhase,
    val isBusy: Boolean,
    val dataplaneReady: Boolean,
    val hint: String,
    val error: String? = null
)
```

改 UI 时遵守：

- 需要 `Activity` 的动作只能从 UI 层传入，例如 VPN permission。
- 登录 API 细节不要放进 Composable。
- fd、`VpnService`、native attach 只允许在 runtime/vpn 层操作。
- 自动回登录页时，也要显式走 cleanup，不要只 `AuthStore.logout()`。
- 连接按钮状态应来自 `AndroidConnectionManager.state` 和 `BackendStatus.dataplaneReady`，不要自己推断 `tun0`。

## 鸿蒙手机兼容

这里的“鸿蒙手机”要分两类处理。

### HarmonyOS Android-compatible 设备

部分华为/鸿蒙手机仍能运行 Android APK，并提供 Android framework 兼容层。对这类设备，本项目应继续走当前 Android APK 架构：

- 仍使用 `android.net.VpnService`。
- 仍通过 JNI 加载 `libugreenconnect_runtime.so`。
- 仍由 `UgreenConnectVpnService` 建 TUN。
- 仍使用 Android foreground service、notification、LocalSocket、OkHttp、MMKV。

兼容重点：

- 不依赖 Google Mobile Services。
- VPN 授权弹窗、后台启动前台服务、电池管理策略要在华为/鸿蒙设备上实测。
- `ConnectivityManager.getConnectionOwnerUid(...)` 在不同系统版本可能行为不一致，owner UID 能力失败时应降级，不应影响基础 TUN attach。
- `startForegroundService` 后必须及时 `startForeground`，否则高版本系统或厂商系统可能杀服务。
- 对后台保活不要做厂商私有强假设，优先保证用户点击连接时前台路径可靠。

### HarmonyOS NEXT / 纯鸿蒙原生设备

HarmonyOS NEXT 原生应用不是 Android APK 主路径。若目标设备不支持直接运行 Android APK，则不能复用当前 `VpnService + JNI .so` 架构作为完整方案，需要单独做鸿蒙原生适配。

原生鸿蒙适配建议拆成三层：

| 层 | Android 当前实现 | 鸿蒙原生需要替换 |
| --- | --- | --- |
| UI | Compose / Kotlin | ArkUI / ArkTS |
| 系统 VPN/TUN | `VpnService.Builder.establish()` | HarmonyOS 对应 VPN/网络扩展能力，需以华为官方 API 为准 |
| Native runtime | `libugreenconnect_runtime.so` JNI | 保留 Go/C ABI 的可能性，但需要适配 Harmony native build、生命周期和权限模型 |

跨平台可复用的边界应放在 Host contract：

- Host auth：login/logout/refresh/account/heartbeat 的输入输出 JSON。
- Control-plane connect：`connectControlPlane/status/disconnect` 的状态合同。
- Dataplane spec：`VpnSpec + TunAttachSpec` 的逻辑合同。
- 日志和诊断：runtime cache、host log、状态快照。

不要把 Android `VpnService`、`Activity`、`Intent`、`ForegroundService`、`LocalSocket` 直接泄漏到未来鸿蒙原生 UI。鸿蒙原生端应实现自己的 `PlatformVpnOwner`，只复用 Host 的平台无关合同。

## 已知风险和修复方向

1. `nativeSyncSession` 仍存在，但新流程应以 `AndroidHostAuth.nativeLogin` 为准。后续可逐步删除旧 Android 登录态同步路径。
2. `UgreenConnectHostService` / `ProcessRuntimeBackend` 仍保留，容易误导排障。文档和新代码都应把它们标为 legacy。
3. `dataplane-spec.json` 的写入必须原子化，否则 `FileObserver` 可能读到半写入 JSON。
4. `UgreenConnectNativeTunnel.attach(...)` 只在 native library unavailable 时主动关闭 duplicated fd；如果 native 返回其他失败码，仍需确认 native 是否接管/关闭 fd。
5. 首次连接可能出现路由资料迟到：`EDGE_VNET_IP`、ACC export SN、MQTT SN->NEL route 都要在 Host 超时前就绪，否则 Android 不应 attach。
6. 鸿蒙兼容不能只看 APK 能否安装，必须实测 VPN 授权、前台服务、TUN fd、socket protect、owner UID 查询。

## Debug APK 打包

Android 工程目录是：

```text
D:\workspace\20260630\UgreenConnect\src\android_ugreenconnect
```

最终 debug APK 输出路径是：

```text
android_ugreenconnect/app/build/outputs/apk/debug/app-debug.apk
```

当前 `:app:assembleDebug` 会通过 `preBuild` 自动触发两个 native 准备任务：

| Gradle task | Windows 脚本 | macOS/Linux 脚本 | 产物 |
| --- | --- | --- | --- |
| `syncUgreenConnectAndroidArtifacts` | `build-android-arm64.ps1` | `build-android-arm64.sh` | Android assets、legacy Host/Core arm64 产物 |
| `syncUgreenConnectAndroidRuntimeArtifact` | `build-android-runtime-arm64.ps1` | `build-android-runtime-arm64.sh` | `libugreenconnect_runtime.so` |

`sourceSets.main.jniLibs` 当前指向：

```text
output/release/android-native-runtime/jniLibs
```

因此当前 APK 主路径真正打入包内的是 `libugreenconnect_runtime.so`。

### Windows 当前打包方式

在 PowerShell 中进入 Android 工程目录：

```powershell
cd D:\workspace\20260630\UgreenConnect\src\android_ugreenconnect
```

执行 debug APK 打包：

```powershell
.\gradlew.bat :app:assembleDebug
```

如果 Kotlin daemon 或 Gradle daemon 在 Windows 上偶发异常，可以用更稳的无 daemon 方式：

```powershell
.\gradlew.bat --no-daemon "-Dkotlin.compiler.execution.strategy=in-process" :app:assembleDebug
```

打包成功后 APK 位于：

```powershell
D:\workspace\20260630\UgreenConnect\src\android_ugreenconnect\app\build\outputs\apk\debug\app-debug.apk
```

安装到当前连接手机：

```powershell
adb install -r "D:\workspace\20260630\UgreenConnect\src\android_ugreenconnect\app\build\outputs\apk\debug\app-debug.apk"
```

如果有多台设备，先查设备号：

```powershell
adb devices
```

再指定设备安装：

```powershell
adb -s <device_serial> install -r "D:\workspace\20260630\UgreenConnect\src\android_ugreenconnect\app\build\outputs\apk\debug\app-debug.apk"
```

Windows 前置条件：

- JDK 可用，`java -version` 正常。
- Android SDK 可用，`ANDROID_HOME` 或 `ANDROID_SDK_ROOT` 指向 SDK。
- Android NDK 可用，`ANDROID_NDK_HOME` 或 `ANDROID_NDK_ROOT` 指向 NDK；脚本也会尝试从 `%LOCALAPPDATA%\Android\Sdk\ndk` 查找。
- Go 可用，`go version` 正常。
- `adb` 在 `PATH` 中，或使用 Android SDK `platform-tools` 下的 adb。

### macOS 打包方式

在 Terminal 中进入 Android 工程目录：

```bash
cd /path/to/UgreenConnect/src/android_ugreenconnect
```

确认 Gradle wrapper 可执行；如果不可执行，先执行：

```bash
chmod +x ./gradlew
```

执行 debug APK 打包：

```bash
./gradlew :app:assembleDebug
```

打包成功后 APK 位于：

```text
/path/to/UgreenConnect/src/android_ugreenconnect/app/build/outputs/apk/debug/app-debug.apk
```

安装到当前连接手机：

```bash
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

如果有多台设备：

```bash
adb devices
adb -s <device_serial> install -r app/build/outputs/apk/debug/app-debug.apk
```

macOS 前置条件：

- JDK 可用，`java -version` 正常。
- Android SDK 可用，通常位于 `$HOME/Library/Android/sdk`，并设置 `ANDROID_HOME` 或 `ANDROID_SDK_ROOT`。
- Android NDK 可用，设置 `ANDROID_NDK_HOME` 或 `ANDROID_NDK_ROOT`；脚本也会尝试从 `$ANDROID_HOME/ndk`、`$ANDROID_SDK_ROOT/ndk`、`$HOME/Android/Sdk/ndk` 查找。
- Go 可用，`go version` 正常。
- `bash` 可用。
- Apple Silicon 机器如果 NDK 只有 `darwin-x86_64` toolchain，需要系统能运行该 toolchain；否则需要调整 `build-android-runtime-arm64.sh` 的 `host_tag()`。

### 两段式兜底打包

如果 `:app:assembleDebug` 失败点在 native artifact sync，可以先手工准备 native 产物，再跳过对应 Gradle sync task 装配 APK。

Windows：

```powershell
cd D:\workspace\20260630\UgreenConnect\src
powershell -ExecutionPolicy Bypass -File ".\build-android-arm64.ps1" -PrepareOnly -OutputDir ".\output\release\android"
powershell -ExecutionPolicy Bypass -File ".\build-android-runtime-arm64.ps1" -OutputDir ".\output\release\android-native-runtime" -RuntimeSource Host
cd .\android_ugreenconnect
.\gradlew.bat --no-daemon "-Dkotlin.compiler.execution.strategy=in-process" :app:assembleDebug -x syncUgreenConnectAndroidArtifacts -x syncUgreenConnectAndroidRuntimeArtifact
```

macOS：

```bash
cd /path/to/UgreenConnect/src
bash ./build-android-arm64.sh ./output/release/android
bash ./build-android-runtime-arm64.sh ./output/release/android-native-runtime Host
cd ./android_ugreenconnect
./gradlew :app:assembleDebug -x syncUgreenConnectAndroidArtifacts -x syncUgreenConnectAndroidRuntimeArtifact
```

正常情况下优先使用一条 `assembleDebug`。两段式只用于定位或绕过 native sync task 的临时失败。

## 验证清单

Android APK 主路径验证：

- `pidof com.oceanbluecloud.ugreenconnect` 只有 App 进程。
- 不应出现独立 linker64 Host/Core 子进程。
- 登录成功后 Host auth status 为 logged in。
- 点击连接后，Host 日志先出现 control-plane ready，再出现 dataplane spec ready。
- `UgreenConnectVpnService` 日志出现 `TUN established and native tunnel attached`。
- `adb shell ip addr show tun0` 能看到 Android TUN。
- `core-tun-bridge.json` 为 attached true，且 hash 与当前 dataplane spec 一致。
- 断开、登出、退出应用后 `tun0` 消失，bridge attached false，账号相关 runtime cache 清理。

鸿蒙 Android-compatible 设备验证：

- APK 可安装并加载 `libugreenconnect_runtime.so`。
- VPN 权限弹窗能正常出现并授权。
- 前台服务通知不被系统拦截。
- `Builder.establish()` 返回有效 fd。
- native attach 成功。
- 管理面请求不会被 VPN 回流卡死。
- 锁屏、切后台、网络切换后连接状态可恢复或可明确失败。

## 参考

- Android `VpnService` 官方说明：<https://developer.android.com/reference/android/net/VpnService>
- Huawei HarmonyOS NEXT 开发入口：<https://developer.huawei.com/consumer/en/harmonyos/develop/>
