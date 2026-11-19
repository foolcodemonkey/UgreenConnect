# Implementation Plan: Cross-Account Runtime Isolation and Route-State Integrity

## Overview

本计划将 `purge-session-bound-runtime-caches-on-logout` 这份 OpenSpec 落成一个可执行实现序列，目标是同时解决两类问题：

1. 账号 A logout / account switch 后的 session-bound runtime residue 污染账号 B
2. runtime cache / route resolver reload 在来源缺失时把已有有效 ACC 状态 destructive downgrade 成 `no_export_sn_from_acc`

经过这轮日志和代码复盘，还必须补上第三类问题：

3. `true -> true` 的账号替换与旧 session 异步 worker 结果污染，没有被当成 first-class session rollover 治理

以及第四类当前连接确定性问题：

4. 当前账号点击连接时，`no_export_sn_from_acc` 仍被当成被动 pending，而不是主动从 control payload 补齐 `ACC/vnetip` 并恢复 route state

该问题已经在 Windows 双账号场景中复现：

- 账号 A 可把 Host 推进到 pending route state
- logout 后同进程登录账号 B 仍可能继承该坏状态
- 重启应用后账号 B 又恢复正常

因此实现必须同时覆盖 logout reset、session replacement reset、hydration guardrail、route resolver merge semantics、async generation guard、控制面主动补齐、以及回归测试。

## Architecture Decisions

- 以现有 logout 主链为唯一 session reset 编排入口，不新增第二套 account-switch reset 逻辑
- `true -> true` account replacement 必须复用同一条 session reset 编排入口
- 优先补回归测试，再做实现，避免“看起来修好了”但缺乏稳定证据
- 将 MQTT residue 与 route residue 视为同一类 session-bound state，一并治理
- 将“缺失来源”统一定义为 `unknown / absent`，而不是 empty overwrite
- 将异步 worker 的 stale result apply 视为 session-bound contamination，而不是单独的偶发 bug
- 将 `no_export_sn_from_acc` 视为控制面缺件恢复信号，而不是只做 lightweight retry 的普通 pending
- 在第一阶段不重构 runtime-dir 目录结构，只修语义与边界

## Dependency Graph

```text
logout/auth session change
    │
    ├── session identity / fingerprint transition
    │       ├── same-session refresh
    │       └── true->true account replacement
    │
    ├── session-bound memory reset
    │       ├── control-plane hot state
    │       ├── MQTT gateway session state
    │       ├── route resolver runtime state
    │       └── warmup / prefetch state
    │
    ├── session-bound disk artifact purge
    │       ├── runtime-cache.json
    │       ├── selected-acc-device.json
    │       ├── edge-acc-config.json / vnetip-mapping.json / acc-route-cache.json
    │       └── generated config / runtime sidecars
    │
    ├── async worker generation isolation
    │       ├── message pull loop
    │       ├── MQTT verification workers
    │       ├── warmup timers
    │       └── route prefetch / deferred apply workers
    │
    └── next-login hydration / reload
            ├── runtimeCache hydration rules
            ├── legacy sidecar compatibility merge
            └── route resolver reload semantics
    
connect warmup / current-session bootstrap
    ├── control payload fetch
    ├── active ACC / vnetip consume
    ├── route prefetch
    └── no_export_sn_from_acc recovery
```

实现顺序必须先锁定测试，再修 reset，再修 hydration / reload，再补日志与收尾。

## Task List

### Phase 1: Reproduce and Lock the Failure in Tests

#### Task 1: Add a dual-account contamination regression test

**Description:**  
为 Host 增加双账号回归测试，覆盖“账号 A 先进入 pending / degraded route state，logout 后账号 B 在同进程登录时不得继承该状态”。

**Acceptance criteria:**
- [ ] 存在一个测试明确模拟账号 A -> logout -> 账号 B 的最小链路
- [ ] 测试能表达账号 A 触发 `no_export_sn_from_acc` 或等价 degraded route state
- [ ] 测试断言账号 B connect 前已清空 A 的 pending route reason / selected ACC / MQTT residue

**Verification:**
- [ ] 运行相关 Host 测试命令并看到新增测试通过
- [ ] 测试在修复前应能稳定暴露问题或通过 mock/fixture 明确约束坏行为

**Dependencies:** None

**Files likely touched:**
- `UgreenConnectHost/auth_api_test.go`
- `UgreenConnectHost/connect_status_test.go`
- `UgreenConnectHost/route_resolver_cache_test.go`
- `UgreenConnectHost/internal/mqttgateway/service_test.go`

**Estimated scope:** Medium

#### Task 2: Add a route-state downgrade regression test

**Description:**  
补测试锁定“已有有效 ACC/defaultSN/export 状态时，缺失的 compatibility source 不得把状态覆盖成空”。

**Acceptance criteria:**
- [ ] 测试先建立有效 `ACC/defaultSN/export/routes`
- [ ] 测试再模拟 `edge-acc-config.json` / `vnetip-mapping.json` 缺失或 store miss
- [ ] 测试断言 reload 后不会变成 `catalog=0` / `defaultSN empty` / `no_export_sn_from_acc`

**Verification:**
- [ ] 运行 route resolver / runtime cache 相关测试并看到新增断言通过

**Dependencies:** None

**Files likely touched:**
- `UgreenConnectHost/route_resolver_cache_test.go`
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/route_resolver.go`

**Estimated scope:** Medium

### Checkpoint: Regression Locked

- [ ] 双账号污染路径已有测试覆盖
- [ ] destructive downgrade 路径已有测试覆盖
- [ ] `true -> true` account replacement 路径已有测试覆盖
- [ ] 后续实现将以这些测试作为完成证据

### Phase 2: Finish Session-Bound Reset Semantics

#### Task 3: Normalize logout/account-switch reset orchestration

**Description:**  
审计并补齐 `clearConnectionRuntimeCachesOnLogout()` 主链，确保 MQTT、route resolver、warmup、selected ACC、runtime cache、generated config sidecars 全部在一个编排点清空。

**Acceptance criteria:**
- [ ] logout 后 session-bound memory state 统一清空
- [ ] logout 后 session-bound disk artifacts 被删除或写回 idle baseline
- [ ] reset 失败不阻断 logout，但会打出明确告警

**Verification:**
- [ ] 运行 logout / auth / MQTT / route resolver 相关测试
- [ ] 人工检查日志，确认 reset 顺序与结果可观测

**Dependencies:** Task 1

**Files likely touched:**
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/auth_api.go`
- `UgreenConnectHost/mqtt_gateway_adapter.go`
- `UgreenConnectHost/route_resolver.go`

**Estimated scope:** Medium

#### Task 3.1: Promote `true -> true` session replacement to logout-equivalent reset

**Description:**  
修正 session change contract，不能只用 `hasSession bool`。当 session fingerprint 变化但 `hasSession` 仍为 `true` 时，Host 必须执行与 logout 等价的 reset orchestration，再以 fresh session 重新启动后续链路。

**Acceptance criteria:**
- [ ] session change callback 能区分 same-session refresh 与 account/token replacement
- [ ] `true -> true` replacement 会触发完整 session-bound cleanup
- [ ] replacement 后 message pump / warmup / MQTT identity 会按 fresh session 重新启动

**Verification:**
- [ ] 运行 auth / account-switch / warmup 相关测试
- [ ] 日志可明确看出本次变更是 `session replacement` 而不是普通 `session-ready`

**Dependencies:** Task 1, Task 3

**Files likely touched:**
- `UgreenConnectHost/auth_api.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/runtime_cache.go`

**Estimated scope:** Medium

### Phase 3: Fix Hydration and Reload Guardrails

#### Task 4: Make runtime hydration session-aware and non-destructive

**Description:**  
修正 `hydrateRuntimeCacheAfterLogin()` 以及相关 runtime restore 逻辑，确保只恢复当前 session 允许对象，并禁止缺失来源触发 empty overwrite。

**Acceptance criteria:**
- [ ] hydration 只读取当前有效 session 的允许缓存
- [ ] diagnostics / snapshot / deleted sidecar 文件不参与恢复
- [ ] source missing / store miss 被视为 `unknown` 而非 empty overwrite

**Verification:**
- [ ] 运行 runtime cache / login hydration 相关测试
- [ ] 人工检查关键日志，确认没有 destructive downgrade

**Dependencies:** Task 2, Task 3

**Files likely touched:**
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/auth_api.go`
- `UgreenConnectHost/main.go`

**Estimated scope:** Medium

#### Task 5: Harden route resolver merge/reload semantics

**Description:**  
修正 route resolver 对 `edge-acc-config.json`、`vnetip-mapping.json`、selected ACC、runtime cache 的兼容 merge 逻辑，让已有有效 route state 只有在 authoritative reset / authoritative empty payload 下才会被清空。

**Acceptance criteria:**
- [ ] route resolver reload 不会因兼容来源缺失而把有效 ACC state 清空
- [ ] 仅在 logout reset 或 authoritative empty payload 时允许清空 catalog/defaultSN
- [ ] `no_export_sn_from_acc` 只在真实缺失出口、而非本地 merge 错误时出现

**Verification:**
- [ ] 运行 route resolver / connection orchestration 相关测试
- [ ] 复查失败日志对应路径，确认已不可再触发 destructive downgrade

**Dependencies:** Task 2, Task 4

**Files likely touched:**
- `UgreenConnectHost/route_resolver.go`
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/message_pump.go`

**Estimated scope:** Medium

#### Task 5.1: Add session-generation guards for async workers

**Description:**  
为 message pull、MQTT verification、warmup rerun、route prefetch 等异步 worker 增加 session generation / stale-result guard，确保旧 session 的返回结果不会在新 session 中继续 apply。

**Acceptance criteria:**
- [ ] 旧 session 的 message pull 结果在 generation mismatch 时会被丢弃
- [ ] MQTT verification / retry publish 不会跨账号继续污染当前 session
- [ ] warmup / deferred apply / route prefetch worker 在 session replacement 后不会继续写当前状态

**Verification:**
- [ ] 运行 account-switch / MQTT / message-pump 相关测试
- [ ] 人工检查日志，确认 stale-generation 路径可见

**Dependencies:** Task 3.1, Task 5

**Files likely touched:**
- `UgreenConnectHost/message_pump.go`
- `UgreenConnectHost/internal/mqttgateway/service.go`
- `UgreenConnectHost/main.go`

**Estimated scope:** Medium

#### Task 5.2: Make `no_export_sn_from_acc` actively recover from control payload

**Description:**  
修正点击连接的 warmup/bootstrap 语义：当 `links` 与 `local NEL` 已经就绪，但主 ACC route 仍卡在 `no_export_sn_from_acc` 时，Host 必须主动消费当前 `/ctrl/v1/edgeNode/acceleration` payload 中可用的 `ACC/vnetip` 元数据，并立即触发 route recovery，而不是只靠 rerun + 被动 message pull。

**Acceptance criteria:**
- [ ] warmup 在获取 acceleration payload 后，会主动检查并应用 payload 内的 `ACC` / `vnetip`
- [ ] 如果 payload 已能提供 primary/selected export SN，则 Host 会立刻触发 route prefetch / NEL resolve
- [ ] `no_export_sn_from_acc` 不再仅靠 lightweight rerun 维持，而是带有明确的 active recovery 语义
- [ ] 在当前账号场景下，`ACC/vnetip` 已随 control payload 到达时，不再长时间卡在 `ROUTE_TABLE_SYNCING`

**Verification:**
- [ ] 运行 warmup / route recovery 回归测试
- [ ] 复现日志中可以看到：先消费 control payload 的 `ACC/vnetip`，再进入 route ready / data-plane apply

**Dependencies:** Task 4, Task 5

**Files likely touched:**
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/route_resolver.go`
- `UgreenConnectHost/main_warmup_test.go`

**Estimated scope:** Medium

### Checkpoint: Runtime Semantics Fixed

- [ ] logout/account-switch 后无跨账号 residue
- [ ] `true -> true` account replacement 后无跨账号 residue
- [ ] reload/hydration 遇到缺失来源不再降级有效 route state
- [ ] 旧 session async result 不再污染当前 session
- [ ] `no_export_sn_from_acc` 会触发主动控制面补齐，而不是无限被动 pending
- [ ] 双账号和 downgrade 回归测试全部通过

### Phase 4: Instrumentation, Review, and Final Validation

#### Task 6: Add observability for reset and downgrade decisions

**Description:**  
补充结构化日志，明确记录：

- 本次 logout/reset 清掉了哪些 session-bound state
- 本次 session change 是否属于 logout / refresh / replacement
- 哪个来源被判定为 `unknown`
- 哪个 async result 因 generation mismatch 被丢弃
- 是否发生了 route-state preserve / downgrade / authoritative clear

**Acceptance criteria:**
- [ ] 关键 reset 编排步骤有统一日志
- [ ] route resolver reload 决策有 preserve vs clear 的明确原因
- [ ] 双账号问题复现时可以从日志直接看出污染是否被阻断

**Verification:**
- [ ] 运行测试并抽查日志输出
- [ ] 人工验证日志足以支持后续排障

**Dependencies:** Task 3.1, Task 5.1

**Files likely touched:**
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/route_resolver.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/message_pump.go`
- `UgreenConnectHost/internal/mqttgateway/service.go`

**Estimated scope:** Small

#### Task 7: Run focused review and cleanup

**Description:**  
对变更做一次针对性 review，确认没有把问题再次收窄成“只修 MQTT”，也没有引入过度清理导致的同 session 恢复回归。

**Acceptance criteria:**
- [ ] 代码 review 覆盖 session boundary、hydration、route resolver 三个面
- [ ] 相关测试通过
- [ ] OpenSpec `tasks.md` 中与本轮实现对应项可打勾

**Verification:**
- [ ] 运行相关测试集
- [ ] 人工 review 通过

**Dependencies:** Task 6

**Files likely touched:**
- review only or small follow-up edits

**Estimated scope:** Small

### Checkpoint: Complete

- [ ] 双账号污染问题有自动化回归覆盖
- [ ] route-state destructive downgrade 有自动化回归覆盖
- [ ] `true -> true` session replacement 有自动化回归覆盖
- [ ] logout/account-switch 与 next-login 语义一致且可观测
- [ ] OpenSpec 与实现保持一致

## Risks and Mitigations

| Risk | Impact | Mitigation |
|------|--------|------------|
| 只修 MQTT，不修 route reload | High | 以 Task 2 / Task 5 的 downgrade 测试作为强制门禁 |
| 只修 logout，不修 `true -> true` replacement | High | 以 Task 3.1 的 replacement 回归测试作为门禁 |
| 过度清理导致同 session 合法恢复丢失 | Medium | 把 authoritative reset 与 unknown source 明确区分 |
| 旧 worker 结果晚到并污染新 session | High | 以 Task 5.1 的 generation guard 和日志作为强制约束 |
| 测试只覆盖 happy path，没覆盖 degraded path | High | 双账号污染和 sidecar missing 都单独建回归 |
| 日志不够细，后续仍难定位 | Medium | 在 reset 与 reload 决策点补结构化日志 |

## Open Questions

- `edge-acc-config.json` / `vnetip-mapping.json` 当前是否仍需要作为恢复输入，还是应完全降为 diagnostics/compat only
- `hydrateRuntimeCacheAfterLogin()` 当前允许恢复的最小对象集合应收敛到哪一层
- 是否需要把“authoritative empty payload”在代码里显式建模，避免和 source missing 混淆
- session fingerprint 应该直接基于 token，还是基于 account identity + token generation 组合
