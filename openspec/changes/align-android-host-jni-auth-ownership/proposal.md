## Why

当前 Android 与 Windows 的 auth ownership 不对齐：

**Windows（目标形态）**
```
UgreenConnectUI -> HostApiClient -> Host local HTTP -> authGateway -> 云端 HTTP
Host 是 token/session 唯一 owner，UI 不知道 token 存在哪
```

**Android（现状）**
```
Kotlin LoginApi      -> 直接打云端 /login  -> AuthStore 保存 token
Kotlin AuthApi       -> 直接打云端 /logout
Kotlin HeartbeatManager -> 直接打云端
nativeSyncSession()  -> 把 token 推给 .so
```

这造成：
1. **双 token 存储**：Android AuthStore 和 Host auth-session.json 各自独立，任一漂移即认证失败
2. **nativeSyncSession 成了主路径**：本应是 Host 持有 session，实际是 Android 生成后再推给 Host
3. **切换账号/登出必须双侧各做一次**：漏任意一侧就留下脏状态

Host 内 `auth_api.go` 已有完整实现（`handleLogin`/`handleLogout`/`handleRefresh`），也已在 Windows 走通。  
本次变更目标：**把 login/logout/token/account/heartbeat 的业务 HTTP 执行权归还给 Host，Android UI 通过 typed JNI facade 发意图，不直接碰云端，也不保存 token。**

---

## What Changes

### 1. Go 侧：authGateway 抽出 service 方法

将现有 `handleLogin`/`handleLogout`/`handleRefresh` 等 HTTP handler 的业务逻辑下沉到 service 方法：

```go
func (g *authGateway) Login(ctx context.Context, req LoginRequest) (LoginResponse, error)
func (g *authGateway) Logout(ctx context.Context) error
func (g *authGateway) Refresh(ctx context.Context) (RefreshResponse, error)
func (g *authGateway) Account(ctx context.Context) (AccountResponse, error)
func (g *authGateway) Heartbeat(ctx context.Context) error
```

HTTP handler 变成薄 wrapper，只负责 HTTP 解析/序列化：
```go
func (g *authGateway) handleLogin(w http.ResponseWriter, r *http.Request) {
    // 解析 body
    result, err := g.Login(r.Context(), req)
    // 写 response
}
```

Windows 路径不变，JNI 路径复用同一套 service 方法。

### 2. Go 侧：新增 JNI 入口函数

在 `android_runtime_export.go`（与现有导出函数同文件）新增两层：

**C-callable 业务函数**（复用现有模式，与 `UgreenConnectRuntimeSyncSession` 同层）：

```go
//export UgreenConnectRuntimeLogin
func UgreenConnectRuntimeLogin(loginJSON *C.char) *C.char

//export UgreenConnectRuntimeLogout
func UgreenConnectRuntimeLogout() *C.char

//export UgreenConnectRuntimeRefreshToken
func UgreenConnectRuntimeRefreshToken() *C.char

//export UgreenConnectRuntimeAuthStatus
func UgreenConnectRuntimeAuthStatus() *C.char

//export UgreenConnectRuntimeGetAccount
func UgreenConnectRuntimeGetAccount() *C.char

//export UgreenConnectRuntimeHeartbeat
func UgreenConnectRuntimeHeartbeat() *C.char
```

**Java JNI wrapper**（与现有 `Java_com_oceanbluecloud_..._NativeRuntimeBridge_nativeSyncSession` 同层）：

```go
//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin(
    env *C.JNIEnv, _ C.jclass, loginJson C.jstring) C.jstring

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogout
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogout(
    env *C.JNIEnv, _ C.jclass) C.jstring

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRefreshToken
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRefreshToken(
    env *C.JNIEnv, _ C.jclass) C.jstring

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeAuthStatus
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeAuthStatus(
    env *C.JNIEnv, _ C.jclass) C.jstring

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeGetAccount
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeGetAccount(
    env *C.JNIEnv, _ C.jclass) C.jstring

//export Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeHeartbeat
func Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeHeartbeat(
    env *C.JNIEnv, _ C.jclass) C.jstring
```

每个函数统一返回 envelope，与现有 `NativeRuntimeResponseParser.result()` 兼容：
```json
{"success": true/false, "code": 0, "message": "...", "data": {...}}
```
（`success` 字段、`code`/`message`/`data` 与现有 JNI 结果格式一致，不引入新的 `ok` 字段。）

### 3. Kotlin 侧：NativeRuntimeBridge 新增 JNI 声明

`NativeRuntimeBridge` 是 `internal object`，位于 `com.oceanbluecloud.ugreenconnect.runtime.android` 包。新增声明必须在同包内进行，不能从 `network.api` 等包直接访问：

```kotlin
// runtime.android 包内（与现有 NativeRuntimeBridge 同文件或同包）
internal object NativeRuntimeBridge {
    // 已有函数保持不变...
    external fun nativeLogin(loginJson: String): String
    external fun nativeLogout(): String
    external fun nativeRefreshToken(): String
    external fun nativeAuthStatus(): String
    external fun nativeGetAccount(): String
    external fun nativeHeartbeat(): String
}
```

### 4. Kotlin 侧：新增 AndroidHostAuth facade

`AndroidHostAuth` 必须位于 `com.oceanbluecloud.ugreenconnect.runtime.android` 包（与 `NativeRuntimeBridge` 同包）以访问其 `internal` 可见性。

使用现有 `NativeRuntimeResponseParser.result()` 解析，与现有 JNI envelope（`success/code/message`）格式一致，不引入新的解析器：

```kotlin
// runtime.android 包
internal object AndroidHostAuth {
    suspend fun login(loginJson: String): BackendResult =
        withContext(Dispatchers.IO) {
            NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeLogin(loginJson))
        }

    suspend fun logout(): BackendResult =
        withContext(Dispatchers.IO) {
            NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeLogout())
        }

    suspend fun authStatus(): BackendStatus =
        withContext(Dispatchers.IO) {
            NativeRuntimeResponseParser.status(NativeRuntimeBridge.nativeAuthStatus())
        }

    suspend fun getAccount(): BackendResult =
        withContext(Dispatchers.IO) {
            NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeGetAccount())
        }

    // Host 内部自动执行 token refresh-if-needed 再调 /heartbeat，调用方无需先单独 refresh
    suspend fun heartbeat(): BackendResult =
        withContext(Dispatchers.IO) {
            NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeHeartbeat())
        }
}
```

### 5. Android UI 替换直连云端调用

| 删除 | 替换为 |
|------|--------|
| `LoginApi.login(...)` + `nativeSyncSession(...)` | `AndroidHostAuth.login(...)` |
| `AuthApi.logout()` | `AndroidHostAuth.logout()` |
| `HeartbeatManager` 直打云端 | `AndroidHostAuth.heartbeat()` |
| `AccountApi.getAccount()` | `AndroidHostAuth.getAccount()` |

登录后不再需要 `nativeSyncSession`，因为 login 动作在 Host 内部完成，Host 自持 token。

### 6. AuthStore 职责收窄

**移除以下 token/session 相关字段**（Host 接管后不再需要客户端持有）：
- `auth.access_token`
- `auth.refresh_token`
- `auth.token_info`
- `auth.token_expire_in_seconds`
- `auth.login_timestamp`
- `auth.login_info`（登录接口原始响应缓存）

**保留以下字段**（属于 UI/应用设置，不是 session 数据）：
- `auth.username`：记住的用户名，UI 自动填充
- `auth.password`：记住的密码（remember-password 功能）
- `auth.remember_password`：是否勾选记住密码
- `auth.agreement_accepted`：协议/隐私接受状态
- `auth.terminal_code`：终端码缓存
- `app.language_tag` / `app.language_switch_timestamp`：应用语言设置
- `app.privacy_dialog_accepted`：隐私弹窗接受状态

**改为从 Host 派生**（不再独立维护）：
- `auth.logged_in`：调用 `AndroidHostAuth.authStatus()` 后更新，不作为 session 事实源
- `auth.account_info`：调用 `AndroidHostAuth.getAccount()` 后本地缓存，仅用于 UI 展示

### 7. 冷启动约束：.so 先于 LoginScreen 就绪

当前 `UgreenConnectApp.onCreate()` 已调用 `preheatRuntimeOnStartup()`，但 UI 用固定 splash delay 进入登录页，没有等待 Host ready 信号。需要引入明确的 ready 探测机制。

**要求：**

1. `preheatRuntimeOnStartup()` 完成后，调用 `nativeAuthStatus()` 作为 Host ready 探测
2. `AppRootScreen` / `SplashActivity` 通过 `StateFlow<RuntimeReadyState>` 观察 ready 状态，`RuntimeReadyState` 至少包含 `INITIALIZING / READY / FAILED`
3. LoginScreen 在 `RuntimeReadyState == READY` 前禁用输入（或显示初始化 loading）
4. 超时策略：`nativeAuthStatus()` 5 秒内未返回有效响应，进入 `FAILED` 状态，LoginScreen 展示 runtime 错误提示，**不降级到直连云端**
5. Host 启动成功的判定标准：`nativeAuthStatus()` 返回 `{"success": true, ...}` 或 `{"success": false, "code": <auth-error-code>}`（即 Host 本身可响应，不要求已登录）

### 8. 登出 / 退出应用最小清理约定

登出或退出应用时，必须先把上一轮 Android 数据面清干净，再执行账号 logout。最小顺序固定为：

```
1. Android 先执行数据面 cleanup
   -> detach native tunnel
   -> Core 写 core-tun-bridge.json attached=false（或该文件被清除）
   -> Android 停 VpnService，释放 TUN fd

2. Host disconnect
   -> Host 停控制面 / 数据面
   -> Host 清 androidTunFD / androidTunHold

3. AndroidHostAuth.logout()
   -> Host 调云端 POST /logout
   -> Host 清 auth-session.json

4. Host/Android 清本地账号态
   -> 删除 dataplane-spec.json
   -> 删除 core-tun-bridge.json 或确保 attached=false
   -> 清 lastAttachedDataplaneSpec
   -> 清 AuthStore 登录展示态 / Authorization header
```

目的：第二次登录必须从干净数据面启动，不能读到上一账号残留的 `core-tun-bridge.json attached=true`、旧 `dataplane-spec.json`、旧 TUN fd 或旧 `lastAttachedDataplaneSpec`。

`nativeLogout` 仍不直接持有 VpnService 生命周期；VpnService/TUN 的停止由 Android logout/quit cleanup flow 负责，但该 cleanup 必须在账号 logout 前同步完成或明确返回 warning。

### 9. nativeSyncSession 降级

`nativeSyncSession` 从主路径降级，标记 `@Deprecated`，后续单独 PR 移除。  
本次变更完成后，`nativeSyncSession` 不应在任何新代码路径中被调用。

---

## Non-Goals

- 不改动 Windows Host 任何逻辑（Windows 仍走 HTTP handler，service 方法提取对 Windows 透明）
- 不实现 Android 本地 HTTP server
- 不重写 Android UI 层（ViewModel/Fragment/Activity 结构保持）
- 不在本次 PR 删除 `nativeSyncSession`（降级 + deprecated，后续清理）
- 不重写 VpnService / TUN fd 架构；本次仅允许补齐登出/退出应用时的最小数据面 cleanup
- 不改动 Core/mihomo 数据面

---

## 职责边界（最终）

```
Android UI
  输入/展示：账号密码、loading、toast、页面跳转

Android platform
  Activity、VpnService、TUN fd、权限、通知、系统生命周期

.so / UgreenConnectHost
  login/logout/refresh/account/heartbeat/version
  token/session 保存（auth-session.json）
  connect/disconnect/status
  control-plane/business HTTP
  embedded mihomo 驱动

Core/mihomo
  消费 Host 生成的 config
  使用 Android 传入的 TUN fd
```

---

## Impact

**Go（UgreenConnectHost）**
- `auth_api.go`：提取 service 方法，HTTP handler 变薄 wrapper
- `UgreenConnectAndroidRuntime`（或新建 jni_auth.go）：新增 JNI 导出函数

**Kotlin（android_ugreenconnect）**
- `NativeRuntimeBridge.kt`：新增6个 external fun
- 新增 `AndroidHostAuth.kt`：JNI facade
- `LoginViewModel`：改为调 `AndroidHostAuth.login`
- `AccountViewModel` / `SettingsViewModel`：改为调 `AndroidHostAuth.getAccount`
- `HeartbeatManager`：改为调 `AndroidHostAuth.heartbeat`
- `AndroidConnectionManager`：移除 `syncSession` 主路径
- `AuthStore`：移除 token 字段
- `NativeRuntimeBackend`：`nativeSyncSession` 标记 deprecated

**Validation**
- `go test ./...`（Go service 提取后 Windows HTTP handler 行为不变）
- Android debug smoke test：login → connect → disconnect → logout → login（切换账号）
- 验证登出后 auth-session.json 清空，AuthStore 无 token 残留
- 验证登出/退出应用后 `core-tun-bridge.json` 不存在或 `attached=false`，`dataplane-spec.json` 不含上一账号 TUN spec
- 验证登出/退出应用后 Host 内存里的 Android TUN fd 与 `lastAttachedDataplaneSpec` 已清空
- 验证切换账号后旧 session 完全清除，新 session 正确写入
