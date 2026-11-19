## Context

当前账号切换路径是：

1. `/api/logout` 成功
2. `authGateway.clearSession()`
3. `handleAuthSessionChanged(false)`
4. `clearConnectionRuntimeCachesOnLogout()`

这条链已经会清：

- `lastLinksPayload`
- `lastAccPayload`
- `lastMQTTIdentityFingerprint`
- `registeredSerial`
- `localSN / cloudSN`

但不会清 embedded `mqtt-gateway` 内部的：

- `activeDeviceID`
- `deviceIDLocked`
- `extraDeviceSubs`
- `subscribed`
- 与旧账号绑定的 route/device cache

因此，新账号重新 login 后，即使 supervisor 侧 identity fingerprint 已清空，gateway 仍可能带着旧账号订阅在运行。

## Goals / Non-Goals

**Goals**

- 在 logout/account switch 时清空 MQTT 会话态残留
- 保证下一次 `SetIdentity()` 以新账号身份重新建立订阅
- 让第二个账号不再继承第一个账号的 `device_id/topic/subscription`
- 为 embedded 与 HTTP gateway 提供统一 reset 能力

**Non-Goals**

- 本 change 不重做整个 MQTT 网关架构
- 本 change 不修改 broker 协议格式
- 本 change 不要求每次 logout 都销毁并重建 MQTT 连接
- 本 change 不修改 `message pull -> confirm` 语义

## Decisions

### 1. Introduce an explicit session-state reset contract

`MqttGateway` 适配器新增显式能力，例如：

```go
ResetSessionState(ctx context.Context) error
```

该能力用于“清空与账号 session 绑定的 MQTT 运行态”，并由 supervisor 在 logout 路径调用。

### 2. Logout MUST reset both supervisor state and gateway state

`clearConnectionRuntimeCachesOnLogout()` 继续负责 supervisor 自身状态清理，同时必须追加 gateway reset。

这条 reset 要求在 auth session 失效后立即执行，避免旧状态影响下一次 login。

### 3. Reset clears session-bound identity, subscriptions, and route residue

gateway reset 至少必须清除：

- `activeDeviceID`
- `deviceIDLocked`
- `extraDeviceSubs`
- `subscribed`

并重置与旧账号强绑定、会影响重新订阅或设备查询的 route/runtime residue。

建议同时清理：

- `devices`
- `version`
- `updated`
- `lastRespErr`
- `pendingNELs`
- `returnPaths`
- `pendingEvents`

原因是这些状态要么来源于旧账号设备，要么会直接影响后续 query / replay / health 观测。

### 4. Reset should keep the MQTT client alive but unsubscribe stale topics

为了避免 logout 重建整个 broker 连接带来的额外时延，本 change 不要求停止 gateway client。

但 reset 必须：

- 如果当前已连接，主动 `Unsubscribe` 旧 topic
- 清空内部 `subscribed`
- 不再保留旧账号的 device topic 订阅

这样新账号登录后，`SetIdentity()` 能触发一轮干净的 `resubscribe()`。

### 5. Route state resets to config baseline

gateway reset 后，route 相关状态应回到配置基线，而不是延续上个账号动态注入的 route hints。

即：

- `routeTopic = cfg.Topic`
- `routeType = cfg.TopicType`
- `exitTopic = cfg.ExitTopic`
- `serverSlot` 按基线重新计算

这样新账号第一次 identity sync 才是完整的、确定性的事实源。

### 6. HTTP compat path must expose the same reset semantics

对于通过 HTTP 方式访问的 gateway，也必须提供相同 reset 能力，例如新增：

- `POST /v1/resetSessionState`

避免 embedded 和 HTTP 两种接入模式在账号切换语义上出现分叉。

## Implementation Notes

### `mqtt_gateway_adapter.go`

- 扩展 `MqttGateway` 接口，加入 `ResetSessionState(ctx)`。

### `runtime_cache.go`

- 在 `clearConnectionRuntimeCachesOnLogout()` 中调用 `mqttGateway.ResetSessionState(...)`。
- reset 失败只记告警，不阻断 logout 主链。

### `internal/mqttgateway`

- 新增 `ResetSessionState()` 实现。
- 清理 device/subscription/route/session-bound cache。
- 若当前已连接，先取消现有订阅，再清空内部 `subscribed`。

### `mqtt_gateway_http_client.go`

- 调用 `POST /v1/resetSessionState`。

### `mqtt_compat.go`

- 新增 `/v1/resetSessionState` handler，使 HTTP compat 与 embedded 服务语义一致。

## Risks

### 1. Existing device snapshot may disappear immediately after logout

这是预期变化，因为这些 snapshot 本来就属于旧账号的 session-bound runtime state。

### 2. Aggressive reset may remove useful broker-level caches

为避免扩大影响，本 change 不销毁 MQTT client，不清 broker 配置，只清 session-bound residue。

### 3. New reset ordering may expose latent race conditions

logout 与 reconnect/identity sync 之间可能存在竞态，因此实现上应采用内部锁保护，并让 reset 在单条主链上串行执行。
