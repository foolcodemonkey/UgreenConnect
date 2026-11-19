## Why

当前项目已经有一部分 logout 清理逻辑，但它还没有形成一个完整、可验证的“账号会话边界”。

从代码现状看，退出登录后已经会清掉：

- `auth-session.json`
- `runtime-cache.json`
- MQTT gateway session state
- route resolver 的内存态
- 连接预热队列与若干 control-plane hot state

但仍有几个明显风险没有被统一约束：

- 运行目录中的大量诊断快照文件默认会持续保留
- `host-runtime.json`、`core-config.generated.yaml`、`core-config.last-good.yaml`、`core-runtime-config.json` 等运行期文件没有明确的 logout 清理语义
- “点击连接按钮”的预热逻辑虽然会清定时器和部分内存态，但没有 spec 明确要求不得在下个账号继续复用上个账号的会话级快照
- 当前代码没有一份可审计的清单来区分：
  - 哪些文件/缓存属于账号会话级，logout 后必须清
  - 哪些文件属于进程级诊断或安装级配置，可以保留

这会导致后续继续优化连接预热、路由预取、ACC/NEL 快取时，很容易又把上一账号的热状态带进下一账号。

最近的 Windows 双账号问题已经证明这个缺口会直接演变成跨账号连接失败：

- 账号 A 登录并点击连接后，Host 已拿到 `ACC/VNETIP/defaultSN`
- 账号 A 连接失败一次或 logout 后，部分 MQTT / route / runtime cache 残留继续留在同一进程
- 账号 B 再登录时，即使认证成功、心跳正常、NC ecAddr 正常，也会卡在 `route pending: no_export_sn_from_acc`
- 重启应用后重新登录账号 B 又能立即成功

这说明问题不是单个账号静态配置错误，而是客户端在“账号切换后的运行态重建”上缺少确定性边界：

- 上一账号的 session-bound state 没有被完全销毁
- route resolver / runtime cache reload 允许“缺失来源”把已有有效 ACC state 覆盖成空
- 下一账号的连接流程会继承这个坏状态并继续使用它

进一步回看这份 change 为什么“已经做了 logout 清理和 reload guardrail”却仍然没挡住当前问题，原因不是某个已定义 task 没做，而是原来的 spec 还少了两个关键边界：

- 它主要约束了 `logout -> next login`，但没有把 `old session still valid -> direct new login` 视为同等强度的 session rollover
- 它主要约束了静态缓存和落盘产物，但没有把 message pull、MQTT verification、warmup rerun 这类异步 worker 的“跨 session 结果污染”纳入 contract

当前代码里 `authGateway` 只向上游暴露 `hasSession bool`，不能区分：

- 同一账号 session 续期
- 不同账号 / 不同 token 的 `true -> true` 替换

所以一旦用户没有显式 `/api/logout`，而是直接重新登录另一个账号，Host 往往不会执行完整 reset orchestration。与此同时，旧 session 的长轮询和后台 goroutine 仍可能继续返回并写入当前进程状态。当前 `lixing.qin@oceanbluecloud.com` 卡在 `no_export_sn_from_acc`，就是这个缺口暴露出来的结果。

同一轮日志还暴露了另一条并列缺陷：即使没有跨账号污染，当前账号本次点击连接也可能因为控制面元数据补齐策略过于被动而长时间卡在 `ROUTE_TABLE_SYNCING`。

具体表现是：

- Host 已经拿到 `registered serial`
- `links` 已经通过 `/ctrl/v1/edgeNode/acceleration` 拿到
- `local NEL` 也已经解析成功
- 但 `ACC/vnetip/defaultSN` 仍未进入 route resolver
- warmup 只记录 `route pending: no_export_sn_from_acc`，然后继续走 lightweight rerun

这意味着当前实现仍然把 `ACC/vnetip` 的到达过度依赖于后续异步 message pull，而没有把 `no_export_sn_from_acc` 当成“控制面缺件，需要主动补齐”的恢复信号。结果是 UI 会一直停在“正在连接”，直到某次 `EDGE_VNET_IP` / `ACC` 推送恰好到达。

## What Changes

本 change 为 Host 的 logout 流程建立“账号相关运行期配置产物清理基线”，目标是在退出账号后彻底删除上一账号留下的运行期配置文件、快照文件、缓存文件与内存热状态，避免新账号复用旧账号预热结果。

### 1. Define an account-scoped runtime artifact inventory

为 `UgreenConnectHost` 明确列出 logout 后必须清理的对象清单，至少覆盖：

- 认证会话文件
- 运行期缓存文件
- 运行期生成配置文件
- 运行期快照与身份/路由 sidecar 文件
- ACC / route / vnetip / selected device 相关持久化状态
- 连接预热与 route prefetch 的内存状态
- MQTT identity / subscription / pending session state
- 任何会影响下一次连接候选选择的热状态

### 2. Treat account-scoped runtime files as purgeable artifacts

明确把运行目录文件分成两类：

- 账号相关运行期文件：logout 后必须删除
- 安装级/日志级文件：允许保留

尤其要避免 runtime snapshot 文件、manifest、生成配置文件在语义上被当作“可以保留”的灰区；只要它们承载的是账号相关运行期结果，就必须删除。

### 3. Make logout invalidate connection warmup and prefetch state

退出账号后，任何由“点击连接按钮”或后台重试引入的预热状态都必须失效，包括：

- warmup timer
- pending attempts
- cached links / local NEL / ACC payload
- route prefetch state
- 上一账号的 candidate / reject / selected ACC device

### 4. Prevent next login from hydrating previous-account state

新账号登录后允许重新做启动级 warmup，但不得从上一账号遗留的会话缓存中恢复：

- links
- local NEL
- ACC route
- selected ACC device
- MQTT active identity
- generated core config
- runtime snapshot / sidecar artifacts

这里的“新账号登录”不仅包括 `logout -> login`，还包括：

- 旧账号 session 仍有效时，直接登录另一个账号
- access token / refresh token 已实际更换，但 `hasSession` 仍然为 `true`
- 任何 `true -> true` 但 session identity 已变化的场景

这些场景 MUST 被视为 session rollover，而不是普通的 “still logged in”。

同时，任何 runtime reload / hydration / merge 都不得把“来源缺失”解释成“空值覆盖”。如果当前进程里已经持有某个账号刚收到的有效 `ACC/defaultSN/export` 状态，那么：

- 缺失的 legacy sidecar 文件
- 尚未到达的 server push
- 未命中的兼容 store

都 MUST NOT 把该有效状态降级成 `catalog=0/defaultSN empty/no_export_sn_from_acc`。

### 5. Treat account replacement as a first-class session rollover

Host 必须把以下两类事件统一纳入同一份 session reset contract：

- `true -> false -> true` 的显式 logout / login
- `true -> true` 但 session identity 已变化的账号替换 / token replacement

因此 session change callback 不能只提供 `hasSession bool`，还必须能够识别 session identity 是否变化。至少需要支持：

- previous session fingerprint
- next session fingerprint
- 是否属于同一会话续期
- 是否属于跨账号或跨 token 替换

一旦判定为 session replacement，Host MUST 执行与 logout 等价的 session-bound cleanup，并以 fresh session 重新启动：

- message pull
- MQTT identity
- warmup
- route hydration / prefetch

### 6. Reject stale async results across session generations

仅靠清理落盘和内存缓存还不够，后台异步 worker 也必须按 session generation 隔离，至少包括：

- message pull long-poll loop
- MQTT NEL verification / retry publish goroutine
- warmup rerun timer
- route prefetch / deferred apply / async resolve worker

这些 worker 在旧 session 启动后，如果其结果返回时当前 session 已变化，则：

- MUST NOT apply the result to current runtime state
- MUST NOT persist old-session route / ACC artifacts into the new session
- SHOULD emit explicit stale-generation logs

### 7. Add verification and observability

为 logout 清理增加可观测日志和测试，能够明确回答：

- 本次 logout 清掉了哪些对象
- 哪些文件被删了
- 哪些文件被保留但被标记为不会参与恢复
- 下一账号登录时使用的是 fresh state 还是 restored state
- route resolver 是否因为缺失来源发生过 destructive downgrade
- 当前 session change 是否属于 `logout`、`session refresh`、还是 `true -> true` account replacement
- 是否有旧 session 的 async result 被丢弃为 stale generation
- 当 `no_export_sn_from_acc` 发生时，Host 是否主动从当前 control payload 补齐了 `ACC/vnetip` 并触发 route recovery

### 8. Make `no_export_sn_from_acc` trigger active control-plane recovery

当连接预热已经具备：

- `registered serial`
- `links`
- `local NEL`

但主 ACC route 仍因 `no_export_sn_from_acc` unresolved 时，Host MUST NOT 仅通过 lightweight rerun 或被动等待 message pull 来恢复。

实现必须将该状态视为控制面元数据缺件，并主动执行恢复动作，至少包括：

- 检查当前 `/ctrl/v1/edgeNode/acceleration` payload 中是否已包含 `ACC` / `vnetip`
- 如果 payload 已包含这些元数据，则立即应用到 route resolver / runtime cache
- 对 newly-available primary/selected export SN 主动触发 route prefetch / NEL resolve
- 只有在主动恢复后仍缺少 authoritative route metadata 时，才允许继续维持 pending

## Impact

- `UgreenConnectHost/auth_api.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/route_resolver.go`
- `UgreenConnectHost/message_pump.go`
- `UgreenConnectHost/internal/mqttgateway/*`
- `UgreenConnectHost/mqtt_compat.go`
- runtime-dir 下的 session-bound files / snapshots / generated configs
- logout / reconnect / account-switch 相关测试与日志
