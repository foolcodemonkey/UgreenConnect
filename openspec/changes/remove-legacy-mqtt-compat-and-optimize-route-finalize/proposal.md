## Why

当前 Android native runtime 连接链路已经进入 VpnService-owned TUN 模型，但 Host 侧 MQTT/NEL/route finalize 仍存在两类历史包袱：

1. 旧 MQTT compat 路径仍保留在 `UgreenConnectHost/mqtt_compat.go`
2. 首连阶段 `no_export_sn_from_acc` / `local nel not ready` 仍可能让连接依赖 deferred finalize 重试节奏

20260629 的 postmortem 已经确认：

- 本机 NEL 上报必须走 `jsEc`
- 远端出口 NEL 查询必须走 `jsExit`
- 旧 compat 路径曾经把本机 EC 与远端 Exit 语义混成一个 route
- 该旧路径如果未来误接回生产，会重新引入本机 NEL 上报错误、远端出口查询错误、设备表覆盖错误

当前支持路径应该只保留：

```text
UgreenConnectHost
  -> MqttGateway interface
    -> embeddedMqttGateway
      -> internal/mqttgateway.Service
    -> httpMqttGatewayClient
```

同时，Android 首连慢的核心不是“第一次没有首选 SN”，而是：

```text
ACC / local NEL 到货后，route finalize 必须立即消费
```

不能继续让 `sleep/backoff` 主导连接流程。backoff 只能作为兜底 watchdog。

## What Changes

### 1. Remove legacy MQTT compat implementation

Delete:

- `UgreenConnectHost/mqtt_compat.go`
- `UgreenConnectHost/mqtt_compat_test.go`

After deletion, no references to these symbols may remain:

- `newHostMQTTCompat`
- `hostMQTTCompat`
- `hostMQTTCompat*`

### 2. Preserve supported MQTT gateway paths

Keep:

- `UgreenConnectHost/mqtt_gateway_adapter.go`
- `UgreenConnectHost/mqtt_gateway_embedded.go`
- `UgreenConnectHost/mqtt_gateway_http_client.go`
- `UgreenConnectHost/internal/mqttgateway/*`

Do not change the `MqttGateway` interface unless compile errors force a tiny cleanup.

### 3. Preserve jsEc / jsExit role split

The supported embedded MQTT gateway must remain the authority for role semantics:

```text
local EC / local NEL report    -> jsEc
remote acceleration exit query -> jsExit
```

Required behavior:

- local NEL publish uses `jsEc:js/request`
- remote exit query uses `jsExit:js/request`
- remote exit response must merge into shared store without overwriting canonical local store incorrectly
- local self-write must not be treated as remote confirmation

### 4. Make route finalize event-driven

当前 Android 首连问题不是没有首选 SN，而是 ACC/NEL 到货后必须立刻推进 route finalize。

Route finalize should be driven by events:

- ACC config ready -> wake route finalize
- local NEL ready -> wake route finalize
- timer/backoff -> fallback only

The current project already has `routeFinalizeWakeCh` / `wakeRouteFinalize()` skeleton. This change must lock it down with tests and ensure it is the official behavior.

### 5. Keep Android UI and business flow unchanged

This change must not alter:

- UI style
- login/logout flow
- connect/disconnect button behavior
- VpnService TUN ownership model
- Windows build output shape

## Non-Goals

- Do not redesign MQTT protocol fields.
- Do not change topic casing such as `jsEc` / `jsExit`.
- Do not remove HTTP MQTT fallback in this change.
- Do not rewrite Android UI.
- Do not change Windows service/exe packaging.
- Do not replace event-driven route finalize with only shorter sleep/backoff.

## Impact

Primary files:

- `UgreenConnectHost/mqtt_compat.go`
- `UgreenConnectHost/mqtt_compat_test.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/internal/mqttgateway/*`
- `UgreenConnectHost/*_test.go`

Validation:

- `rg "newHostMQTTCompat|hostMQTTCompat" UgreenConnectHost`
- `go test ./internal/mqttgateway`
- `go test .`
- Android debug build and device connect smoke test
