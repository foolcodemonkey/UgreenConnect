## Why

当前 MQTT gateway 在 logout 后的无会话空窗期，仍会重新订阅一个错误的占位设备 `E123456`，随后还可能基于旧的 clients map 再推断出上一个账号的 cloud SN 并继续订阅旧设备 topic。

从代码和发布产物看，这不是偶然日志，而是由三段逻辑叠加导致的确定性问题：

- Windows/Android 打包时写入的 `mqtt-gateway.json` 带有固定占位 `deviceId = E123456`
- gateway 在未锁定 identity 时，`currentDeviceID()` 会回退到 `cfg.DeviceID`
- gateway 在未锁定 identity 时，会基于当前 clients map 调用 `inferCloudDeviceID()` 推断 cloud SN

因此在 logout 或 broker reconnect 后，即使没有有效账号会话，gateway 仍可能：

- 订阅 `devices/E123456_*`
- 基于旧 clients map 推断旧 cloud 设备
- 继续订阅上一个账号的 cloud device topic

这会污染无会话态观测，也会给下一次 login 引入错误前置状态。

## What Changes

本 change 收敛 MQTT gateway 在“无会话 / 未锁定 identity”阶段的 device identity 语义，目标是彻底消除 `E123456` 和旧 cloud device 的错误回退。

### 1. Remove subscribable placeholder device IDs from packaged config

打包产物里的 `mqtt-gateway.json` 不得再写入可被订阅使用的占位 `deviceId`，尤其不能使用 `E123456` 这类示例值作为运行时默认 device identity。

### 2. Distinguish bootstrap identity from active subscribable identity

gateway 必须区分：

- 配置层 bootstrap identity
- 运行时已锁定的 active identity

在没有有效 active identity 时，不得使用 bootstrap placeholder 去订阅 device topic。

### 3. Prevent device-topic subscriptions before identity is locked

当 gateway 处于未锁定 identity 状态时：

- 可以保持 broker 连接
- 可以订阅公共 response topic
- 但不得订阅任何 `devices/<id>_*` topic
- 也不得发送依赖 device identity 的 query

### 4. Block stale cloud-device inference outside a valid session

`inferCloudDeviceID()` 不得在 logout 后的无会话空窗期继续把旧 clients map 推断成新的 active device identity。

### 5. Make logout/reset return to a neutral no-device state

logout / session reset 后，gateway 应回到“无 active device”状态，而不是回退到配置里的占位 `deviceId`。

## Impact

- `build-all-release-x64.ps1`
- `android_ugreenconnect/.../mqtt-gateway.json`
- `UgreenConnectHost/internal/mqttgateway/*`
- `UgreenConnectHost/mqtt_compat.go`
- logout / reconnect / identity sync 相关日志与测试
