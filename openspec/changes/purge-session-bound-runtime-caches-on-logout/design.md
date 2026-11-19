## Context

当前 logout 相关实现已经具备一些正确方向，但还不是一个完整的“session boundary reset”设计。

### Baseline already in place

现有代码中，logout 成功后会通过 `authGateway.clearSession()` 删除 `auth-session.json`，并触发 `handleAuthSessionChanged(false)`。

后续 `clearConnectionRuntimeCachesOnLogout()` 已经会执行：

- `clearScheduledConnectionInputsWarmup()`
- `resetDataPlaneRuntimeState()`
- `resetControlPlaneHotStateOnLogout()`
- `mqttGateway.ResetSessionState(...)`
- `routeResolver.clearRuntimeState()`
- `runtimeCache.Clear()`

这意味着以下对象已经被覆盖：

- 认证 token 落盘
- `runtime-cache.json`
- 部分 links / local NEL / ACC payload 内存态
- MQTT active identity / device subscriptions / pending session state
- route resolver 的内存缓存
- warmup timer / pending attempts / connection snapshot

### Gaps in the current baseline

尽管如此，当前仍然存在六类缺口：

#### 1. Account-scoped runtime artifacts are not being purged as a whole

运行目录内仍会生成并保留大量文件，例如：

- `host-runtime.json`
- `host-connect-status.json`
- `core-config.generated.yaml`
- `core-config.last-good.yaml`
- `core-runtime-config.json`
- 各类 `*.snapshot.json`
- `message-pull-*`
- `connect-*`
- `local-nel-resolve.json`
- `return-path-sync.json`

这些文件是否可以保留、是否应该在 logout 时删除，目前没有统一规范。

#### 2. Some warmup inputs are cleared in code, but not protected by a durable contract

当前 `resetControlPlaneHotStateOnLogout()` 会清：

- `lastLinksPayload`
- `lastAccPayload`
- `lastNELRaw`
- `registeredSerial`
- `cloudSN`
- `localSN`
- `lastMQTTIdentityFingerprint`
- warmup/pending metadata

但没有 requirement 明确后续新增的预热缓存也必须接入 logout 清理链，因此容易出现“新加一个预热缓存，却忘了清”的回归。

#### 3. Route-related disk artifacts need stricter semantics

当前 `runtime-cache.json` 会一并承载：

- `AccConfig`
- `VNetIP`
- `SelectedAcc`
- `Routes`
- `Links`
- `LocalNEL`

logout 时 `runtimeCache.Clear()` 会删除这个文件，这是正确的。

但路由层历史上还存在这些运行目录文件：

- `edge-acc-config.json`
- `vnetip-mapping.json`
- `acc-route-cache.json`
- `selected-acc-device.json`

在 store 不可用或兼容迁移场景下，这些文件仍可能存在，需要明确 logout 后不得继续作为下一账号恢复源。

#### 4. Startup/session restore rules are too implicit

当前有：

- `ensureRuntimeCacheForStartupSession(sessionFile)`
- `hydrateRuntimeCacheAfterLogin()`

这意味着系统允许“有 session 时恢复 runtime cache”，但没有 requirement 明确：

- 只允许恢复同一账号的 fresh state
- logout 后不得再从任何前一账号文件做 hydration
- 诊断快照绝不能参与恢复

#### 5. Route resolver reload semantics are not defensive enough

从最近的 Windows 日志看，Host 在进入连接流程前已经拿到过有效 ACC 目录：

- `exports=2`
- `accGroups=1`
- `catalog=2`
- `defaultSN=...`

但在 runtime cache refresh / route resolver reload 之后，又退化成：

- `exports=0`
- `catalog=0`
- `defaultSN=`
- `pending=no_export_sn_from_acc`

这说明当前实现允许某个“缺失来源”或“不完整来源”覆盖已有有效状态。对账号切换场景来说，这属于 destructive downgrade：它会把账号 A 触发出的坏运行态保留下来，并污染账号 B。

#### 6. Session change modeling is too weak for `true -> true` account replacement

当前 `authGateway` 的 session change callback 只传递 `hasSession bool`。这会把下列两种场景混在一起：

- 同一账号 token refresh，仍属于同一 session
- 不同账号或不同 token 的 session replacement，但 `hasSession` 仍为 `true`

这样一来，用户如果没有显式 logout，而是直接登录另一个账号，Host 往往不会执行完整的 session reset orchestration。已有实现只在 `hasSession=false` 时走清理主链，因此 `true -> true` 的跨账号替换会留下旧 session 的 message pump、MQTT identity 和 warmup residue。

#### 7. Async workers can apply stale results after session replacement

当前设计主要治理了静态缓存和落盘产物，但对异步 worker 的代际隔离约束不足。至少以下链路可能在旧 session 启动后，于新 session 中继续回写结果：

- message pull long-poll
- MQTT NEL verification / retry publish
- warmup rerun timer
- route prefetch / deferred apply

这类 stale result apply 问题解释了为什么日志中仍能看到旧 deviceID 的 verification 出现在新账号登录之后。

## Goals / Non-Goals

**Goals**

- 定义完整的 logout session-bound cleanup 边界
- 定义 `true -> true` account replacement 的 session rollover 语义
- 确保所有会话级内存态在 logout 后不可再被下一账号复用
- 确保所有会话级落盘文件在 logout 后被删除或重置为空
- 把“预热缓存”纳入同一份 contract，而不是零散代码习惯
- 为后续新增缓存提供统一接入点和测试约束
- 阻止 route/runtime reload 用缺失来源破坏已存在的有效 ACC state
- 阻止旧 session 的异步 worker 结果污染当前 session

**Non-Goals**

- 本 change 不要求删除日志文件
- 本 change 不要求删除安装级静态配置文件
- 本 change 不改变账号登出接口的服务端协议
- 本 change 不在第一阶段重做 runtime-dir 目录结构

## Decisions

### 1. Introduce a formal session-bound cache inventory

需要把 Host 运行态分成三层：

- Account-scoped runtime artifacts: logout 后必须删除，且不得恢复到下一账号
- Process-runtime diagnostics/logs: 仅限真正的日志与排障输出，允许保留
- Install/static configuration: 永久保留，不参与 logout 清理

建议至少按以下方式归类：

**Account-session-bound**

- `auth-session.json`
- `runtime-cache.json`
- `selected-acc-device.json` 及兼容残留
- route resolver 的 selected ACC / acc route / vnetip / acc config 运行态
- MQTT active device identity / locked flag / device subs / pending state
- `lastLinksPayload` / `lastAccPayload` / `lastNELRaw`
- `registeredSerial` / `localSN` / `cloudSN`
- warmup timer / warmup attempts / connectionSnapshot

**Account-scoped runtime artifacts**

- `host-runtime.json`
- `host-connect-status.json`
- `core-config.generated.yaml`
- `core-config.last-good.yaml`
- `core-runtime-config.json`
- `dataplane-spec.json`
- `*.snapshot.json`
- `message-pull-*.json`
- `connect-*.json`
- `fetch-links-*.json`
- `local-nel-resolve.json`
- `return-path-sync.json`
- identity / register / route-deferred / query-after-register sidecar files

**Install/static configuration**

- 安装目录中的默认配置文件
- 非会话级二进制和静态资源

### 2. Logout MUST clear all session-bound memory state through a single orchestrated path

所有会话级内存态都必须通过同一条 logout reset 流程清理，不能依赖“谁恰好在别处被重置了”。

建议的编排层次：

- auth session clear
- control-plane session hot state clear
- data-plane runtime state clear
- MQTT session reset
- route resolver session reset
- connection warmup reset
- session-bound disk cleanup

后续新增任何 session-bound cache，都必须接入该编排路径。

### 2.1 Session replacement MUST reuse the same reset orchestration

除了显式 logout 之外，以下场景也必须复用同一条 reset orchestration：

- `true -> true` 但 session fingerprint 已变化
- 直接切换账号重新登录
- 任何会导致旧 token / 新 token 不再属于同一逻辑 session 的替换

也就是说，Host 不能把 account replacement 当成普通 “still has session” 处理，而必须视为 “logout-equivalent boundary + fresh login bootstrap”。

### 3. Account-scoped runtime artifact cleanup MUST be explicit and file-based

对于会被下一次启动或下一次登录读回的文件，logout 时必须显式删除，而不是只清内存。

第一阶段至少要求：

- 删除 `auth-session.json`
- 删除 `runtime-cache.json`
- 删除兼容残留的 `selected-acc-device.json`
- 删除独立的 route cache / acc config / vnetip mapping 会话文件
- 删除 generated core config / runtime metadata / snapshot sidecar files
- 将 `configPath` 对应的 Core 入口配置重置为 idle profile，而不是保留旧账号配置

### 4. Only logs and install-time static config MAY remain

logout 后允许继续保留的内容应只包括：

- 日志文件
- 安装级静态配置

而像 `host-runtime.json`、`host-connect-status.json`、generated config、snapshot sidecar 这类账号相关运行期产物，不应再保留。

### 5. Warmup and prefetch state MUST be invalidated on logout

任何由连接预热产生的状态，logout 后都必须视为失效：

- 定时器取消
- 重试次数清零
- pending reason 清空
- cached connectionSnapshot 清空
- route prefetch runtime state 清空
- 不能再自动 rerun 上一账号的 warmup

### 6. Restore/hydration MUST be session-aware

允许启动后或登录后做 hydration，但前提必须是：

- 当前存在有效 session
- 恢复源属于当前 session
- 恢复对象来自明确允许的 session cache

不得从 diagnostics 文件、旧账号残留文件或 logout 前的 warmup 快照恢复。

session-aware 不应只依赖 `hasSession=true/false`，还必须依赖 session identity / fingerprint。只要 session identity 已变化，restore 输入就必须先经过上一代 session 的 purge/reset，而不能直接沿用同一进程中的内存热态。

### 7. Missing sources MUST NOT destructively downgrade valid route state

对 route resolver、runtime cache、legacy sidecar compatibility merge，需要额外加一条 defensive rule：

- 如果当前内存中已经存在同一有效 session 的 `ACC/defaultSN/export/routes` 有效状态
- 某个 reload 来源只是“缺失”“未命中”“尚未同步”或“兼容文件不存在”
- 则系统 MUST treat that source as unknown / absent
- 且 MUST NOT 用它把已有有效状态覆盖成 empty / zero / pending

只有在显式 logout reset、显式 account switch reset、或当前 session 收到新的 authoritative empty payload 时，系统才允许把该状态清空。

### 8. Async workers MUST be generation-bound

所有可能跨越 session 生命周期的异步 worker，都必须与 session generation 绑定。最少包括：

- message pump long-poll loop
- MQTT verify/retry publish goroutine
- delayed warmup timer
- route prefetch / deferred apply worker

这些 worker 在启动时应捕获当前 session generation；在结果返回、写 cache、写 sidecar、apply route、confirm message 之前，必须再次校验 generation 是否仍匹配。

如果 generation 不匹配：

- 结果 MUST be discarded
- 当前 runtime state MUST NOT be modified
- SHOULD record an explicit stale-generation log entry

## Implementation Notes

### Existing code paths to audit

- `authGateway.clearSession()`
- `authGateway.captureTokens()`
- session change callback contract
- `handleAuthSessionChanged(false)`
- `handleAuthSessionChanged(true)` and `true -> true` replacement path
- `clearConnectionRuntimeCachesOnLogout()`
- `clearScheduledConnectionInputsWarmup()`
- `resetControlPlaneHotStateOnLogout()`
- `resetDataPlaneRuntimeState()`
- `mqttGateway.ResetSessionState()`
- `routeResolver.clearRuntimeState()`
- `runtimeCache.Clear()`
- `hydrateRuntimeCacheAfterLogin()`
- message pump start/stop lifecycle
- stale async worker result guard
- runtime cache / legacy ACC compatibility merge path
- route resolver reload path that consumes `edge-acc-config.json` / `vnetip-mapping.json` / selected ACC state

### Files to audit in runtime-dir

- `auth-session.json`
- `runtime-cache.json`
- `selected-acc-device.json`
- `edge-acc-config.json`
- `vnetip-mapping.json`
- `acc-route-cache.json`
- `host-runtime.json`
- `host-connect-status.json`
- `core-config.generated.yaml`
- `core-config.last-good.yaml`
- `core-runtime-config.json`
- `dataplane-spec.json`
- all `*.snapshot.json`

### Tests to add or strengthen

- logout 后 session-bound files 被删除
- logout 后 diagnostics files 仍在，但不会被 restore path 读取
- 点击连接预热后 logout，再登录其他账号时不会复用旧 warmup state
- 不显式 logout、直接从账号 A 登录切到账号 B 时，也必须触发完整 session rollover
- logout 后 MQTT/route resolver 不会自动 replay 上一账号的 session state
- 旧 session 的 message pull / MQTT verification 结果在新 session 中会被丢弃
- 缺失 legacy sidecar 文件时，不会把已存在的有效 ACC/defaultSN 状态覆盖成空
- 账号 A 触发 `no_export_sn_from_acc` 后，logout / account switch / login 账号 B 不会继承该坏状态

## Risks

### 1. Over-clearing may remove useful same-session restart recovery

如果把所有 runtime-dir 文件都删掉，会损失进程重启排障和同会话恢复能力，因此必须做分层，而不是一刀切。

### 2. Under-classifying files will leave future regressions

如果只修目前已知的几个缓存，后续新增的 warmup/prefetch 缓存仍可能绕过 logout 清理。

### 3. Compatibility files may be missed

当前已有 runtime cache store 与 legacy file path 并存的兼容逻辑，OpenSpec 必须明确兼容残留文件也属于清理范围。

### 4. Boolean-only session change modeling is insufficient

如果仍然沿用 `hasSession bool` 作为唯一 session change 信号，那么 `true -> true` 的账号替换会继续绕过 reset contract，导致本次问题再次出现。
