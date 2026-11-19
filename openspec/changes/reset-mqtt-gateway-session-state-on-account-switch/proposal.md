## Why

当前 `UgreenConnectHost` 在同一进程内切换账号时，只清理了外层 supervisor 的 runtime cache 和 control-plane hot state，但没有同步重置 embedded `mqtt-gateway` 的会话态。

这会导致旧账号的 MQTT 身份残留到下一次登录，包括：

- `activeDeviceID`
- `deviceIDLocked`
- `extraDeviceSubs`
- 已订阅的 device topic

其直接表现是：

- 第一个账号连接成功后拿到了 `BLACK_WHITE/ACC`
- 退出并切到第二个账号后，登录本身成功
- 但连接阶段一直停在 `no_export_sn_from_acc`
- 日志出现 `override locked device_id by explicit identity`

这说明新账号虽然开始了新的 query / identity sync，但 MQTT 侧仍然带着旧账号的锁定设备身份和订阅上下文，导致新账号拿不到自己对应的 ACC 推送与 route prefetch。

## What Changes

本 change 收敛“账号切换 / logout 后的 MQTT 会话态”语义。

### 1. Reset mqtt-gateway session state on logout

当 auth session 失效或用户 logout 时，Host 必须显式重置 mqtt-gateway 的会话态，而不是只清 supervisor 自己的缓存。

### 2. Remove stale device identity and subscriptions

重置动作至少必须清除：

- 当前锁定设备身份
- 额外设备订阅
- 旧账号残留的 MQTT 订阅 topic

避免新账号继续复用旧账号的 device/topic 上下文。

### 3. Keep the gateway process alive but clear session-bound runtime state

本 change 不要求在 logout 时销毁 mqtt-gateway 进程或完全重建客户端连接。

更小且可控的目标是：

- 保留 gateway 实例和 broker 连接
- 只清理与账号会话绑定的 identity / subscription / route hot state

### 4. Make account switch deterministic

新账号登录并调用 `syncMQTTGatewayIdentity()` 后，mqtt-gateway 必须以新账号 identity 为唯一事实源重新订阅，不得受到旧账号残留状态影响。

## Impact

- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/mqtt_gateway_adapter.go`
- `UgreenConnectHost/mqtt_gateway_embedded.go`
- `UgreenConnectHost/mqtt_gateway_http_client.go`
- `UgreenConnectHost/mqtt_compat.go`
- `UgreenConnectHost/internal/mqttgateway/*`
- logout / account switch 相关测试
