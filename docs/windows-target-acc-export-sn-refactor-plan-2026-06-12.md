# Windows 首连 Export SN 流程小重构方案

## 1. 目标与范围

- 本文只做“小收敛、小裁剪”，目标是减少重复 apply 逻辑和无效触发，不重做整个连接架构。
- 本次关注的问题已经明确：首连主卡点在 `no_export_sn_from_acc`，即 export SN 尚不可判定，而不是卡在 `NEL -> routeLabel`。
- 结论依据详见分析文档 [windows-target-acc-export-sn-analysis-2026-06-11.md](file:///d:/workspace/20260522/UgreenConnect/src/docs/windows-target-acc-export-sn-analysis-2026-06-11.md)。

## 2. 结论先行

### 2.1 可以直接合并

- warmup 与 connect 主线的 acceleration payload apply 逻辑可以直接收口到 [applyAccelerationPayloadRuntimeData](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3404-L3448)。
- `tryApplyDataPlaneAfterACCPush()` 与 `tryApplyDataPlaneAfterVNetIPPush()` 可以直接合并为一个统一 wrapper，最终仍落到 [tryApplyDataPlaneAfterRuntimeUpdate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5641-L5674)。

### 2.2 建议加门槛，不建议直接删除

- `EDGE_VNET_IP` 到达后立即触发 deferred data-plane apply，这条链路建议加前置门槛，而不是直接删掉，入口在 [handleEdgeVNetIPMessage](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L406-L424)。
- warmup retry 暂时保留，等前两项完成并观察日志后，再决定是否减次数或改 delay，相关逻辑在 [primeConnectionInputs](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2238-L2273)。

### 2.3 暂时不要删

- 不要删 ACC message 路径 [trySaveAccJSONFromMessage](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L479-L521)。
- 不要删 ACC message 后处理 [accMessagePullPostProcess](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L530-L620)。
- 不要删 deferred finalize 主框架 [startDeferredRouteTableFinalize](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3113-L3180)。

## 3. 当前结构问题

### 3.1 重复 apply 逻辑仍然存在

- connect 主线已经使用 [applyAccelerationPayloadRuntimeData](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3404-L3448)。
- 但 warmup 仍然保留手写的 `extractVNetIPUpdateAdvanced -> applyEdgeVNetIPUpdate -> extractAccConfigAdvanced -> applyEdgeAccUpdate` 流程，见 [primeConnectionInputs](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2142-L2222)。
- 这意味着同一份 payload 在 warmup 和 connect 中仍有两套实现点，后续容易继续漂移。

### 3.2 data-plane apply wrapper 重复

- [tryApplyDataPlaneAfterACCPush](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5615-L5626) 和 [tryApplyDataPlaneAfterVNetIPPush](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5628-L5639) 除了 `source` 不同，核心逻辑相同。
- 这类仅转发的 wrapper 保留价值很低，后续改动容易漏改一边。

### 3.3 `EDGE_VNET_IP` 触发时机偏早

- 当前 `EDGE_VNET_IP` 到达后会立即更新 `vnetConfig`，并继续触发 deferred apply，入口在 [handleEdgeVNetIPMessage](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L406-L424)。
- 在 `no_export_sn_from_acc` 阶段，如果 primary export SN 仍不可判定，这次 apply 通常只是一次无效重算。

## 4. 可直接落地的重构项

### 4.1 收口 warmup / connect 的 payload apply

现状：

- connect 主线已经统一走 [applyAccelerationPayloadRuntimeData](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3404-L3448)。
- warmup 仍然在 [primeConnectionInputs](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2142-L2222) 自己提取和 apply ACC/VNet。

改法：

- 保留 warmup 自己的 snapshot、日志和后续 `query devices` / retry / route probe。
- 删除 warmup 内部重复的 payload 提取与 apply 代码块。
- warmup 改成先落 `connect-prewarm-vnetip.json`，再直接调用统一 helper：
  - `applyAccelerationPayloadRuntimeData(payload, "connect-prewarm")`

预期收益：

- ACC/VNet 进入 resolver 只有一个实现点。
- 后续如果再改提取策略、日志或 backfill 行为，只需要维护一处。
- warmup 与 connect 处理同一 payload 的结果更容易保持一致。

### 4.2 合并 data-plane apply wrapper

现状：

- [tryApplyDataPlaneAfterACCPush](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5615-L5626)
- [tryApplyDataPlaneAfterVNetIPPush](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5628-L5639)

改法：

- 合并为一个统一入口，例如 `tryApplyDataPlaneAfterRuntimeSignal(source string)`。
- 原先两个函数删除，调用方改传 `source` 字符串即可。

预期收益：

- 减少重复代码和低价值中转层。
- 避免未来一个分支修了 bug，另一个分支漏改。

## 5. 建议加门槛的裁剪项

### 5.1 给 `EDGE_VNET_IP -> deferred apply` 增加触发条件

不建议直接删除这条链路，建议先加门槛。

建议门槛：

- `routeResolver.HasACCExportSN()` 为真；或
- 当前存在有效 `selectedSN`；或
- 当前已处于 `CONNECTED`，或上一次 route 已 ready，需要刷新数据面。

不满足门槛时：

- 仍然执行 `applyEdgeVNetIPUpdate` 更新 `vnetConfig`。
- 但跳过 deferred data-plane apply，并记录一条明确日志，例如：
  - `skip deferred apply after EDGE_VNET_IP: export sn not ready`

预期收益：

- 减少 `no_export_sn_from_acc` 期间的无效 render / apply。
- 保留连接建成后，VNet 变化仍能触发刷新这一能力。

### 5.2 warmup retry 先观察，不立刻裁掉

- warmup retry 目前仍承担“主连接开始前尽量补齐输入”的职责，逻辑见 [primeConnectionInputs](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2238-L2273)。
- 它可能会增加少量预热请求，但当前还没有证据表明它已经完全没有收益。
- 本轮建议先保留，再根据日志命中率决定是否减次数、拉长间隔或局部下线。

## 6. 暂不删除的链路与原因

### 6.1 ACC message 路径不能删

- [trySaveAccJSONFromMessage](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L479-L521) 不只是“保存一份 ACC JSON”。
- 它后面还接着 [accMessagePullPostProcess](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L530-L620)，负责：
  - 注册本机 NEL
  - 刷新 MQTT 设备缓存
  - 主动查询出口 SN 的 NEL
  - 推动数据面 apply
- 这条链路属于运行时补齐闭环，只能考虑收口前半段 apply 逻辑，不能整体删除。

### 6.2 deferred finalize 主框架不能删

- [startDeferredRouteTableFinalize](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3113-L3180) 仍是 `CONNECTED_CONTROL -> CONNECTED` 的主要承载框架。
- 当前问题不是框架本身错误，而是它被过早、过频地触发。
- 本轮应做的是收紧触发条件，而不是拆掉主框架。

## 7. 实施顺序

### P1：先做纯收敛

- warmup 改为复用 `applyAccelerationPayloadRuntimeData()`。
- 合并两个 data-plane apply wrapper。

验收点：

- warmup 与 connect 对同一 payload 的处理结果一致。
- 首连日志中 ACC/VNet apply 的入口语义统一。
- 不引入 `CONNECTED_CONTROL` 卡住回归。

### P2：再收紧无效触发

- 给 `EDGE_VNET_IP -> deferred apply` 增加门槛。
- 补日志，明确记录“因为 export SN 未就绪而跳过 apply”。

验收点：

- `no_export_sn_from_acc` 期间不再出现明显多余的 data-plane apply 尝试。
- 已连接态下 VNet 变化仍能触发刷新。

### P3：最后再决定是否继续裁 warmup retry

- 统计 warmup retry 的命中率与收益。
- 统计 `EDGE_VNET_IP` 到达时 export SN 是否已 ready，以及 `vnetConfig.ExportEdge` 的数量分布。
- 只有当日志证明收益很低时，再评估是否减次数或调整 delay。

## 8. 风险与回滚点

### 8.1 主要风险

- 如果 `EDGE_VNET_IP` 的 apply 门槛加得过严，可能影响已连接态出口变化后的自动刷新。
- 如果误删 ACC message 后处理，可能重新拉长 `CONNECTED_CONTROL -> CONNECTED` 的等待。
- 如果 warmup 收口时不小心改动了现有 snapshot、retry、probe 顺序，可能造成日志口径变化或预热行为回归。

### 8.2 回滚策略

- P1 和 P2 最好拆成独立提交，保证可以按阶段回退。
- P2 若上线后发现 connected 态刷新异常，应优先回滚门槛逻辑，而不是回滚全部收敛改动。

## 9. 验证建议

### 9.1 功能验证

- 冷启动首连：确认仍可从 `ROUTE_TABLE_PENDING` 进入 `CONNECTED`。
- 已连接态 VNet 变化：确认数据面仍会刷新。
- ACC message 补齐：确认 message 路径仍能推动 NEL 查询和 deferred finalize。

### 9.2 日志验证

- 对比改造前后 `no_export_sn_from_acc` 阶段的 deferred apply 次数。
- 对比 warmup 与 connect 对同一 acceleration payload 的 apply 结果是否一致。
- 新增门槛日志后，确认“跳过 apply”只出现在 export SN 未 ready 的场景。

## 10. 与当前 case 的对应判断

- 第一类优化，即“更早 apply acceleration payload”，对本次 case 不是主命中点，但它仍然是必要的结构收敛。
- 第二类优化，即 `ACC payload` 的 `exportList` backfill，已经在现网日志中命中过，说明它确实能削掉一段本地白等。
- 第三类优化，即在唯一出口场景下基于 `vnetConfig.ExportEdge` 做更激进 fallback，目前不应列入高优先级：
  - 本次 case 并非唯一出口
  - 多出口场景有选错 primary export 的风险
  - 当前更大的等待仍来自服务端默认出口语义到达较晚

## 11. 最终建议

- 这轮方案不追求“多加 fallback”，而是优先做“收口重复逻辑 + 减少无效触发”。
- 建议直接进入实施的项只有两类：
  - 合并 warmup / connect 的 ACC-VNet apply 逻辑
  - 合并两个 data-plane apply wrapper
- 建议加门槛但暂不删除的项：
  - `EDGE_VNET_IP` 的 deferred apply
  - warmup retry
- 明确暂时不要删的项：
  - ACC message 路径及其后处理
  - deferred finalize 主框架

按收益、风险和落地成本排序，这是一版可以直接进入开发和评审的低风险小重构方案。
