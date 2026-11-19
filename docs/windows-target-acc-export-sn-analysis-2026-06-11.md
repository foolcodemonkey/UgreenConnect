# Windows 目标 ACC 导出 SN 获取链路分析

## 1. 问题背景

- 首次连接的主卡点表现为 `route pending: no_export_sn_from_acc`。
- 这说明连接流程卡在“目标 ACC 的导出 SN 还不可解析”这一阶段，而不是卡在路由计算本身。
- 相关判断入口在 [TryResolvePrimaryACCRemoteRoute](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L351-L385)。

## 2. 结论摘要

- 当前 `primary ACC remote route` 的目标导出 SN，主路径是从 ACC 配置 `groups[].exportList` 中取出来的，不是从 `EDGE_VNET_IP` 单独直接推导出来的。
- 更准确地说，优先级由 [getPreferredExportSN](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1690-L1705) 决定：
  - 如果用户曾选择过某个 ACC，先用 `selectedSN`
  - 否则回退到 [primaryExportSNFromACC](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L969-L984)，即从 `ACC groups` 里找默认组或首个有 `exportList` 的组，取其中第一个非空 SN
- 因此在“没有用户已选 ACC”的首次连接场景里，`no_export_sn_from_acc` 本质上就是 `accConfig.Groups[].ExportList` 里还拿不到可用 SN。
- `EDGE_VNET_IP` 即使先到了，也不一定能解除这个 pending，因为 [TryResolvePrimaryACCRemoteRoute](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L351-L385) 这条路径并不会直接用 `vnetConfig.ExportEdge` 来决定 primary export SN。

## 3. 当前导出 SN 是如何获取的

### 3.1 直接调用链

- `primary ACC remote route` 的解析入口是 [TryResolvePrimaryACCRemoteRoute](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L351-L385)。
- 该函数的步骤非常固定：
  1. 读取内存中的 `r.accConfig`
  2. 调用 [getPreferredExportSN](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1690-L1705)
  3. 如果拿不到 SN，直接返回 `route pending: no_export_sn_from_acc`
  4. 只有拿到 SN 后，才继续 `resolveNELBySN()`，再由 NEL 计算 route label

这说明 `no_export_sn_from_acc` 发生时，系统尚未进入 `SN -> NEL -> route40` 这段逻辑。

### 3.2 `getPreferredExportSN()` 的选择顺序

- 第一优先级：用户选择的 ACC
  - [getPreferredExportSN](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1690-L1705) 会先读取 `selectedSN`
  - 然后通过 [buildACCDeviceCatalog](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1596-L1673) 校验该 SN 是否仍存在于目录中
  - 如果存在，则直接返回该 `selectedSN`，来源标记为 `user-selected`
- 第二优先级：ACC 默认出口
  - 如果没有用户选择，或选择的 SN 不在目录里，则调用 [primaryExportSNFromACC](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L969-L984)
  - 其规则是：
    - 先找 `Default=true` 的组
    - 取该组 `ExportList` 里的第一个非空 SN
    - 若没有默认组，再扫描所有组，取第一个有 `ExportList` 的组的第一个 SN

### 3.3 一个容易忽略的例外

- `selectedSN` 路径并不完全依赖 `accConfig.Groups`。
- 因为 [buildACCDeviceCatalog](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1596-L1673) 先用 `vnetConfig.ExportEdge` 建目录，再把 ACC group 信息叠加上去。
- 这意味着：
  - 如果用户之前已经选中过某个 ACC
  - 且当前 `vnetConfig.ExportEdge` 里还能看到这个 SN
  - 那么即使 `accConfig.Groups` 尚未准备好，`getPreferredExportSN()` 仍可能通过 `selectedSN` 提前拿到导出 SN
- 但这不是首次连接的主流情况，因为首次连接通常没有现成的用户选择状态。

## 4. `accConfig` 当前从哪里来

当前 route resolver 能否拿到导出 SN，核心不在算法，而在 `accConfig` 是否已经被填充。

### 4.1 启动时从本地 runtime cache / 磁盘回读

- route resolver 初始化时会调用 [newRouteResolver](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L204-L239)。
- 初始化过程中会执行 [loadEdgeAccConfigFromDisk](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1438-L1456)。
- 该函数先尝试从 runtime cache 读取；若没有，再读取 `edge-acc-config.json`，读取函数见 [readEdgeAccFromDisk](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1407-L1436)。
- 读到之后，会统一走 [applyEdgeAccUpdate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L731-L825) 写回内存 `r.accConfig`。

这是一条“冷启动恢复”路径。如果本地缓存里已有有效 `groups/exportList`，连接时可以直接命中；否则还是要等后续运行时数据。

### 4.2 warmup 期间从 `/ctrl/v1/edgeNode/acceleration` 提取

- 预热流程 [primeConnectionInputs](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2142-L2259) 会调用 [fetchConnectionPayload](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3402-L3429)。
- 拿到 payload 后：
  - 用 [extractVNetIPUpdateAdvanced](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L702-L733) 提取 `vnetip`
  - 用 [extractAccConfigAdvanced](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L666-L699) 提取 `ACC config`
- 如果 payload 中带有 ACC 配置，warmup 会立刻调用 [applyEdgeAccUpdate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L731-L825) 写入 resolver，见 [primeConnectionInputs](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2215-L2222)。

这说明 warmup 实际上是“把 export SN 所需输入前移准备”的关键路径。

### 4.3 运行中通过消息推送或消息拉取写入

- 消息入口在 [message_pump](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L120-L160)。
- 当消息体中能识别出 ACC JSON 时，会进入 [trySaveAccJSONFromMessage](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L479-L521)。
- 这里会：
  - 用 [extractAccConfigAdvanced](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L666-L699) 解析 ACC payload
  - 调 [applyEdgeAccUpdate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L731-L825) 写入 `r.accConfig`
  - 再做 [accMessagePullPostProcess](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L535-L620) 去刷新 MQTT 设备缓存并主动解析出口 SN 的 NEL

这条路径的意义是：当连接已经进入 `CONNECTED_CONTROL / ROUTE_TABLE_PENDING` 后，后续到达的 ACC runtime update 仍然有机会把 route ready 补齐。

### 4.4 手动连接主流程本身并不会顺手应用 ACC

- 手动连接时，[connectOrchestrate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2728-L2797) 会优先取 `links payload`，miss 时调用 [fetchConnectionPayload](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3402-L3429)。
- 但这条主流程里，取回 payload 后只会：
  - 设置 `lastLinksPayload`
  - 驱动 local NEL 解析
  - 继续做连接状态推进
- 它并没有像 warmup 那样，在同一处额外调用 `extractAccConfigAdvanced(payload)` 并将结果应用到 route resolver。

这意味着一个重要现象：

- 即使手动连接时已经调用了 `/ctrl/v1/edgeNode/acceleration`
- 这份返回里的 ACC 配置也不一定会立即变成 resolver 可见的 `r.accConfig`
- 首连是否及时具备 export SN，更依赖于：
  - 之前 warmup 是否已完成这一步
  - 或连接过程中后续消息更新是否到达并触发 `applyEdgeAccUpdate()`

## 5. 为什么 `EDGE_VNET_IP` 到了仍可能卡在 `no_export_sn_from_acc`

### 5.1 `TryResolvePrimaryACCRemoteRoute()` 不直接用 `vnetConfig` 选 primary export SN

- 该路径只调用 [getPreferredExportSN](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1690-L1705)。
- `getPreferredExportSN()` 直接使用的是：
  - `selectedSN`
  - `primaryExportSNFromACC(cfg)`
- 其中默认分支读的是 `accConfig.Groups[].ExportList`，不是 `vnetConfig.ExportEdge[].Serial`。

所以，单独更新 `vnetConfig` 并不会自动让默认 primary export SN 变得可用。

### 5.2 `EDGE_VNET_IP` 更新只会更新 `vnetConfig`

- `EDGE_VNET_IP` 消息由 [handleEdgeVNetIPMessage](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L406-L425) 处理。
- 其核心动作是调用 [applyEdgeVNetIPUpdate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L718-L729)。
- 该函数只会更新：
  - `r.vnetConfig`
  - `ipSNCache`
  - 以及相关持久化文件

它不会把 `ExportEdge[].Serial` 直接回填为 `r.accConfig.Groups[].ExportList`。

### 5.3 ACC 与 vnet 的补齐逻辑只在“同一份 ACC payload 内嵌 vnetIp”时发生

- [applyEdgeAccUpdate](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L741-L770) 确实有一段“借助 vnet 数据补齐空 `ExportList`”的逻辑。
- 但这段逻辑的前提是：
  - 当前正在处理的是一份 ACC payload
  - 且这份 ACC payload 自身带了 `req.VnetIP`
- 它使用的是 `req.VnetIP.ExportEdge`，不是 resolver 里之前已经保存好的 `r.vnetConfig`。

因此如果时序是：

1. 先收到 `EDGE_VNET_IP`
2. 还没有收到可用的 ACC payload

那么单靠第 1 步通常仍无法解除 `no_export_sn_from_acc`。

### 5.4 `selectedSN` 是少数可以借 vnet 提前解锁的例外

- 如果用户已经选中过某个 ACC，且这个 SN 仍出现在 `vnetConfig.ExportEdge` 里，那么 [getPreferredExportSN](file:///d:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1690-L1705) 可以通过 `selectedSN -> buildACCDeviceCatalog()` 这一支提前返回 SN。
- 但首次连接通常没有这份先验条件，因此实际体验上仍主要受 `ACC payload` 到达时机支配。

## 6. 当前首连真正等的是什么

从代码语义上看，首次连接的等待顺序大致是：

1. 先等 `accConfig` 里出现可用导出 SN
2. 再等该 SN 能解析出 NEL
3. 最后才根据 NEL 计算 route label

对应到 pending reason：

- `no_export_sn_from_acc`
  - 说明第 1 步还没过
  - 问题在“没有导出 SN 输入”
- `empty_nels_for_primary_acc_sn`
  - 说明第 1 步已经过了
  - 问题在“有了 SN，但还没有 NEL”

因此你看到的首连慢，确实首先是在等“目标 ACC 的导出 SN 变得可解析”，而不是慢在路由计算本身。

## 7. 对 fallback 方向的判断

### 7.1 现状下可以考虑的 fallback

如果要缩短 `no_export_sn_from_acc` 的等待时间，最直接的方向不是优化 route 计算，而是给 `getPreferredExportSN()` 增加更早可用的候选来源，例如：

- 当 `vnetConfig.ExportEdge` 唯一指向一个 SN 时，将该 SN 作为临时 preferred export
- 当 links 或其他运行时信息已能唯一收敛到一个 ACC SN 时，允许把它当作临时 preferred export
- 在处理 ACC payload 时，如果 `groups` 已到但 `exportList` 为空，允许合并当前已保存的 `r.vnetConfig` 进行一次补齐，而不是只依赖 `req.VnetIP`

### 7.2 fallback 的边界与风险

- 如果 `vnetConfig.ExportEdge` 对应多个 SN，则不能轻易选主出口，否则可能把 route 算到错误 ACC。
- 如果 ACC 配置表达的是“业务上的主出口选择”，而 vnet 只是“设备目录/地址映射”，则用 vnet 直接替代 ACC 会有语义漂移风险。
- 因此更稳妥的落地方向通常是：
  - 只在“唯一可判定”的情况下启用 fallback
  - 并将其标记为临时来源，待正式 ACC payload 到达后再纠正

## 8. 最终判断

- 当前代码里，“目标 ACC 的导出 SN”主路径来自 `ACC groups.exportList`，不是来自 `EDGE_VNET_IP` 的直接反推。
- 首连卡在 `no_export_sn_from_acc` 时，本质是在等 `accConfig` 收敛出可用 SN。
- warmup 和后续 runtime update 才是这份输入真正进入 resolver 的关键时机。
- 手动连接主流程虽然也会取 `/ctrl/v1/edgeNode/acceleration`，但并不会顺手把其中的 ACC 部分应用进 resolver，这进一步放大了首连对 warmup / message update 时序的依赖。
- 因而要优化首连，优先级最高的方向应是“让 export SN 更早可用”，而不是继续优化 `NEL -> routeLabel` 这一段已经在后面的逻辑。
