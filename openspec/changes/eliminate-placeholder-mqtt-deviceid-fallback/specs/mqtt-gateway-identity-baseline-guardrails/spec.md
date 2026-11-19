## Capability: mqtt-gateway-identity-baseline-guardrails

### Summary

`UgreenConnectHost` 的 MQTT gateway 必须避免在无会话或未锁定 identity 时，使用占位 `deviceId` 或旧 clients map 重新订阅错误设备 topic。

### Requirements

#### R1. Packaged MQTT config MUST NOT ship a subscribable placeholder device ID

发布到 Windows 和 Android 的 `mqtt-gateway.json` 不得包含会直接进入运行时订阅语义的占位 `deviceId`，例如 `E123456`。

#### R2. Gateway MUST support a neutral no-device state

当 gateway 尚未完成 identity sync 或在 logout/reset 之后：

- gateway MUST allow an empty active device identity
- gateway MUST NOT require falling back to a placeholder config device ID

#### R3. Unlocked identity MUST NOT subscribe device topics

当 gateway identity 未锁定时：

- gateway MAY subscribe public response topics
- gateway MUST NOT subscribe `devices/<id>_*`
- gateway MUST NOT send device-scoped query requests

#### R4. Logout/reset MUST NOT reactivate a placeholder or previous cloud device

logout 或 session reset 后：

- gateway MUST clear the active device identity
- gateway MUST clear stale device-topic subscriptions
- gateway MUST NOT reactivate a placeholder config device ID
- gateway MUST NOT infer a previous account cloud device from stale clients map

#### R5. Valid login identity sync MUST still subscribe the correct device topic

当用户成功 login 且 Host 完成 identity sync 后：

- gateway MUST lock onto the new account identity
- gateway MUST subscribe the new device topic
- gateway MUST NOT retain previous account or placeholder device topics

### Scenarios

#### Scenario: Broker reconnects after logout

- **GIVEN** the user has logged out
- **WHEN** MQTT reconnects before the next login
- **THEN** gateway MUST NOT subscribe `devices/E123456_*`
- **AND** gateway MUST NOT re-activate the previous account cloud device

#### Scenario: Stale clients map arrives while no identity is locked

- **GIVEN** gateway has no locked identity after logout/reset
- **WHEN** a stale clients map is received
- **THEN** gateway MUST NOT infer and activate a previous cloud device identity from that map

#### Scenario: New account logs in after logout

- **GIVEN** the previous account has logged out and gateway is in a neutral no-device state
- **WHEN** a new account logs in and Host syncs MQTT identity
- **THEN** gateway MUST subscribe only the new account device topic
