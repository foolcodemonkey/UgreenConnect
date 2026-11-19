## Context

当前 Android 的 auth/session 处理方式与 Windows 架构不对齐。

Windows 已经实现 Host-owned auth：
```
UgreenConnectUI -> HostApiClient -> Host /api/login -> authGateway.handleLogin -> 云端 /login
Host 持有 token，保存 auth-session.json，驱动后续 session 副作用
```

Android 目前是双轨并行：
```
Kotlin LoginApi -> 直接打云端 /login -> AuthStore 保存 token
                                      -> nativeSyncSession -> Host
```

这导致 Host 的 session 状态依赖 Android 侧同步，而不是 Host 自主持有。任何同步失败都会让 Host 进入不一致态，引发连接失败或需要重启兜底。

`auth_api.go` 已有完整的 `/api/login`、`/api/logout`、`/api/token/refresh`、`/api/account`、`/api/heartbeat` 实现（Windows 路径在用），但 Android 没有调用它们。

本 change 目标：**通过 typed JNI facade，让 Android UI 不再直连云端，login/logout/token 动作在 Host 内部完成，Host 成为 session 唯一 owner。**

---

## Goals / Non-Goals

**Goals:**

- Android UI 通过 typed JNI 调用 Host auth 逻辑，不直接打云端
- Host 成为 token/session 唯一 owner（auth-session.json）
- Go `authGateway` 提取 service 方法，Windows HTTP handler 和 Android JNI 复用同一逻辑
- 移除 `nativeSyncSession` 主路径，降级为 deprecated
- Android `AuthStore` 职责收窄为 UI 展示缓存

**Non-Goals:**

- 不改动 Windows Host 任何逻辑
- 不实现 Android 本地 HTTP server
- 不重写 Android UI/ViewModel 结构
- 不在本次 PR 删除 `nativeSyncSession`（标记 deprecated，后续清理）
- 不重写 VpnService / TUN fd 架构；本次仅允许补齐登出/退出应用时的最小数据面 cleanup
- 不改动 Core/mihomo 数据面

---

## Decisions

### 1. Typed JNI，不是 generic nativeHostRequest

用具名 JNI 方法而非通用 `nativeHostRequest(method, path, body)` 包裹 HTTP。

理由：
- 显式 JNI contract 可静态验证，generic envelope 在编译期无法发现参数错误
- 每个操作的入参/出参类型清晰，Kotlin 侧解析更简单
- 添加新接口时 Kotlin 和 Go 都有明确修改位置，不存在隐式路由查找

### 2. Go 侧提取 service 方法，不造假 HTTP 请求

不通过 `http.Request` / `httptest.ResponseRecorder` 在 JNI 内调用现有 HTTP handler，而是把业务逻辑下沉到 service 方法：

```go
func (g *authGateway) Login(ctx, req) (LoginResponse, error)
func (g *authGateway) Logout(ctx) error
func (g *authGateway) Refresh(ctx) (RefreshResponse, error)
func (g *authGateway) Account(ctx) (AccountResponse, error)
func (g *authGateway) Heartbeat(ctx) error
```

Windows HTTP handler 变成薄 wrapper，JNI 函数直接调 service 方法。
两侧复用同一套逻辑，行为一致，测试覆盖统一。

### 3. JNI 入口统一 JSON envelope

所有 JNI 函数返回统一结构：
```json
{"success": true, "code": 0, "message": "...", "data": {...}}
{"success": false, "code": 500, "message": "..."}
```

Kotlin 侧复用现有 `NativeRuntimeResponseParser.result()` / `NativeRuntimeResponseParser.status()` 统一解析，不引入新的 `ok` 字段或 `HostApiResult` 解析器。

### 4. AuthStore 降级为 UI 缓存，不再是 session 事实源

登录成功后，Android 侧只保存：
- `rememberedUsername`：UI 自动填充
- `displayName`：展示用，从 `nativeGetAccount()` 拉取后缓存
- `isLoggedIn`：从 `nativeAuthStatus()` 派生

不保存 `access_token`、`refresh_token`。防止 Android 侧 token 与 Host token 出现漂移。

### 5. 冷启动：Host 先于 LoginScreen

登录改走 JNI 后，.so 必须先于 LoginScreen 可交互。

启动顺序：
```
Application.onCreate / SplashActivity
  -> UgreenConnectHostBootstrap.start()
  -> 等待 Host ready（nativeAuthStatus 可调用）
  -> 展示 LoginScreen
```

Host 启动失败时 LoginScreen 展示 runtime 错误，不降级到直连云端。

### 6. 登出/退出应用先清数据面

退出账号或退出应用时，顺序必须以“先拔旧管子，再清账号”为准：

```
1. cleanupAfterLogout / shutdown cleanup
   -> detach native tunnel
   -> UgreenConnectVpn.stop(context)
   -> Core 写 core-tun-bridge.json attached=false（或状态文件被清除）

2. nativeDisconnect()
   -> Host 停控制面/数据面
   -> Host 清 androidTunFD / androidTunHold

3. AndroidHostAuth.logout()
   -> Host 清 token，调云端 /logout

4. 本地残留清理
   -> 删除 dataplane-spec.json
   -> 删除 core-tun-bridge.json 或确保 attached=false
   -> 清 lastAttachedDataplaneSpec
   -> 清 Android 登录展示态 / Authorization header
```

顺序不可颠倒。第二次登录必须从干净数据面开始，不能因为上一轮 `core-tun-bridge.json attached=true`、旧 `dataplane-spec.json`、旧 TUN fd 或旧 `lastAttachedDataplaneSpec` 被误认为当前账号已 attached。

### 7. nativeSyncSession 降级路径

本次变更完成后，`nativeSyncSession` 标记 `@Deprecated`，从 `AndroidConnectionManager` 主路径移除。

保留作为兼容接口，供迁移期使用，后续单独 PR 删除。

---

## Risks / Trade-offs

**Risk: Host 启动延迟加入冷启动关键路径**
Host 从"登录后再启动"改为"展示 LoginScreen 前必须就绪"，会延长 App 首屏到登录页的路径。
-> 缓解：Host 轻量化启动，`nativeAuthStatus` 有快速 ready 探测，超时降级到错误提示。

**Risk: authGateway service 提取可能破坏 Windows HTTP 行为**
提取后 handler 变薄，若提取不完整可能遗漏边界处理。
-> 缓解：Windows handler 提取后保持原有 HTTP 语义，Go 单元测试覆盖 service 方法，集成测试验证 Windows 端到端无回归。

**Trade-off: JNI contract 扩展成本**
每新增一个业务接口都需要 Go JNI 导出 + Kotlin external 声明。比 generic HTTP 扩展成本略高。
-> 取舍：扩展成本可控（每次一两个函数），换取编译期安全性和清晰的 contract 边界。

**Risk: Kotlin 侧并发调用 JNI 和 Host 内部锁竞争**
多个 JNI 调用并发进入时，Host 内部状态可能需要额外同步。
-> 缓解：authGateway 已有 mutex 保护，service 方法继承现有锁策略；JNI 入口函数不引入新的全局锁。
