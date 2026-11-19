## Capability: logout-session-cache-hygiene

### Summary

`UgreenConnectHost` 在退出账号后，必须删除所有账号相关运行期配置产物与预热状态，并防止下一账号登录时复用上一账号的落盘或内存热状态。

### Requirements

#### R1. Logout MUST delete all account-scoped runtime files

退出登录成功后，Host MUST 删除所有账号相关运行期文件，至少包括：

- `auth-session.json`
- `runtime-cache.json`
- legacy selected ACC / route cache / acc config / vnetip files
- generated core config sidecars
- runtime metadata / snapshot / identity sync sidecars

同时，Host MUST 将当前 Core 入口配置重置为 idle profile，而不是继续保留上一账号生成的活动配置。

#### R2. Logout MUST clear all session-bound memory state

退出登录后，Host MUST 清空所有会影响下一次连接决策的会话级内存状态，包括：

- cached links / local NEL / ACC payload
- registered serial / local SN / cloud SN
- connection warmup state
- route prefetch state
- MQTT active identity / device subscriptions / pending session state

#### R3. Warmup and prefetch state MUST NOT survive account logout

任何由“点击连接”或后台重试引入的预热状态，在 logout 后：

- MUST be canceled or invalidated
- MUST NOT rerun automatically for the next account
- MUST NOT contribute stale candidates, retries, or selected routes to the next login

#### R4. Only logs and install-time static config MAY remain after logout

logout 之后允许继续保留的内容只应包括日志与安装级静态配置。账号相关运行期文件：

- MUST be deleted
- MUST NOT be treated as session restore input
- MUST NOT repopulate links / local NEL / ACC route / MQTT identity

#### R5. Next-account login MUST start from fresh session state

前一个账号 logout 后，新账号登录时：

- Host MUST NOT restore previous-account warmup state
- Host MUST NOT replay previous-account MQTT identity or device subscriptions
- Host MUST NOT reuse previous-account ACC selection, route cache, or local NEL

#### R5.1 `true -> true` account replacement MUST be treated as session rollover

如果 Host 当前仍处于 `hasSession=true`，但用户直接登录了另一个账号，或 token replacement 已使当前 session identity 发生变化，则：

- Host MUST treat that transition as session rollover rather than ordinary session continuity
- Host MUST execute logout-equivalent session-bound cleanup before new-account connect begins
- Host MUST restart message pull, MQTT identity, warmup, and route hydration from fresh session inputs

仅凭 `hasSession bool` 不足以判定该场景；实现 MUST 结合 session fingerprint 或等价 session identity 信息进行区分。

#### R6. Missing compatibility sources MUST NOT overwrite valid ACC route state

当 Host 在同一有效 session 内执行 runtime hydration、route resolver reload、或 legacy sidecar merge 时：

- missing / absent / not-yet-synced sources MUST be treated as unknown
- Host MUST NOT overwrite an already-valid `ACC/defaultSN/export/routes` state with empty values solely because one source file is missing
- Host MUST NOT downgrade a valid route state to `catalog=0`, `defaultSN empty`, or `no_export_sn_from_acc` unless an authoritative reset or authoritative empty payload explicitly requires it

#### R6.1 Stale async results MUST NOT cross session generations

对于 message pull、MQTT verification/retry publish、warmup rerun、route prefetch、deferred apply 等异步 worker：

- each worker MUST be bound to the session generation that started it
- if the active session has changed before the worker applies its result, the result MUST be discarded
- old-session async results MUST NOT update current runtime cache, route state, MQTT identity, sidecar files, or connect state

该要求适用于显式 logout 后的新登录，也适用于 `true -> true` account replacement。

#### R6.2 `no_export_sn_from_acc` MUST trigger active control-plane metadata recovery

当当前 session 的连接预热已经拿到：

- registered serial
- links
- local NEL

但主 ACC route 仍 unresolved，并返回 `no_export_sn_from_acc` 时：

- Host MUST treat that state as missing control-plane metadata rather than ordinary retry-only pending
- Host MUST inspect the latest `/ctrl/v1/edgeNode/acceleration` payload for `ACC` / `vnetip`
- if that payload already contains usable `ACC` / `vnetip`, Host MUST apply it immediately to route resolver / runtime cache
- Host MUST then trigger route prefetch / NEL resolve for the newly-available primary or selected export SN

Host MAY remain pending only if those active recovery steps still do not produce authoritative route metadata.

#### R7. Account switch MUST break cross-account route contamination deterministically

如果账号 A 曾把运行态推进到 `ROUTE_TABLE_PENDING`、`no_export_sn_from_acc`、或其他 session-bound pending state：

- logout/account switch MUST invalidate that state before account B login begins
- account B login MUST rebuild route / ACC / MQTT identity from fresh session inputs only
- account B MUST NOT inherit account A's route pending reason, selected ACC residue, or degraded route catalog

### Scenarios

#### Scenario: Logout clears session-bound files and memory

- **GIVEN** a logged-in account has produced runtime cache, warmup state, and MQTT identity
- **WHEN** the user logs out successfully
- **THEN** session-bound memory state MUST be cleared
- **AND** session-bound files MUST be removed or reset to empty

#### Scenario: Logout deletes account-scoped runtime artifacts

- **GIVEN** runtime config sidecars and snapshots were produced by account A
- **WHEN** a different account logs in
- **THEN** those account-scoped runtime artifacts MUST already be deleted
- **AND** Host MUST NOT hydrate links, local NEL, ACC route, or MQTT identity from them

#### Scenario: Next login does not reuse previous warmup

- **GIVEN** account A has triggered connection warmup and route prefetch
- **AND** account A logs out
- **WHEN** account B logs in
- **THEN** Host MUST start from fresh session state
- **AND** Host MUST NOT continue account A's warmup, retries, route selection, or MQTT session state

#### Scenario: Legacy sidecar file is missing during reload

- **GIVEN** the current session already has a valid ACC catalog and default SN in memory
- **AND** one compatibility source such as `edge-acc-config.json` or `vnetip-mapping.json` is missing
- **WHEN** Host reloads runtime cache or route resolver state
- **THEN** Host MUST treat the missing source as absent rather than authoritative empty state
- **AND** Host MUST NOT degrade the valid ACC catalog to `catalog=0` or `defaultSN empty`

#### Scenario: Account A failure does not poison account B

- **GIVEN** account A has entered a pending route state such as `no_export_sn_from_acc`
- **WHEN** account A logs out and account B logs in within the same process
- **THEN** Host MUST clear account A's session-bound route, MQTT, and warmup residue before account B connect starts
- **AND** account B connect MUST NOT inherit account A's pending route reason

#### Scenario: Direct account replacement is treated as fresh session

- **GIVEN** account A is still in a valid logged-in state
- **WHEN** the user directly logs into account B without an explicit logout
- **THEN** Host MUST treat the transition as session rollover
- **AND** Host MUST perform logout-equivalent cleanup before account B connect starts
- **AND** account B MUST NOT inherit account A's route pending reason, MQTT identity, or warmup residue

#### Scenario: Old session async result arrives after account replacement

- **GIVEN** account A has already started message pull or MQTT verification workers
- **AND** the active session changes to account B before those workers finish
- **WHEN** an old account A worker result arrives late
- **THEN** Host MUST discard that stale-generation result
- **AND** Host MUST NOT apply it to account B's runtime state

#### Scenario: Current-session warmup actively recovers from control payload

- **GIVEN** the current session has already resolved `links` and `local NEL`
- **AND** the latest acceleration payload already includes `ACC` and/or `vnetip`
- **WHEN** primary route resolution would otherwise return `no_export_sn_from_acc`
- **THEN** Host MUST first apply that control payload metadata
- **AND** Host MUST actively trigger route recovery for the primary or selected export SN
- **AND** Host MUST NOT remain in `ROUTE_TABLE_SYNCING` solely because it failed to consume already-available control payload metadata
