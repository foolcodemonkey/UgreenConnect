## 1. Go 侧：authGateway service 方法提取

- [x] 1.1 在 `auth_api.go` 中将 `handleLogin` 的业务逻辑提取为 `func (g *authGateway) Login(ctx context.Context, req LoginRequest) (LoginResponse, error)`
- [x] 1.2 在 `auth_api.go` 中将 `handleLogout` 的业务逻辑提取为 `func (g *authGateway) Logout(ctx context.Context) error`
- [x] 1.3 在 `auth_api.go` 中将 `handleRefresh` 的业务逻辑提取为 `func (g *authGateway) Refresh(ctx context.Context) (RefreshResponse, error)`
- [x] 1.4 新增 `func (g *authGateway) Account(ctx context.Context) (AccountResponse, error)`（复用现有 forwardWithAuth 逻辑）
- [x] 1.5 新增 `func (g *authGateway) Heartbeat(ctx context.Context) error`，**内部必须先调用 Refresh（如果 token 接近过期），再调用云端 `/api/heartbeat`**；若 token 已过期且 refresh 失败，返回 session-invalid 错误
- [x] 1.6 Windows HTTP handler（handleLogin/handleLogout/handleRefresh）改为调用上述 service 方法，保持原有 HTTP 语义不变
- [ ] 1.7 Go 单元测试：验证 service 方法直接调用与通过 HTTP handler 调用行为一致
- [ ] 1.8 Go 单元测试：验证 `Heartbeat()` 在 token 有效、token 即将过期、token 已过期三种场景下的正确行为

## 2. Go 侧：JNI 导出函数（两层）

在 `android_runtime_export.go`（与现有函数同文件）新增两层，遵循现有模式：

- [x] 2.1 新增 C-callable 业务函数（与 `UgreenConnectRuntimeSyncSession` 同层）：
  - `UgreenConnectRuntimeLogin(loginJSON *C.char) *C.char`
  - `UgreenConnectRuntimeLogout() *C.char`
  - `UgreenConnectRuntimeRefreshToken() *C.char`
  - `UgreenConnectRuntimeAuthStatus() *C.char`
  - `UgreenConnectRuntimeGetAccount() *C.char`
  - `UgreenConnectRuntimeHeartbeat() *C.char`
- [x] 2.2 新增 Java JNI wrapper（与 `Java_com_oceanbluecloud_..._NativeRuntimeBridge_nativeSyncSession` 同层）：
  - `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogin`
  - `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeLogout`
  - `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeRefreshToken`
  - `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeAuthStatus`
  - `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeGetAccount`
  - `Java_com_oceanbluecloud_ugreenconnect_runtime_android_NativeRuntimeBridge_nativeHeartbeat`
- [x] 2.3 所有新 JNI 函数统一返回与 `NativeRuntimeResponseParser.result()` 兼容的 envelope：`{"success": bool, "code": int, "message": "...", "data": {...}}`，**不使用 `"ok"` 字段**
- [x] 2.4 每个函数调用对应的 `authGateway.Login/Logout/...` service 方法
- [ ] 2.5 Go 单元测试：验证各 JNI 函数在成功/失败场景下返回正确 envelope

## 3. Kotlin 侧：NativeRuntimeBridge JNI 声明

- [x] 3.1 在 `NativeRuntimeBridge`（`com.oceanbluecloud.ugreenconnect.runtime.android` 包，`internal object`）中新增 6 个 `external fun`：
  - `external fun nativeLogin(loginJson: String): String`
  - `external fun nativeLogout(): String`
  - `external fun nativeRefreshToken(): String`
  - `external fun nativeAuthStatus(): String`
  - `external fun nativeGetAccount(): String`
  - `external fun nativeHeartbeat(): String`
- [x] 3.2 确认这些函数的 Go JNI 符号名与 Kotlin 所在包路径 `com.oceanbluecloud.ugreenconnect.runtime.android.NativeRuntimeBridge` 完全匹配，避免 `UnsatisfiedLinkError`

## 4. Kotlin 侧：AndroidHostAuth facade

- [x] 4.1 在 `com.oceanbluecloud.ugreenconnect.runtime.android` 包新建 `AndroidHostAuth.kt`（**必须与 `NativeRuntimeBridge` 同包**，以访问 `internal` 可见性）
- [x] 4.2 实现 `login / logout / authStatus / getAccount / heartbeat / refreshToken` 封装，使用 **`NativeRuntimeResponseParser.result()`** 或 **`NativeRuntimeResponseParser.status()`** 解析返回值，**不新建 `HostApiResult` 解析器**
- [x] 4.3 Kotlin 单元测试：验证 `NativeRuntimeResponseParser.result()` 对 `success=true` 和 `success=false` envelope 的正确解析

## 5. Android UI 替换直连云端调用

- [x] 5.1 `LoginViewModel`：将 `LoginApi.login(...)` + `nativeSyncSession(...)` 替换为 `AndroidHostAuth.login(...)`
- [x] 5.2 `SettingsViewModel` / `AccountViewModel`：将 `AccountApi.getAccount()` 替换为 `AndroidHostAuth.getAccount()`
- [x] 5.3 `HeartbeatManager`：移除 `AuthApi.refreshTokenIfNeeded()` + `HeartbeatApi.heartbeat()` 双步调用，改为单步 `AndroidHostAuth.heartbeat()`（refresh 逻辑已内置于 Host）
- [x] 5.4 logout 流程：将 `AuthApi.logout()` 替换为 `AndroidHostAuth.logout()`，顺序固定为 `数据面 cleanup → nativeDisconnect → AndroidHostAuth.logout → 本地账号态清理`
- [x] 5.5 token refresh 流程（standalone）：将 `TokenRefreshApi` 调用替换为 `AndroidHostAuth.refreshToken()`

## 6. AuthStore 精确字段迁移

- [x] 6.1 删除以下 token/session 字段及其 getter/setter：`auth.access_token`、`auth.refresh_token`、`auth.token_info`、`auth.token_expire_in_seconds`、`auth.login_timestamp`、`auth.login_info`
- [x] 6.2 **保留以下非 auth 字段**（属于应用/UI 设置）：`auth.username`、`auth.password`、`auth.remember_password`、`auth.agreement_accepted`、`auth.terminal_code`、`app.language_tag`、`app.language_switch_timestamp`、`app.privacy_dialog_accepted`
- [x] 6.3 `auth.logged_in`：不再独立维护，改为从 `AndroidHostAuth.authStatus()` 结果更新
- [x] 6.4 `auth.account_info`：改为展示缓存，从 `AndroidHostAuth.getAccount()` 拉取后写入，不作为 session 事实源

## 7. 冷启动 Host readiness 约束

- [x] 7.1 引入 `RuntimeReadyState`（`INITIALIZING / READY / FAILED`），在 Application/SplashActivity 层通过 `StateFlow<RuntimeReadyState>` 暴露
- [x] 7.2 `preheatRuntimeOnStartup()` 完成后，调用 `nativeAuthStatus()` 作为 ready 探测；有效 JSON 响应（无论 `success` true/false）即为 READY
- [x] 7.3 超时策略：5 秒内未收到有效响应，发射 `FAILED`
- [x] 7.4 `AppRootScreen` / `SplashActivity` 观察 `StateFlow<RuntimeReadyState>`，在 READY 前禁用 LoginScreen 输入或显示 loading
- [x] 7.5 FAILED 时 LoginScreen 展示 runtime 初始化错误，**不降级到直连云端 `LoginApi`**

## 8. nativeSyncSession 降级

- [x] 8.1 `HostSessionSync.syncSessionToHost` 标记 `@Deprecated`
- [x] 8.2 `AndroidConnectionManager.syncSession` 从主路径移除，替换为 `AndroidHostAuth.login` 流程
- [x] 8.3 `NativeRuntimeBackend.nativeSyncSession` 标记 `@Deprecated`
- [x] 8.4 确认新代码路径中无任何 `nativeSyncSession` 调用（可通过 lint / grep 验证）

## 9. 集成验证

- [x] 9.1 `go test ./...`：Go service 提取后 Windows HTTP handler 行为无回归
- [ ] 9.2 Android debug smoke test：login → connect → disconnect → logout
- [ ] 9.3 切换账号 smoke test：logout → login（不同账号）→ connect
- [ ] 9.4 验证登出后 `auth-session.json` 清空，`AuthStore` 无 token 残留
- [ ] 9.5 验证切换账号后旧 session 完全清除，新 session 正确写入
- [ ] 9.6 验证 `HeartbeatManager` 替换后 token refresh 行为无回归（near-expiry token 仍能自动续期）
- [ ] 9.7 验证冷启动 FAILED 场景下 LoginScreen 显示错误且不尝试直连云端

## 10. 最小退出清理修复

- [x] 10.1 Android logout / quit app 流程调整为先执行数据面 cleanup，再调用 `AndroidHostAuth.logout()`；cleanup 失败时返回 warning，不能静默继续假装干净
- [x] 10.2 `NativeAndroidRuntimeBackend.detachTun()` 不再 no-op，必须同步调用 native tunnel detach（`UgreenConnectNativeTunnel.detach()` / `nativeStopTunnel()`），确保 Core 收到 detach
- [x] 10.3 Host logout/session replacement cleanup 补清 `core-tun-bridge.json`，并清空 `lastAttachedDataplaneSpec`
- [x] 10.4 Host disconnect/logout cleanup 必须清空 `androidTunFD` / `androidTunHold`，避免下一次登录读到旧 fd ownership
- [x] 10.5 Go 单元测试：logout/session replacement 后 `dataplane-spec.json`、`core-tun-bridge.json` 被删除或失效，`lastAttachedDataplaneSpec` 为空
- [x] 10.6 Android 单元测试：`cleanupAfterLogout()` 的调用顺序为 detach/stop VPN 在前，`AndroidHostAuth.logout()` 在后
- [ ] 10.7 设备验证：第一次登录 → 连接 → 退出账号/退出应用后，确认 `core-tun-bridge.json` absent 或 `attached=false`、`dataplane-spec.json` 不含旧账号 spec、`tun0` 已关闭
- [ ] 10.8 设备验证：第二次登录不同账号后，不出现旧 hash / 旧 bridge attached 被复用，最终业务流量可访问外网
