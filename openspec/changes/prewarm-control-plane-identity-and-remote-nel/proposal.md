## Why

当前登录后不点击“连接”时，Host 已经会启动控制面后台预热，并且可以拿到：

- `registeredSerial`
- `/ctrl/v1/edgeNode/acceleration` links payload
- `EDGE_VNET_IP.exportEdge` 中的 HK / US 出口 SN
- `EDGE_NODE_ACCELERATION` 与 ACC 配置

但是远端出口 NEL 仍拿不到。已观察到的运行时证据包括：

- `connection warmup register ready: reason=session-ready serial=...`
- `ACC catalog authority=vnetip exports=2 catalog=2 ...`
- `connection warmup query devices skipped: reason=session-ready mode=lightweight`
- `mqtt-gateway: skip initial query until device_id locked current=`
- `device identity not locked`
- `route pending: device not found: <export-sn>`

这说明后台预热已经拿到 catalog/config，但没有把本机会话身份同步并锁定到 MQTT gateway，也没有基于 vnetip 出口 SN 主动完成 SN -> NEL 预取。因此 UI 可以展示 HK / US 候选出口，但 route readiness 仍为空。

## What Changes

本 change 只定义规格，不实现代码。目标是让登录后的后台控制面预热，在用户未点击连接的情况下，也能完成可路由出口所需的最小控制面状态：

1. 登录 session-ready 后，Host MUST 获取或复用当前账号的 registered serial。
2. Host MUST 将该 serial 派生出的本机 MQTT identity 同步到 MQTT gateway，并锁定 `device_id`。
3. MQTT gateway identity locked 后，Host MUST 能触发 device query。
4. Host MUST 从 vnetip `exportEdge` catalog 中收集候选出口 SN。
5. Host MUST 对 primary/default 或 selected 出口 SN 主动预取远端 NEL，并缓存 route label。
6. UI 列表 MUST 能区分“候选出口已发现”和“出口 route/NEL 已就绪”。

## Impact

- `UgreenConnectHost/main.go`
- `UgreenConnectHost/route_resolver.go`
- `UgreenConnectHost/message_pump.go`
- `UgreenConnectHost/internal/mqttgateway/*`
- `UgreenConnectUI` 的 ACC device route readiness 展示语义
- runtime sidecar / log observability for identity sync, query devices, and SN -> NEL prefetch

## Non-Goals

- 不改变用户点击连接后的数据面连接编排。
- 不改变 MQTT broker 协议。
- 不要求后台预热启动 TUN、应用 core config、或进入 CONNECTED 状态。
- 不要求所有 HK / US 出口都必须在后台成功解析 NEL；第一阶段至少保证 default/selected primary route readiness 可观测。
