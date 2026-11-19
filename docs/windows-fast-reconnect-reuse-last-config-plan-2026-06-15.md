# Windows 二连优先复用老配置、后台按需热更新方案

## 1. 结论先行

- 当前 Windows 二连的主要瓶颈，已经不是 `GLX` 握手，而是 `Host` 在命中热缓存后仍然继续走一次完整的 `render -> validate -> apply -> reload`。
- 当连接同时满足以下 4 个信号时：
  - `cache hit`
  - `fast path hit`
  - `route hit`
  - `local NEL hit`
- 可以把它视为“目标 full config 高概率未变化”的场景。
- 本方案不尝试在这一阶段继续深挖 `TUN` 常驻、Windows 路由接管 suspend/resume，也不新增新的配置文件。
- 本方案改为：二连在命中上述 4 个信号时，先直接复用上一次成功的 full config 恢复连接；连接稳定后不再做后台对账，而是继续沿用现有消息驱动模型，只有后台真正收到新的配置内容时才先更新 cache，再默默做一次异步热更新。

## 2. 背景

### 2.1 当前已确认的现状

- Windows 当前 `disconnect` 后，`Core` 进程优先保活，但会被切到 `idle config`，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3358-L3417) 和 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3796-L3817)。
- reconnect 时，`Host` 会重新 render full config，并调用 [applyRenderedCoreConfigAndMarkConnected](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3636-L3703)。
- `applyRenderedCoreConfigAndMarkConnected()` 内部会继续走：
  - `validateCoreConfig()`
  - [applyCoreConfigWithRollback](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5015-L5071)
  - `waitForCoreDataPlaneReady()`
- 近期日志已经证明：
  - `GLX` 的 `port register` 首包问题已被 burst 修掉
  - 二连最大的耗时已经落在 `apply/reload full config`

### 2.2 当前二连为什么看起来“没变却还重做”

- 当前 connect 主路径默认认为：
  - 每次连接都需要重新收敛控制面输入
  - 每次连接都需要重新 render 一份 full config
  - 每次连接都需要重新 apply 一次 full config
- 但从近期二连日志看，很多场景已经同时满足：
  - `connection snapshot hit`
  - `using cached local NEL fast path`
  - `ACC route cache hit`
  - `links/runtime cache hit`
- 这些信号组合在一起时，说明这次连接目标 full config 极大概率与上次已应用成功的 full config 一致。

### 2.3 为什么不直接做更激进的方案

- 不做 `TUN` 常驻 + traffic capture suspend/resume。
- 不做 Windows 路由接管更深层控制。
- 不新增新的 runtime manifest/config 文件。
- 原因是这些方案虽然收益更高，但系统层交互更深、风险更高，不适合作为当前阶段的首选方案。

## 3. 目标

### 3.1 总体目标

- 在不改变现有 `disconnect -> idle config` 语义的前提下，缩短第 2 次及之后的连接耗时。
- 把二连连接流程从“默认重新 apply full config”改成“优先复用上次成功配置，后台只在收到新内容时按需热更新”。

### 3.2 一句话方案

- `命中四个稳定信号 -> 先用老 full config 恢复 -> 后台收到新内容才更新 cache 并静默热更新`

### 3.3 非目标

- 不改变 Windows 当前的断开产品语义。
- 不把 `disconnect` 改成 `TUN` 常驻。
- 不新增新的配置文件或新的持久化结构。
- 不要求本阶段彻底消灭所有 reconnect apply。

## 4. 方案定义

### 4.1 四个信号的定义

- `cache hit`
  - 表示连接输入命中当前 memory/runtime cache snapshot。
- `fast path hit`
  - 表示 connect 走的是已有快路径，而不是重新等待控制面收敛。
- `route hit`
  - 表示 primary ACC remote route 命中已有缓存，不需要重新等待 route ready。
- `local NEL hit`
  - 表示本地 NEL 直接命中缓存 fast path，不需要重新通过 `ecAddr` 解析。

### 4.2 新的决策规则

- 当且仅当本次连接同时满足以下条件时，进入“优先复用老配置”分支：
  - `cache hit`
  - `fast path hit`
  - `route hit`
  - `local NEL hit`
- 一旦进入该分支：
  - connect 主路径不再先重新 render 最新 full config
  - connect 主路径不再先重新 apply 最新 full config
  - 而是直接复用“上一次成功的 full config”恢复数据面
- 连接成功后，不再额外启动后台对账任务。
- 后台继续沿用现有消息驱动模型：
  - 如果收到新的配置内容，先更新 cache，再异步触发一次静默热更新
  - 如果没有新的配置内容，只更新对应缓存项的 `ttl / lastSeenAt`
  - 单纯 `ttl` 变化不触发额外 reload

### 4.3 这里的“老配置”是什么

- 本方案不新增新文件。
- 直接复用当前已有的：
  - `core-config.last-good.yaml`
- 其语义重新明确为：
  - 最近一次成功应用并成功把数据面带起来的 full config
- 该文件不应被 idle config 污染。

## 5. 当前代码与问题点

### 5.1 当前 connect 主路径

- connect 主入口是 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2930-L3042)。
- 在连接输入收敛完成后，当前逻辑会继续进入 full config 渲染与 apply。
- 当前并没有一个正式的“优先复用老 full config”分支。

### 5.2 当前 apply 逻辑

- full config 由 [applyRenderedCoreConfigAndMarkConnected](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3636-L3703) 负责 apply。
- 这里会固定做：
  - 写 generated config
  - `validateCoreConfig()`
  - [applyCoreConfigWithRollback](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5015-L5071)
  - `waitForCoreDataPlaneReady()`

### 5.3 当前 last-good 的问题

- 当前 [applyCoreConfigWithRollback](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5015-L5071) 成功后，会直接写 `core-config.last-good.yaml`。
- 但 `applyIdleCoreConfig()` 也复用了这个 apply 逻辑，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3796-L3817)。
- 这意味着：
  - 一旦 disconnect 走 idle apply
  - `core-config.last-good.yaml` 很可能被 idle config 覆盖
- 结果是：
  - reconnect 时就失去了“最近一次可用 full config”的复用价值。

## 6. 新方案的主流程

### 6.1 connect 前半段保持不变

- 以下步骤先保持现状：
  - `ensureConnectionRuntimeReady()`
  - `fetchUgreenConnectRegister()`
  - `resolveConnectionInputs()`
  - links / route / local NEL 命中判断

### 6.2 新增快速恢复分支

- 在 connect 主流程里，当确认以下 4 个条件都命中：
  - `cache hit`
  - `fast path hit`
  - `route hit`
  - `local NEL hit`
- 则进入 `reuse-last-good-fast-reconnect` 分支。

该分支执行顺序如下：

1. 检查 `core-config.last-good.yaml` 是否存在
2. 检查当前 `Core controller` 是否健康
3. 将 `core-config.last-good.yaml` 复制到当前 `configPath`
4. 触发一次 `ReloadCore()`
5. 切到 `DATA_PLANE_CONNECTING`
6. 调用 `waitForCoreDataPlaneReady()`
7. ready 后先切 `CONNECTED`
8. 连接成功后继续监听后台消息驱动更新

### 6.3 后台消息驱动更新

- 连接成功后，不做额外的后台对账线程。
- 后台继续复用现有 `message pump / runtime update` 模型。
- 规则改为：
  - 收到新的 `ACC / links / route / local NEL / policy / dnsOverride` 内容时
    - 先更新 cache
    - 再异步触发一次静默 apply
  - 如果收到的内容与现有 cache 一致
    - 不更新 cache 内容
    - 只刷新对应缓存项的 `ttl / lastSeenAt`
    - 不触发额外 reload

这意味着：

- connect 主路径负责“先连上”
- 后台消息路径负责“有新内容再静默更新”

## 7. 需要怎么改

### 7.1 保住 last-good 只代表 full config

目标：

- `core-config.last-good.yaml` 只保存最近一次成功的 full config
- `idle config` 不允许覆盖它

具体改法：

- 调整 [applyCoreConfigWithRollback](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5015-L5071)
- 增加一个参数或分支，区分：
  - `applyKind=full`
  - `applyKind=idle`
- 只有 `applyKind=full` 且 apply 成功时，才写 `core-config.last-good.yaml`
- `applyIdleCoreConfig()` 调用时必须显式传 `idle`

### 7.2 为 connect 主流程增加四信号分流

目标：

- 在 connect 主流程里，正式把“四信号命中”变成一个分流条件

建议新增：

- `shouldReuseLastGoodForReconnect(...)`

输入至少包括：

- `links cache hit`
- `fast path hit`
- `route hit`
- `local NEL hit`

返回：

- `reuse=true/false`
- `reason`

接入点建议放在 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2930-L3042) 中，位于：

- 连接输入已确定
- 但尚未进入 `renderCoreConfigYAMLFromPayload()`

之前。

### 7.3 增加“复用老配置恢复”函数

建议新增：

- `reuseLastGoodConfigAndWaitReady()`

职责：

1. 检查 `core-config.last-good.yaml`
2. 复制到当前 `configPath`
3. 调用 `ReloadCore()`
4. `setConnectState("DATA_PLANE_CONNECTING")`
5. `waitForCoreDataPlaneReady()`
6. 成功后置 `CONNECTED`

失败时：

- 直接回退到现有完整主路径

### 7.4 调整后台 runtime update 触发逻辑

建议新增：

- `shouldTriggerAsyncApplyAfterCacheUpdate(...)`

职责：

1. 判断当前收到的内容是否真的改变了 cache 实体内容
2. 如果内容有变化：
   - 先写 cache
   - 再触发一次后台静默 apply
3. 如果只是 `ttl / lastSeenAt` 变化：
   - 只刷新 ttl
   - 不触发 apply

### 7.5 比较方式

首版建议最简单、最稳：

- 直接以“缓存内容是否发生变化”作为是否触发异步 apply 的判据

- 不引入新的后台对账线程
- 不引入新的 manifest 或 compare 文件

## 8. connect 新流程伪代码

```go
func (s *supervisor) connectOrchestrate() error {
    // 前半段保持现状：register / resolve inputs / route / local NEL

    decision := s.shouldReuseLastGoodForReconnect(...)
    if decision.Reuse {
        if err := s.reuseLastGoodConfigAndWaitReady(); err == nil {
            return nil
        }
        hostWarnf("fast reconnect fallback to full apply: %v", err)
    }

    // 回退当前完整流程
    cfg, err := s.renderCoreConfigYAMLFromPayload(...)
    if err != nil {
        return err
    }
    return s.applyRenderedCoreConfigAndMarkConnected(cfg, payload, nelRaw)
}
```

## 9. 风险与边界

### 9.1 方案收益

- 不碰 `TUN` 常驻和 Windows 系统流量接管深层逻辑。
- 对命中热缓存的二连，优先把连接恢复起来，减少主路径阻塞时间。
- 配置未变化时，避免无意义的二次 apply/reload。
- 风险低于 `TUN` 常驻或 traffic capture suspend/resume。

### 9.2 方案边界

- 由于当前 `disconnect` 仍会把 `Core` 切到 idle config，本方案仍需要一次：
  - `last-good full config -> configPath -> ReloadCore()`
- 所以它不是“完全无 apply 成本”的方案。
- 它的核心收益在于：
  - connect 主流程先恢复可用态
  - 后台只有收到新内容时才静默更新

### 9.3 主要风险

- `last-good` 被 idle config 污染
  - 需要在代码层彻底修正
- 后台消息高频刷新但内容未变
  - 需要确保 ttl-only 更新不会反复触发 apply
- 四信号误判
  - 需要明确日志和回退策略

### 9.4 回退策略

- 只要 `reuseLastGoodConfigAndWaitReady()` 任一步失败：
  - `last-good` 缺失
  - `ReloadCore()` 失败
  - `waitForCoreDataPlaneReady()` 超时
- 立即回退到现有完整主流程：
  - render 最新 full config
  - validate
  - apply
  - wait ready

## 10. 日志建议

- `fast reconnect candidate cacheHit=%t fastPath=%t routeHit=%t localNELHit=%t`
- `fast reconnect decision reuse=%t reason=%s`
- `fast reconnect reusing last-good config path=%s`
- `fast reconnect ready confirmed by core`
- `fast reconnect fallback to full apply err=%v`
- `runtime cache updated contentChanged=%t ttlOnly=%t source=%s`
- `async apply scheduled source=%s reason=cache_content_changed`
- `async apply skipped source=%s reason=ttl_only`

## 11. 验证方案

### 11.1 命中场景

- 二连且同时满足：
  - `cache hit`
  - `fast path hit`
  - `route hit`
  - `local NEL hit`

预期：

- connect 主路径先走 `reuseLastGoodConfigAndWaitReady()`
- 不先执行最新 full config render/apply
- `CONNECTED` 明显早于旧流程
- 后台在没有新内容时，只刷新 ttl，不再触发热更新

### 11.2 新内容场景

- 二连先走老配置恢复成功
- 之后后台收到新的 policy / route / ACC 输入

预期：

- 先更新 cache
- 正确触发一次后台静默热更新
- 最终数据面进入新配置

### 11.3 ttl-only 场景

- 二连先走老配置恢复成功
- 后台收到同内容、仅刷新 ttl 的消息

预期：

- 只更新 ttl / lastSeenAt
- 不触发额外 reload

### 11.4 回退场景

- `last-good` 文件不存在
- `ReloadCore()` 失败
- `waitForCoreDataPlaneReady()` 超时

预期：

- connect 自动回到现有完整主路径
- 不影响连接成功率

## 12. 实施顺序

### P1：修复 last-good 语义

- idle apply 不再覆盖 `core-config.last-good.yaml`

### P2：加四信号分流和 fast reconnect

- connect 主路径命中 4 个信号时，先复用老配置恢复

### P3：调整后台消息驱动 apply 规则

- 内容变化时更新 cache 并静默热更新
- ttl-only 时不触发热更新

## 13. 一句话总结

- 当二连已经命中 `cache hit + fast path hit + route hit + local NEL hit` 时，可以默认认为目标 full config 高概率未变；Windows connect 主路径先复用已有 `core-config.last-good.yaml` 恢复数据面，之后继续沿用现有消息驱动模型，只有后台真正收到新的配置内容时才先更新 cache，再默默做一次异步热更新；如果没有新内容，就只刷新 ttl 而不触发额外 apply，从而在不引入更高系统风险的前提下减少二连里的重复 apply/reload。
