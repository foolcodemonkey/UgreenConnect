## Capability: mqtt-gateway-session-reset-on-account-switch

### Summary

`UgreenConnectHost` 在账号 logout 或 auth session 失效后，必须重置与该账号绑定的 MQTT gateway 会话态，避免旧账号的 device identity、topic 与 subscription 残留到下一次 login。

### Requirements

#### R1. Logout MUST reset gateway session-bound identity state

当用户 logout 或 Host 检测到 auth session 失效时：

- Host MUST reset mqtt-gateway session state
- Host MUST clear the previous account's locked device identity
- Host MUST clear any previous account extra device subscriptions

#### R2. Logout MUST remove stale MQTT subscriptions

当 gateway 当前存在旧账号订阅时：

- Host MUST stop using those old subscriptions for the next account
- gateway MUST unsubscribe stale topics when possible
- gateway MUST clear its internal subscribed topic list

#### R3. Reset MUST restore route state to baseline before the next identity sync

reset 完成后，gateway route state MUST return to its configuration baseline，而不是保留上一账号动态注入的 route hints。

#### R4. New account identity sync MUST be deterministic

当下一账号 login 并调用 `syncMQTTGatewayIdentity()` 后：

- gateway MUST treat the new identity as the only active identity
- gateway MUST rebuild subscriptions from the new identity
- previous account identity residue MUST NOT influence query / subscribe / route resolution

#### R5. Reset failure MUST NOT block logout completion

如果 gateway session-state reset 失败：

- Host MAY log a warning
- Host MUST NOT fail the logout request solely because of that reset failure

### Scenarios

#### Scenario: Logout after account A was connected

- **GIVEN** account A has already synced MQTT identity and subscribed device topics
- **WHEN** the user logs out
- **THEN** Host MUST clear account A's gateway session-bound identity and subscriptions

#### Scenario: Account B logs in after account A logout

- **GIVEN** account A previously locked a device identity in mqtt-gateway
- **WHEN** account B logs in and Host syncs MQTT identity
- **THEN** mqtt-gateway MUST subscribe using account B identity only
- **AND** mqtt-gateway MUST NOT keep account A device identity as an active residue

#### Scenario: Reset fails internally

- **WHEN** Host attempts to reset mqtt-gateway session state during logout and the reset fails
- **THEN** Host MUST log the failure
- **AND** Host MUST still complete the logout control flow
