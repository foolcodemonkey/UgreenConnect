# Windows / Android 退出登录运行态方案

## 目标

统一当前 `Windows` 与 `Android` 的退出登录语义，避免出现“UI 已回到登录页，但后台数据面仍在运行”的状态残留。

本方案只定义并落地第一阶段的最小可测试版本：

- 保留 `Host`
- 停止 `Core`
- 清理当前连接态
- 让 `UI/App` 回到登录页

## 统一语义

### 退出登录

退出登录表示：

1. 清理远端与本地认证态
2. 断开当前连接
3. 停止当前数据面
4. 保留本地控制面，便于后续重新登录

### 退出应用

退出应用表示：

1. 停止 `UI/App`
2. 停止 `Host`
3. 停止 `Core`
4. 释放所有系统侧资源

本文只落地“退出登录”。

## Windows 当前状态

当前 Windows 退出登录链路为：

1. `UI` 调 `/api/logout`
2. `Host` 清理 `auth-session.json`
3. `UI` 调 `/api/host/disconnect`
4. `UI` 跳转登录页

问题在于：

- `disconnect` 只会把 `Core` 切回 `idle/disconnected`
- 不会直接停止 `Core` 进程
- 用户会看到“已退出登录”，但本地数据面进程仍然存活

## Windows 第一阶段方案

在现有链路基础上追加“停 Core”动作：

1. `LogoutAsync()`
2. `DisconnectAsync()`
3. `POST /host/stop`
4. `NavigateTo("login")`

### 目标结果

- `Host` 保留
- `Core` 退出
- `auth-session.json` 清空
- `UI` 回登录页

### 设计原因

- `disconnect` 已经承担连接态、GLX、data plane、message pump 的优雅收尾
- `StopCore()` 已是仓库中的现成能力
- 先 `disconnect` 再 `stop core`，比直接杀进程更稳

## Android 当前状态

当前 Android 退出登录链路为：

1. `HeartbeatManager.stop()`
2. `detachAndroidDataplane(context)`
3. `AuthApi.logout()`
4. `navigateToLogin()`

问题在于：

- 当前没有显式 `AuthStore.logout()`
- 当前没有显式 `UgreenConnectVpn.stop(context)`
- 当前没有显式 `HostConnectApi.disconnect()`
- 当前没有显式停止 `Core`

因此会有以下风险：

- `App` 已回登录页，但系统 `VpnService` 可能仍在
- `Host` 连接态可能没有完全回收
- `Core` 仍可能继续存活

## Android 第一阶段方案

在现有链路上收敛为：

1. `HeartbeatManager.stop()`
2. `AuthApi.logout()`
3. `AuthStore.logout()`
4. `detachAndroidDataplane(context)`
5. `UgreenConnectVpn.stop(context)`
6. `HostConnectApi.disconnect()`
7. `POST /host/stop`
8. `navigateToLogin()`

### 目标结果

- `Host` 保留
- `Core` 退出
- `VpnService` 停止
- 本地登录态清空
- `App` 回到登录页

### 设计原因

- Android 的系统 VPN 资源必须由 `App/VpnService` 主动释放
- `Host` 适合作为常驻控制面保留
- `Core` 适合作为按需运行的数据面停止

## 本次落地范围

本次代码修改只做第一阶段最小实现：

- Windows：
  - 在退出登录时追加 `stop core`
- Android：
  - 在退出登录时补齐本地清理链路
  - 新增本地 `stop core` API 调用

不在本次范围内的内容：

- `Host` 侧新增统一的 `logout-and-stop-core` 复合 API
- “退出应用”全链路改造
- 跨平台统一产品文案与设置项设计

## 验收标准

### Windows

- 退出登录后 `UI` 回到登录页
- `Host` `/health` 仍可访问
- `Core` 进程退出
- `host-runtime.json` 中不再保留活动 `corePid`

### Android

- 退出登录后 `App` 回到登录页
- `VpnService` 通知消失
- `Host` 本地接口仍可用
- `Core` 进程退出
- 本地 `AuthStore` 登录态已清空

## 后续建议

若第一阶段验证通过，第二阶段建议把“退出登录”的编排从 `UI/App` 收敛到 `Host`：

- `Host` 提供统一退出登录清理语义
- `Windows UI` 与 `Android App` 只保留各自必须处理的本地资源收尾
- Android 仍需要保留 `VpnService` 停止动作，因为它属于系统资源管理范畴
