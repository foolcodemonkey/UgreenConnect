## Context

当前后台预热线路可以拿到控制面静态/半静态数据，但没有完整推进到 route-ready。

现有链路：

1. 登录成功后 `session-ready` warmup 会执行注册与 acceleration payload 获取。
2. `applyRegisteredCtrlIdentity()` 会设置 `registeredSerial` / `cloudSN` / `localSN`。
3. `EDGE_VNET_IP` 会作为 SN authority，生成 HK / US catalog。
4. `session-ready` 和 `rerun:no_export_sn_from_vnet` 被配置为 lightweight，不主动 query devices。
5. MQTT gateway 在未 locked identity 时允许 broker 连接，但不会 query devices。
6. SN -> NEL 解析依赖 `QueryNEL(sn)`，而 `QueryNEL` 最终依赖 gateway 的 device map。

因此当前缺口不是“没有 HK / US”，而是“没有 locked MQTT identity + device map + route prefetch”。

## Goals

- 登录后后台预热可在不点击连接的情况下完成 MQTT identity sync。
- identity sync 成功后，gateway 可主动刷新 remote-exit device map。
- vnetip catalog 中的 default/selected SN 可触发 SN -> NEL prefetch。
- 成功解析的 remote NEL 必须进入现有 route cache / route state，使连接时可直接消费。
- 失败必须可观测，不能被 UI 的 HK / US catalog 展示误认为 route ready。

## Decisions

### 1. Session-ready warmup may prepare control-plane route inputs

`session-ready` 仍不得启动数据面，但可以执行控制面准备工作：

- register identity
- MQTT identity sync
- query devices
- route prefetch

这些动作不应改变 connect state 到 `CONNECTING` 或 `CONNECTED`。

### 2. MQTT identity sync is distinct from data-plane connect

本机身份来源是当前账号的 registered serial：

- `fetchUgreenConnectRegister()` returns serial
- `applyRegisteredCtrlIdentity(serial)` derives `localSN` and `cloudSN`
- `syncMQTTGatewayIdentity()` sends `IdentityRequest` to gateway
- gateway `SetIdentity()` locks active `device_id`

该链路只依赖有效登录 session 与 MQTT gateway/broker 可用性，不依赖用户点击连接。

### 3. VNetIP remains SN authority

出口 SN collection MUST use `EDGE_VNET_IP.exportEdge` as the authority.

ACC embedded `vnetIp` may be observed for diagnostics, but MUST NOT replace the primary SN authority unless a later spec changes that rule.

### 4. Route readiness is separate from catalog visibility

ACC device list may show HK / US when catalog exists, but route-ready fields are only valid after SN -> NEL succeeds:

- `routeStatus=ok`
- `route40`
- `routeLabel`
- `routeSource`

If route readiness is absent or pending, UI/diagnostics must not imply the出口 is usable.

### 5. Background failures must remain non-fatal

If identity sync, query devices, or SN -> NEL prefetch fails during background warmup:

- Host MUST keep the user logged in.
- Host MUST keep catalog/links cache.
- Host MUST expose the failure as pending/diagnostic state.
- The later manual connect path MUST still retry and may recover.

## Risks

### 1. More background control-plane traffic

Identity sync and query devices may increase broker/control-plane traffic after login. Implementations should use existing throttling, generation guards, and dedupe fingerprints.

### 2. Session replacement races

Background identity sync and route prefetch must be bound to the current session generation. Old-session results must not write route cache or gateway identity after account replacement/logout.

### 3. UI semantics may need adjustment

Existing UI primarily shows `DisplayCode`. If route readiness is introduced more clearly, UI should avoid presenting HK / US as fully available when only catalog exists.

## Open Questions

- Should background prewarm resolve only default/selected SN, or all vnetip exportEdge SNs?
- Should UI hide non-route-ready devices, or show them with pending/unavailable state?
- What timeout/retry budget should apply to background SN -> NEL prefetch?
