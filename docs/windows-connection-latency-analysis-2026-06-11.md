# Windows 连接耗时分析报告（2026-06-11）

## 1. 结论摘要

- 本次日志里，真正拖慢点击连接体验的主要不是 Core 的 YAML 解析或配置应用。
- 首次连接（本次 UI 会话内第一次可观测连接链路）里，Core 侧可量化耗时约 1.0s，纯配置处理只有 13ms，主要耗时在 Host 前置编排和 TUN/链路激活前的等待。
- 第二次连接里，Core 侧纯配置处理只有约 58ms；即使按三轮 reload 的整段 wall time 计算，也只有约 151ms。
- 第二次连接的大头明显发生在 Host 侧等待路由相关运行时数据收敛，触发了 deferred retry/backoff，整体拉长到约 18.2s。
- 换句话说，当前最该优化的是：
  - 连接前预热命中率
  - route-table pending 后的再调度策略
  - manual-click 场景下的 deferred retry/backoff

## 2. 数据来源

- UI 日志: [ui.log](file:///D:/workspace/20260522/UgreenConnect/src/output/release/windows/logs/ui.log#L1-L66)
- Core 历史日志:
  - [core-2026-06-11T14-46-55.683.log](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-11T14-46-55.683.log)
  - [core.log](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log)
- 运行期文件:
  - `C:\Program Files\UgreenConnect\app\runtime\vnetip-mapping.json`
  - `C:\Program Files\UgreenConnect\app\runtime\core-config.generated.yaml`
  - `C:\Program Files\UgreenConnect\app\runtime\edge-acc-config.json`
- 源码状态机:
  - [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2854)
  - [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3079-L3138)
  - [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3162-L3212)
- 已有设计文档:
  - [windows-first-connection-warmup-enhancement-plan.md](file:///D:/workspace/20260522/UgreenConnect/src/docs/windows-first-connection-warmup-enhancement-plan.md#L1-L220)

## 3. 重要说明

- `host.log` 目前只保留到 14:45:16 左右的 bootstrap 片段，连接期间的 Host 详细分段日志已经被覆盖，无法直接逐毫秒复原 Host 每一步。
- 因此本报告分为两类结论：
  - 直接证据: 来自 UI/Core/runtime 文件时间戳
  - 高置信推断: 根据 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2854) 状态机和 runtime 变化反推

## 4. 首次连接分析

这里把“首次连接”定义为本次 UI 会话内第一次和连接链路强相关的可观测时序。

### 4.1 时间线

1. UI 进入连接页
   - 14:46:24.130 再次导航到 ConnectionPage
   - 证据: [ui.log:L38-L40](file:///D:/workspace/20260522/UgreenConnect/src/output/release/windows/logs/ui.log#L38-L40)
2. Core 开始处理连接相关配置
   - 14:46:25.946 开始第一轮 `Start initial configuration in progress`
   - 证据: [core-2026-06-11T14-46-55.683.log:L45997-L46027](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-11T14-46-55.683.log#L45997-L46027)
3. TUN 生效
   - 14:46:26.923 `[TUN] Tun adapter listening`
   - 证据: [core-2026-06-11T14-46-55.683.log:L46025-L46027](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-11T14-46-55.683.log#L46025-L46027)
4. GLX 会话建立
   - 14:46:26.961 `[GLX] session created`
   - 14:46:26.961 `state transition ... to=1`
   - 证据: [core-2026-06-11T14-46-55.683.log:L46056-L46057](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-11T14-46-55.683.log#L46056-L46057)

### 4.2 耗时拆分

- 页面再次进入连接页 -> Core 开始处理: 约 1.816s
- Core 开始处理 -> TUN 生效: 约 0.977s
- TUN 生效 -> GLX 会话建立: 约 0.038s
- Core 可见整段 wall time: 约 1.015s
- Core 纯配置处理时间:
  - 14:46:25.946 -> 14:46:25.956 = 10ms 内
  - 14:46:26.026 -> 14:46:26.028 = 2ms 内
  - 14:46:26.491 -> 14:46:26.502 = 11ms 内
  - 14:46:26.511 -> 14:46:26.514 = 3ms 内
  - 合计约 13ms 量级

### 4.3 首次连接根因判断

- Core 不是瓶颈，配置解析和 provider 初始化都很快。
- 首次连接可见的大头主要在 Core 开始之前，以及 TUN 真正 attach 之前。
- 由于缺少同时间段 Host 日志，这一段无法精确拆到每个 API，但结合 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2854) 可高置信判断它落在以下 Host 前置阶段之一或组合：
  - `REGISTERING_DEVICE`
  - `FETCHING_LINKS`
  - 本地 NEL 异步准备
  - 路由就绪检查
- 结论: 首次连接当前更像是 Host 前置编排 + TUN 激活等待，而不是 Core apply 慢。

## 5. 第二次连接分析

第二次连接的证据非常明显，表现为一组分三段出现的 Host/route 收敛波峰。

### 5.1 时间线

1. 第 1 轮重载
   - 14:49:12.181 `Start initial configuration in progress`
   - 14:49:12.191 `Initial configuration complete`
   - 证据: [core.log:L67390-L67396](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L67390-L67396)
2. 路由运行时数据更新
   - 14:49:18.317 `vnetip-mapping.json` 更新时间
3. 第 2 轮重载
   - 14:49:21.524 `Start initial configuration in progress`
   - 14:49:21.554 第二轮结束
   - 证据: [core.log:L81019-L81099](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L81019-L81099)
4. 第 3 轮重载
   - 14:49:27.262 `Start initial configuration in progress`
   - 14:49:27.374 provider 启动完成
   - 证据: [core.log:L92594-L92791](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L92594-L92791)
5. 生成配置文件
   - 14:49:27 `core-config.generated.yaml` 更新时间
6. 路由命中/恢复业务流量
   - 14:49:29.575 `host route resolved`
   - 14:49:30.387 首批 `raw-ip UDP session created`
   - 14:49:30.907 再次 `host route resolved`
   - 证据:
     - [core.log:L95501-L95505](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L95501-L95505)
     - [core.log:L96976-L96979](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L96976-L96979)
     - [core.log:L98331-L98331](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L98331-L98331)
7. ACC 数据更新完成
   - 14:49:30.768 `edge-acc-config.json` 更新时间

### 5.2 耗时拆分

- 第二次连接可观测总时长:
  - 从 14:49:12.181 到 14:49:30.387
  - 约 18.206s
- Core 纯配置处理时间:
  - 第 1 轮约 9ms
  - 第 2 轮约 15ms
  - 第 3 轮约 34ms
  - 合计约 58ms
- 即使按三轮 reload 的整段 wall time 计算:
  - 第 1 轮约 10ms
  - 第 2 轮约 30ms
  - 第 3 轮约 112ms
  - 合计也只有约 151ms
- 因此第二次连接里，超过 99% 的时间都不在 Core apply，而在 Core 之外的等待/重试/运行时数据收敛。

### 5.3 第二次连接根因判断

- 这是典型的 `CONNECTED_CONTROL / ROUTE_TABLE_PENDING / ROUTE_TABLE_SYNCING` 型慢连接，而不是一次直达式连接。
- [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2748-L2771) 在 primary ACC remote route 未 ready 时，会切到 `CONNECTED_CONTROL` 并启动 deferred finalize。
- [startDeferredRouteTableFinalize](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3079-L3138) 明确存在 3s 起步、逐步放大的 retry/backoff。
- 本次日志里出现的三轮波峰：
  - 14:49:12
  - 14:49:21
  - 14:49:27
  与 deferred retry 的行为特征高度一致。
- 同时 runtime 文件在 14:49:18 和 14:49:30 分别更新 `vnetip-mapping.json` 和 `edge-acc-config.json`，说明连接期间路由依赖数据还在补齐。

### 5.4 第二次连接到底等在哪里

- 第二次连接真正卡住的点，不是 `fetchConnectionPayload()` 本身，也不是 Core reload，而是 [TryResolvePrimaryACCRemoteRoute](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L268-L297) 这一关迟迟过不了。
- 这一步想判定 route ready，至少要同时满足两件事：
  - ACC 里能拿到 primary export SN
  - 这个 SN 能解析出至少一个 NEL
- 只要其中任何一个条件不满足，就会返回 pending：
  - `no_export_sn_from_acc`
  - `empty_nels_for_primary_acc_sn`
- 一旦 pending，[connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2748-L2771) 就不会继续往下做数据面 apply，而是切到 `CONNECTED_CONTROL`，然后交给 [startDeferredRouteTableFinalize](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3079-L3138) 按 `3s -> 6s -> 12s` 这种节奏重试。
- 所以第二次连接里用户体感上的“在等”，本质上是在等 route ready，而不是在等 Core 干活。

### 5.5 为什么第一次成功后的缓存没有直接复用

- 先说结论：不是完全没有缓存，而是“缓存只有一部分能落盘，而且真正想走的热缓存 fast-path 目前还没接进生产主流程”。
- ACC 和 vnetip 这两类缓存其实是会落盘并在 Host 启动时回读的：
  - [newRouteResolver](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L185-L212) 初始化时会主动调用 `loadEdgeAccConfigFromDisk()` 和 `loadVNetIPMappingsFromDisk()`
  - 对应落盘文件就是 `edge-acc-config.json` 和 `vnetip-mapping.json`
- 但是 SN -> NEL 这一层缓存默认并没有完整落盘，[resolveNELBySN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L375-L395) 只把结果放进内存里的 `snNELCache`，TTL 默认 300s；如果这层缓存没命中，就还得再查 MQTT。
- 针对“第二次连接卡在 `TryResolvePrimaryACCRemoteRoute`”这个最常见场景，已补了一份最小可用的 last-good 持久化缓存：`acc-route-cache.json`，只保存上次成功的 `primary SN / NEL / Route40`，并在 Host 启动时回读预热；命中后可跳过同步等待 `SN -> NEL`。
- 更关键的是，代码里虽然已经写了 [freshWarmupLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2269-L2319) 这个“复用最近 warmup 热缓存”的入口，现在已接入 manual click 主流程：在 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2854) 中先尝试命中新鲜 warm cache，miss 再回退到 Ctrl API `fetchConnectionPayload()`。
- 这意味着第二次连接时即使第一次连接已经把一部分运行时数据写到了磁盘，主流程仍然会按 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2675-L2771) 的常规路径重新取 ctrl payload、重新做 route ready 检查；只要那一刻 `export SN + NEL` 没同时 ready，就还是会掉进 pending。
- 另外，warmup 的自动补跑在用户已经点了连接之后也会变得保守：[shouldSkipBackgroundWarmupWhileConnecting](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1913-L1915) 会让 `rerun:*` 类型的 warmup 在连接进行中被取消或跳过，所以“点连接后等 warmup 自己补齐”这条路当前也不强。

### 5.6 为什么数据到了还没有立刻恢复

- 从代码上看，ACC 更新和 vnetip 更新的“唤醒能力”并不一致。
- ACC 路径在 [trySaveAccJSONFromMessage](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L476-L519) 和 [tryApplyDataPlaneAfterACCPush](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5486-L5497) 里，拿到新数据后会主动继续推进 data-plane apply。
- `edge-vnetip` 消息路径已对齐 ACC 的唤醒策略：在 [handleEdgeVNetIPMessage](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L406-L425) 成功落盘后会触发 [tryApplyDataPlaneAfterVNetIPPush](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5499-L5510)，由其在 `CONNECTED / APPLYING_CORE_CONFIG` 时安排一次短延迟 apply，或在 `ROUTE_TABLE_PENDING` 等状态下直接尝试 [tryApplyDataPlaneAfterRuntimeUpdate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5512-L5573)。
- 这和本次日志时间线正好对得上：
  - 14:49:18 `vnetip-mapping.json` 已更新
  - 但直到 14:49:21 才出现下一轮 Core reload
- 如果在安装版运行时仍能稳定看到类似的 “`vnetip` 已更新但下一轮 apply 晚了几秒” 的空档，优先检查这份唤醒逻辑是否已部署到实际运行的 Host 二进制。
- 换句话说，慢的不是“Core 干活”，而是“Host 等依赖 + 触发续跑的时机”：缓存持久化仍不完整、热缓存 fast-path 仍未接入；`edge-vnetip` 的唤醒已补齐，但如果仍看到空档，优先排查部署与状态机触发条件。

## 6. 根因总表

### 6.1 首次连接

- 主要耗时块:
  - Host 前置编排
  - TUN attach/激活前等待
- 非主要耗时块:
  - Core YAML 解析
  - Core provider 启动
- 根因:
  - 连接点击发生时，Host 侧尚未完全完成本轮可直达的数据面准备
  - 但这一次没有明显落入长时间 route-table deferred retry，所以整体只有秒级

### 6.2 第二次连接

- 主要耗时块:
  - route-table 相关依赖未 ready 时的等待
  - vnetip / ACC / NEL / MQTT 相关运行时数据补齐
  - deferred retry/backoff
- 非主要耗时块:
  - Core reload
  - Core config validate/apply
- 根因:
  - 连接期间 primary ACC remote route 并未一次 ready
  - Host 进入 control-plane connected but data-plane pending 的模式
  - 之后依赖运行时更新再次触发数据面 apply

## 7. 对“点击连接按钮耗时”的优化建议

### P0: 先补日志埋点

- 现在最缺的是 Host 每一段真实耗时日志。
- 建议在 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2854) 中对以下步骤增加 begin/end 和耗时毫秒日志:
  - `fetchUgreenConnectRegister`
  - `syncMQTTGatewayIdentity`
  - `fetchConnectionPayload`
  - `isPrimaryACCRemoteRouteReady`
  - `resolveNELAddress`
  - `handshakeNC`
  - `renderCoreConfigYAMLFromPayload`
  - `applyRenderedCoreConfigAndMarkConnected`
- 没有这些分段日志，后续只能靠 Core 侧和文件时间反推。

### P1: 把慢点前移到点击之前

- 继续强化已有 warmup，而不是把所有准备都堆到 manual click 当下。
- 这部分已有方向，见 [windows-first-connection-warmup-enhancement-plan.md](file:///D:/workspace/20260522/UgreenConnect/src/docs/windows-first-connection-warmup-enhancement-plan.md#L130-L194)。
- 优先把以下数据在点击前准备好:
  - ACC export SN
  - primary ACC remote route
  - vnetip mapping
  - 目标 SN -> NEL

### P2: 优化 manual-click 场景下的 deferred retry

- 当前最伤体验的是 route pending 后的等待。
- 建议对 manual-click 场景单独走更激进的 retry 策略，例如:
  - 300ms
  - 800ms
  - 1500ms
  - 之后再退避
- 不建议一上来就走 3s/6s/12s 这类偏后台收敛策略。

### P3: 运行时更新到达时立刻触发 apply

- 本次第二次连接里，`vnetip-mapping.json` 和 `edge-acc-config.json` 的更新明显晚于连接开始。
- 说明连接当下缺的不是“再点一次按钮”，而是“数据一到就马上继续 apply 数据面”。
- 重点检查:
  - `edge-vnetip` 消息到达时是否稳定触发 data-plane apply
  - ACC 更新到达时是否存在漏触发或触发太晚

### P4: fresh warm cache fast-path

- 如果点击连接时:
  - `lastLinksPayload` 很新
  - `lastAccPayload` 很新
  - route 依赖刚完成 warmup
- 则 manual click 应优先复用最近 warm cache，减少再次 fetch / 再次等待。

### P5: 第二次连接专项优化

- 建议把第二次连接收敛成一套统一的 **local-first runtime resolver**：
  - 凡是需要 `SN / NEL / route / links` 的地方，都先读本地 runtime 缓存
  - 本地 miss 再走 Ctrl API / MQTT
  - 远端成功后立刻回写本地，供下一次连接直接复用
- 最小落地范围建议只做 `P1`：
  - 新增 `runtime/links-cache.json`
  - 在点击连接时显式执行一次 `refreshRuntimeCachesFromDisk()`
  - 在 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2854) 中统一走 `内存 -> 本地 runtime -> 远端 -> 回写本地` 的顺序
- 连接时的建议读取顺序：
  1. 先查内存里的 warm cache（如 [freshWarmupLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2269-L2319)）
  2. 再查本地 `links-cache.json`
  3. 再查本地 `edge-acc-config.json`、`vnetip-mapping.json`、`acc-route-cache.json`
  4. 只有本地不足以组出当前连接所需输入时，才回退到 `fetchConnectionPayload()` 和 `resolveNELBySN()`
- 已有可复用的本地基础：
  - `edge-acc-config.json` 和 `vnetip-mapping.json` 已支持落盘与回读
  - `acc-route-cache.json` 已支持 `primary SN -> NEL -> Route40` 的 last-good 命中
  - 当前最缺的是 `Links payload` 的稳定本地源，因此 `links-cache.json` 是第一优先级
- 护栏建议保持最小但必要：
  - `registeredSerial` 不一致时本地缓存失效
  - `selectedSN` 或 `primary SN` 不匹配时 route cache miss
  - `links-cache` 只保留短 TTL（建议 `10s ~ 30s`）
  - `acc-route-cache` 维持当前 `5min` freshness
  - 若 render/apply 明确指向路由失效，则主动清理对应 route cache
- 预期收益：
  - 第二次连接不再把“本地已经有的数据”重新等一遍
  - Host 重启后仍可复用 runtime 文件
  - 连接时序从“等远端先到”改为“本地先跑，远端补齐”

## 8. 最终判断

- 本次日志里，首次连接是秒级，慢点主要在 Host 前置阶段，不在 Core。
- 第二次连接才是真正的大头，约 18.2s，其中 Core 自身只占 58ms 到 151ms。
- 第二次连接的根因不是“Core 启动慢”，而是“route-table pending 后等待路由相关运行时数据收敛，并触发 deferred retry/backoff”。
- 如果目标是优化用户点击连接按钮后的体感时延，优先级应是:
  - 先补 Host 分段耗时日志
  - 再做连接前 warmup 强化
  - 最后针对 manual-click 改 deferred retry/backoff
