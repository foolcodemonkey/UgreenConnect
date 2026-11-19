## Context

当前 `E123456` 的根因链已经明确：

### 1. Package-time placeholder

Windows 打包脚本在生成默认 `mqtt-gateway.json` 时，直接写入：

```json
"deviceId": "E123456"
```

这使得发布产物天然带有一个可被运行时消费的示例值，而不是纯粹的占位说明。

### 2. Runtime fallback to config device ID

gateway 的 `currentDeviceID()` 逻辑是：

- 先用 `activeDeviceID`
- 如果为空，再回退到 `cfg.DeviceID`

因此只要 reset 把 `activeDeviceID` 清掉，运行时又会重新拿到 `E123456`。

### 3. Reconnect resubscribe while unlocked

MQTT reconnect 后，`OnConnectHandler` 会立即执行：

- `resubscribe()`
- `replayPendingNELUpdates()`
- `replayStoredReturnPathUpdates()`

`resubscribe()` 当前直接基于 `currentDeviceID()` 订阅 device topic，因此在未锁定状态下也会订阅 `devices/E123456_*`。

### 4. Unlocked cloud inference from stale clients map

当收到 clients map 更新时，如果当前 device 未锁定，代码会调用 `inferCloudDeviceID()`，从 map 中选择一个 cloud SN 并设置为 active device。

这会导致 logout 后即使没有账号 session，gateway 仍能基于旧 clients map 推断出上个账号的 cloud device，例如 `0080ab...`。

## Goals / Non-Goals

**Goals**

- 消除 `E123456` 进入运行时订阅路径
- 让 logout/reset 回到真正的“无 active device”中性态
- 禁止未锁定状态下订阅 device topic 或发送 device-scoped query
- 禁止无会话阶段基于旧 clients map 推断 cloud device

**Non-Goals**

- 本 change 不修改 broker 协议
- 本 change 不重做 ACC/BLACK_WHITE 下发链路
- 本 change 不要求 logout 时断开 broker 连接
- 本 change 不在第一阶段改变 MQTT 公共 topic 的使用方式

## Decisions

### 1. Placeholder device IDs MUST NOT be subscribable runtime defaults

`mqtt-gateway.json` 仍可保留配置字段 `deviceId`，但不能再让其承载示例值 `E123456` 并直接进入运行时订阅语义。

推荐做法二选一：

- 将打包脚本产物中的 `deviceId` 改为空字符串
- 或将其改为明确的 non-subscribable bootstrap sentinel，并在运行时显式识别

第一阶段更推荐直接改为空字符串。

### 2. Active device identity must support an explicit empty state

gateway 需要支持“当前没有 active device”的合法状态。

这意味着：

- `currentDeviceID()` 不能再简单回退到 `cfg.DeviceID`
- 需要新增明确判定，例如：
  - `hasActiveDeviceIdentity()`
  - 或 `currentDeviceID() (string, bool)`

### 3. Resubscribe MUST skip device topics when identity is not locked

当 device identity 未锁定时：

- `resubscribe()` 只允许订阅公共 topic，如 response topic
- 不得订阅 `devices/<id>_*`
- 不得把 placeholder/baseline ID 用于 device topic

### 4. QueryDevices MUST require a real active device identity

`requestAllDevicesWith()` / `query devices` 的发送必须要求：

- identity 已锁定
- active device 非空
- active device 不是 placeholder/sentinel

否则应直接跳过并记录原因。

### 5. Cloud inference must be session-aware and reset-aware

`inferCloudDeviceID()` 只能在满足以下条件时触发：

- 当前存在有效 session 或有效 identity sync 上下文
- 当前收到的是本次会话内的新鲜 clients map

logout/reset 后，即使 reconnect 收到旧 clients map，也不得自动把其推断为 active device。

### 6. Reset MUST restore a neutral no-device state

logout/reset 后，gateway 应清：

- `activeDeviceID`
- `deviceIDLocked`
- `extraDeviceSubs`
- `subscribed`
- `devices`

并保持“无 active device”状态，而不是恢复到 `cfg.DeviceID`。

## Implementation Notes

### Packaging

- 更新 [`build-all-release-x64.ps1`](file:///D:/workspace/20260522/UgreenConnect/src/build-all-release-x64.ps1) 生成的默认 `mqtt-gateway.json`
- 同步更新 Android 资产中的 `mqtt-gateway.json`

### `internal/mqttgateway`

- 调整 `currentDeviceID()` / reset 语义
- 调整 `resubscribe()` 在未锁定状态下的 topic 选择
- 调整 `requestAllDevicesWith()` 的前置条件
- 调整 `inferCloudDeviceID()` 的触发边界

### `mqtt_compat.go`

- 与 embedded 实现保持同一语义
- 不能在未锁定状态下回退到 `cfg.DeviceID` 订阅 device topic

## Risks

### 1. Some bootstrap flows may implicitly rely on config deviceId

如果现有某些流程默认依赖 `cfg.DeviceID` 来触发首轮设备发现，这些流程会暴露出来，需要改成显式 identity sync。

### 2. Removing fallback may delay first useful subscription

这是可接受代价，因为当前 fallback 本身就是错误来源。

### 3. Android and Windows assets must stay aligned

如果只修 Windows 打包脚本，不修 Android 资产，`E123456` 仍会在 Android 上保留同类问题。
