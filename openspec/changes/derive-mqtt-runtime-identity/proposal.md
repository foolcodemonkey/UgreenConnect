## Why

当前 embedded MQTT gateway 在 Host 启动时就创建 Paho 客户端，并从 `mqtt-gateway.json` 读取固定 `clientId=edge-gateway-001`。登录后的 `SetIdentity()` 只更新业务 `device_id` 和订阅 topic，无法修改已经创建的 MQTT 协议 ClientID。

这造成协议会话身份与当前登录设备身份脱节，并留下多台设备复用同一固定 ClientID 的碰撞风险。旧项目的实际做法不是取消 MQTT ClientID，而是使用运行时设备身份生成：

```text
<deviceSN>_<topic>_<topicType>
```

当前加速上下文对应：

```text
<registeredSerial>_jsEc_js
```

## What Changes

1. `mqtt-gateway.json` 不再配置 `clientId` 或 `deviceId`；旧字段在升级时兼容忽略。
2. Host/Core 空闲启动时，MQTT gateway 只进入 `WAITING_IDENTITY`，不创建 Paho 客户端，也不连接 broker。
3. 登录预热取得当前账号的 registered serial 后，gateway 统一生成动态协议 ClientID 和 device topics，再创建并连接一个 Paho 客户端。
4. 同一 SN 的 broker 重连、Wi-Fi 切换和 Core reload 复用同一协议身份。
5. logout、账号替换或 SN 改变时，旧客户端必须停止，旧订阅和 session-bound cache 必须清空，再以新 generation 创建客户端。
6. 单个 MQTT 连接同时承载本机 `jsEc` 和远端 `jsExit` 角色，不按 HK/US 建立多个 MQTT 客户端。
7. health/log 暴露动态 `protocolClientID` 和 `sessionGeneration`，用于验证运行时真实身份。
8. embedded gateway 以生命周期事件实时刷新 Host `mqttReady`；延迟身份建连、EOF、自动重连和 reset 后不再保留启动时旧值。该状态仅用于诊断，不驱动连接状态或数据面重建。

## Compatibility

- MQTT 3.1.1 CONNECT 仍然携带 ClientID；删除的是配置中的固定值，不是删除协议字段。
- username/password 继续用于 broker 认证，registered serial 继续用于业务 payload `id` 和 device topic ownership。
- 旧配置中的 `clientId/deviceId` 由 JSON loader 忽略，不阻断原地升级。

## Superseded Decisions

- 本 change 取代 `reset-mqtt-gateway-session-state-on-account-switch` 中“账号切换时保留同一个 broker client”的决定。协议 ClientID 跟随账号设备身份，因此身份改变时必须重建 Paho client。
- 本 change 收紧 `eliminate-placeholder-mqtt-deviceid-fallback` 中“未锁定身份时仍可连接 broker”的兼容行为。新实现必须等待真实 runtime identity 后再首次连接。

## Non-Goals

- 不修改 broker 消息格式、QoS、jsEc/jsExit 角色或 NC/GLX 数据面。
- 不宣称动态 ClientID 一定消除所有 MQTT EOF；若 EOF 仍存在，必须继续检查 broker/LB/网络日志。
- 不删除 UI 账号模型的 `clientId`，也不删除 Core TLS hello profile 中同名但无关的 `ClientID`。

## Impact

- `UgreenConnectHost/internal/mqttgateway/*`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/cmd/mqtt-test`
- Windows release config generation
- Flow-over-L3 architecture and MQTT runtime diagnostics
