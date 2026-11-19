# Windows 首次连接前预热增强方案

## 1. 背景

当前 Windows 首次连接慢的主因已经比较明确：

- 首次连接开始时，控制面虽然已经基本就绪
- 但 `primary ACC remote route` 仍可能处于 `route pending`
- 其中最常见、最关键的 pending 原因是：
  - `no_export_sn_from_acc`
  - `empty_nels_for_primary_acc_sn`

从现有实现和运行现象看：

- 第 2、3 次连接往往明显快于第 1 次
- 这说明当前预热已经有价值
- 但首次连接窗口里，预热与真实连接仍然存在竞争关系

本文定义一版最小增强方案，目标是在不大改连接主流程的前提下，尽量把首次连接前的收敛机会前移，并减少首次连接落入 `CONNECTED_CONTROL / ROUTE_TABLE_PENDING` 的概率。

## 2. 当前现状

### 2.1 现有 warmup 触发点

当前 `UgreenConnectHost` 已有两处连接输入预热触发点：

- `session-ready`
- `mqtt-identity-ready`

当前预热主流程已经具备以下动作：

1. `fetchConnectionPayload()`
2. 提取并应用 ACC
3. `syncMQTTGatewayIdentity()`
4. `triggerMQTTQueryDevices()`
5. `TryResolvePrimaryACCRemoteRoute()`

也就是说，当前实现并不是没有预热，而是：

- 首次预热已经开始做“拉 payload + 推进 ACC + 推进 MQTT + 尝试 resolve route”
- 但 pending 时只是记录日志，并不会自动补跑

### 2.2 首次连接慢的真实表现

首次连接慢，并不完全等同于“网络请求慢”。

更准确地说，慢点出现在：

- 用户点击连接时
- `Links` 已经拿到
- 本机 NEL 也可能已经拿到
- 但 `ACC export SN` 还未补齐，或 `SN -> NEL` 还未完全收敛
- 导致路由就绪检查失败，进入 `CONNECTED_CONTROL / ROUTE_TABLE_PENDING`

这样会带来两个结果：

- 连接主流程无法一次直达最终数据面
- 后续还要等待消息推送、MQTT 收敛或延迟补齐

## 3. 根因分析

### 3.1 首次连接窗口里，预热与真实连接存在竞争

当前 warmup 虽然会在登录后较早触发，但首次点击连接通常仍可能发生在 warmup 尚未完全收敛之前。

问题不在于 warmup 是否存在，而在于：

- warmup 只有单轮
- 单轮未收敛时不会自动追加第二次机会

这使得首次连接非常依赖“第一次预热是否刚好赶上”。

### 3.2 `no_export_sn_from_acc` 是首次连接的核心瓶颈

当 pending 原因是 `no_export_sn_from_acc` 时，说明：

- 当前 ACC 配置里还拿不到 primary export SN
- 这不是单纯做一次 `QueryDevices` 就能解决的问题
- 必须至少重新拉一轮 payload / ACC，才有机会补齐 export SN

因此，这类问题不能只靠更积极的 MQTT 查询解决。

### 3.3 `empty_nels_for_primary_acc_sn` 是第二类瓶颈

当 pending 原因是 `empty_nels_for_primary_acc_sn` 时，说明：

- primary export SN 已经有了
- 但 MQTT 或其上游尚未给出对应 NEL

这一类问题更适合通过：

- 再做一次 `QueryDevices`
- 再做一次 `QueryNEL`
- 再尝试 route resolve

去提升首次命中率。

### 3.4 当前 warmup 缺的是“自动二次收敛”

现有流程已经做了第一轮预热。

真正缺失的是：

- pending reason 的记录
- pending 后的自动再调度
- 针对不同 pending reason 的差异化补跑策略

因此，本方案的重点不是大改主流程，而是补足“预热失败后的第二次收敛机会”。

## 4. 设计目标

本方案的目标是：

1. 提高首次连接前 `primary ACC remote route` 的 ready 概率
2. 减少首次连接进入 `CONNECTED_CONTROL / ROUTE_TABLE_PENDING` 的次数
3. 尽量不改动现有 connect 主流程的大结构
4. 尽量复用已有的 warmup、ACC apply、MQTT query、route resolve 能力
5. 对上游服务增加有限且可控的额外压力

非目标：

- 不追求彻底消除连接阶段对 `fetchConnectionPayload()` 的依赖
- 不引入复杂的新状态机
- 不为首次连接优化引入大规模并发请求放大

## 5. 方案概述

建议从小到大分三层落地。

### 5.1 第一层：登录后做两段式 warmup

保留当前首轮 warmup：

- `session-ready` 立刻触发
- `mqtt-identity-ready` 继续触发

在此基础上增加第二段补跑：

- 如果首轮 warmup 命中特定 pending reason
- 自动在 `800ms ~ 1500ms` 后补跑一轮
- 不等待用户点击连接

这相当于把“首次连接前的第二次收敛机会”主动前移。

### 5.2 第二层：pending 命中后记录原因并自动再调度

当前 warmup 在 route pending 时只是记录日志。

建议增加一组轻量状态：

- `lastWarmupPendingReason`
- `lastWarmupPendingAt`
- `lastWarmupPendingAttempts`

如果 pending reason 命中下列场景，则自动再触发一次 warmup：

- `no_export_sn_from_acc`
- `empty_nels_for_primary_acc_sn`

其中：

- `no_export_sn_from_acc` 更偏向“重新拉 payload / ACC”
- `empty_nels_for_primary_acc_sn` 更偏向“再推进一次 MQTT 收敛”

### 5.3 第三层：连接开始时走 fresh warm cache fast-path

当前连接主流程仍会再次执行：

- `fetchConnectionPayload()`
- 后续依赖 `lastLinksPayload`、`lastAccPayload`、`lastNELRaw`

这部分不建议直接删除，而建议增加“新鲜缓存判定”：

- 如果 `lastLinksPayloadAt` 很新
- 如果 `lastAccPayloadAt` 很新
- 如果当前 session / serial 未变化
- 如果 warmup 刚刚完成，且 route 相关依赖已足够新鲜

则连接开始时优先复用 warmup 已拿到的内容，走 fast-path。

注意：

- 这里复用的是最近的 `Links payload`、`ACC payload` 和 resolver 内部缓存
- 当前实现里并没有一个独立完整的“remote route cache object”可直接命中
- 因此 fast-path 只能做“尽量少重拉、优先复用”，不能假设 route 已以对象形式永久缓存

## 6. 推荐的最小落地版本

建议先做 P1 版本，只包含最有收益的部分：

1. 增加 delayed warmup 调度能力
2. 记录 pending reason
3. 对 `no_export_sn_from_acc` 自动补跑完整 warmup
4. 对 `empty_nels_for_primary_acc_sn` 自动补跑轻量或完整 warmup

先不急着做：

- 大范围改 connect 主流程
- 完整替换连接阶段的 payload 拉取逻辑
- 复杂的多级 cache 命中体系

这样能在改动最小的情况下，把首次连接最明显的缺口补上。

## 7. 详细设计

### 7.1 新增调度入口

建议在 `main.go` 增加一个新的统一调度函数：

`scheduleConnectionInputsWarmup(reason string, delay time.Duration)`

职责：

- 允许立即触发
- 允许延迟触发
- 对重复调度做去重
- 避免同时并发跑多轮 warmup
- 允许已有 warmup 运行时只合并为一次补跑

建议语义：

- `delay <= 0` 时立即进入现有 `triggerConnectionInputsWarmup()`
- `delay > 0` 时设置定时器，时间到后再触发

### 7.2 新增 warmup 调度状态

建议在 `supervisor` 中新增如下状态字段：

- `scheduledWarmupTimer`
- `scheduledWarmupReason`
- `scheduledWarmupAt`
- `lastWarmupPendingReason`
- `lastWarmupPendingAt`
- `lastWarmupPendingAttempts`

最小要求：

- 能知道当前是否已有待执行 delayed warmup
- 能知道上一次 pending 的具体原因
- 能限制同类 pending 的自动补跑次数

### 7.3 `primeConnectionInputs()` 的增强

当前 `primeConnectionInputs()` 的主体逻辑可以保留。

建议只在 route pending 分支增加自动补跑判断：

1. 记录 pending reason
2. 判断是否属于允许自动补跑的类型
3. 判断是否超过本次 session 的最大补跑次数
4. 若允许，则调度一次 delayed warmup
5. 当前轮仍正常返回，不阻塞主线程

建议的差异化策略：

- `no_export_sn_from_acc`
  - 延迟 `800ms ~ 1200ms`
  - 再跑一次完整 warmup
- `empty_nels_for_primary_acc_sn`
  - 延迟 `500ms ~ 1000ms`
  - 至少再跑一次 `QueryDevices + TryResolve`
  - 为了简单起见，首版也可以直接复用完整 warmup

### 7.4 自动补跑次数控制

必须加护栏，避免对上游造成请求放大。

建议规则：

- 同一 session 内，同类 pending reason 最多自动补跑 `1 ~ 2` 次
- 如果用户已经进入 connect 主流程，则不再无限继续预热补跑
- 如果 session 失效、serial 改变或 disconnect，则清空相关 warmup 调度状态

推荐首版阈值：

- `no_export_sn_from_acc`: 最多 2 次
- `empty_nels_for_primary_acc_sn`: 最多 1 次

### 7.5 fast-path 的 freshness 判定

连接开始时不建议盲目完全跳过 `fetchConnectionPayload()`。

更稳妥的方式是增加 freshness gate，例如：

- `time.Since(lastLinksPayloadAt) < 2s`
- `time.Since(lastAccPayloadAt) < 2s`
- 当前 `registeredSerial` 与 warmup 期间一致
- 当前 session 未变化
- 最近一次 warmup 未以错误结束

满足条件时可以：

- 优先使用 `lastLinksPayload`
- 优先使用 `lastAccPayload`
- 优先复用 `routeResolver` 里的 SN/NEL 缓存

不满足条件时仍走当前主流程。

## 8. 为什么这一版会有效

### 8.1 它准确命中了首次连接最缺的能力

当前不是没有预热，而是缺少：

- pending 后自动再来一轮

只要把第二次收敛机会前移，就有机会在用户点击连接前补齐：

- ACC export SN
- clients map
- remote route

### 8.2 它与现有实现天然契合

当前代码已经具备：

- 连接输入 warmup
- ACC apply
- MQTT identity 同步
- QueryDevices
- route resolve

所以该方案不需要新造核心能力，只需要把已有能力串得更完整。

### 8.3 它对现有连接主流程侵入较小

本方案不要求重构：

- connect 状态机
- Core 渲染链路
- message pull 主流程

主要增量都集中在：

- warmup 调度
- pending 原因记忆
- fresh cache 判定

## 9. 风险与边界

### 9.1 请求放大风险

如果不做去重和次数控制，可能导致：

- `fetchConnectionPayload()` 被频繁重复调用
- `QueryDevices` 放大
- MQTT 侧额外抖动

因此必须保证：

- 同时只允许一轮 warmup 真正运行
- delayed warmup 支持合并
- 自动补跑有上限

### 9.2 stale cache 风险

如果 fast-path 判定过宽，可能出现：

- 连接更快
- 但复用了已经过时的 Links / ACC

因此 fast-path 必须建立在“非常新鲜”的条件上，只能作为保守优化，而不能默认替代主流程。

### 9.3 无法解决所有上游传播慢场景

如果服务端侧：

- ACC export SN 本身就要很久才出现
- MQTT 设备状态传播超过 2~3 秒

那么本方案仍然只能部分改善，而不是彻底消除首连慢。

因此应把它定义为：

- 高收益增量优化
- 而不是绝对兜底方案

## 10. 收益预估

在当前问题画像下，这个方案的主要收益集中在首次连接。

保守估计：

- 首次连接减少 `1.5s ~ 3.0s`

较理想情况：

- 首次连接可从约 `5.7s` 压到 `2.5s ~ 3.5s`

收益上限取决于：

- ACC export SN 到达速度
- MQTT 远端响应速度
- 首次 warmup 与用户点击连接之间的时间差

## 11. 建议实施顺序

### P1

- 增加 `scheduleConnectionInputsWarmup(reason, delay)`
- 增加 pending reason 记录
- 命中 `no_export_sn_from_acc` 时自动 delayed rerun
- 命中 `empty_nels_for_primary_acc_sn` 时自动 delayed rerun

### P2

- 为不同 pending reason 做轻量 / 完整 warmup 区分
- 增加 session 代际或 serial 维度的更严格去重

### P3

- 增加 connect 阶段的 fresh warm cache fast-path
- 进一步减少首次连接阶段的重复拉取

## 12. 验证方法

### 12.1 日志验证

需要在日志中明确区分：

- `connection warmup start`
- `connection warmup route pending`
- `connection warmup rescheduled`
- `connection warmup rerun start`
- `connection warmup route ready`

重点观察：

- 首轮 warmup 命中 pending 后，是否真的自动补跑
- 补跑是否发生在用户点击连接前
- 用户点击连接时 route 是否已 ready

### 12.2 指标验证

建议补充以下观测项：

- `first_connect_duration_ms`
- `warmup_pending_reason`
- `warmup_rerun_count`
- `route_ready_before_connect`
- `connect_fell_back_to_connected_control`

### 12.3 体验验证

重点比较：

1. 登录后立即点击连接
2. 登录后等待 1 秒点击连接
3. 登录后等待 2 秒点击连接

观察首次连接是否明显更少落入：

- `CONNECTED_CONTROL`
- `ROUTE_TABLE_PENDING`

## 13. 最终结论

“继续增强首次连接前预热”是当前首次连接优化的主战场。

它之所以值得优先做，不是因为现有系统没有预热，而是因为：

- 现有预热已经做了第一轮
- 但还缺少 pending 后的自动二次收敛

对当前工程来说，最值得先落地的不是大改连接流程，而是：

1. 给 warmup 增加 delayed rerun 能力
2. 给 pending 增加 reason-aware 自动补跑
3. 再逐步增加 connect 阶段的 fresh cache fast-path

这是当前成本最低、收益最直接、与现有实现最契合的一版首次连接优化方案。
