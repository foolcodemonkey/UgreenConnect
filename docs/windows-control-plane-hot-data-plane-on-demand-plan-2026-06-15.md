# Windows 控制面常开、数据面按需启停优化方案

## 1. 背景

- 当前 Windows 端已经明确采用 `Host 常驻服务 + Core 受 Host 管理` 的三进程模型，相关规范见 [windows-service-runtime-lifecycle-spec.md](file:///D:/workspace/20260522/UgreenConnect/src/docs/windows-service-runtime-lifecycle-spec.md#L21-L39)。
- 现行规范对外语义是：
  - `disconnect` 后 `Host` 保持运行
  - `disconnect` 后停止 `Core`
  - `logout` 后停止 `Core` 并清理用户态会话
- 这套语义本身没有问题，问题出在实现层面当前把 `disconnect` 做得过重，除了关闭数据面，还会清掉过多控制面热状态，导致下一次 `connect` 接近一次“半冷启动”。
- 最近日志分析已经确认，第二次及后续连接的主要耗时并不在 Core 配置应用本身，而集中在：
  - Core 启动和 controller ready 等待
  - MQTT identity / device query / SN -> NEL 收敛
  - route resolver 再次等待 `ACC export SN` 和 `NEL`
  - 缓存已存在但未被充分复用

## 2. 目标

### 2.1 总体目标

- 在不改变用户可见按钮语义的前提下，缩短第 2 次及之后的连接耗时。
- 保持“断开后无业务流量、无活跃数据面”的语义不变。
- 让连接过程尽量从“重新冷启动连接编排”变成“恢复数据面”。

### 2.2 一句话方案

- `控制面常开`
- `数据面按需打开/关闭`

更具体地说：

- `disconnect` 时关闭 `GLX session / linkManager / dataPlane / TUN 生效态`
- 但尽量保留 `Host session / MQTT gateway / messagePump / route resolver / warm cache / MQTT identity`

### 2.3 非目标

- 本方案第一阶段不要求立即把 `Core` 变成长期常驻。
- 本方案第一阶段不推翻现有 `disconnect -> StopCore()` 的产品规则。
- 本方案不重写整套连接状态机，只做运行时热状态保留和主流程瘦身。

## 3. 现状问题

## 3.1 断开链路过重

- 当前 `disconnectOrchestrate()` 会依次：
  - 关闭 `linkManager`
  - 关闭 `dataPlane`
  - 停止 `messagePump`
  - 请求关闭 Core 内的 GLX session
  - `StopCore()`
  - `resetConnectionRuntimeState()`
- 代码入口见 [disconnectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2914-L2952)。

这意味着一次“断开连接”实际上做了两类事情：

- 正确且必要的事情：关闭数据面
- 代价过高的事情：把下次连接需要的控制面热状态也一起打掉

## 3.2 重连前置准备重复过多

- 当前 `connectOrchestrate()` 会先执行 [ensureConnectionRuntimeReady](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L4565-L4605)，必要时重新 `StartCore()`。
- 然后还会重新做：
  - `fetchUgreenConnectRegister()`
  - `ensureMQTTGatewayRunning()`
  - `syncMQTTGatewayIdentity()`
  - Links payload 获取
  - route ready 检查
  - `resolveAndRegisterLocalNEL()`
  - `QueryDevices / QueryNEL` 驱动的路由收敛
- 代码主线见 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2545-L2860)。

其中有一部分是连接时必需动作，但另一部分其实属于“控制面预热”和“运行时收敛”，完全可以在已登录但未连接期间持续保热。

## 3.3 messagePump 当前与连接态绑定过紧

- 当前 `syncMessagePumpWithSessionAndConn()` 只有在 `CONNECTED`、`CONNECTED_CONTROL`、`NC_LINK_CONNECTING` 等连接相关状态下才保持 message pump 运行。
- 一旦 `disconnect`，message pump 会被停掉，代码见 [syncMessagePumpWithSessionAndConn](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1882-L1897)。

带来的问题是：

- 断开后无法继续通过消息把 `ACC`、`vnetip`、route 相关运行时信息提前补齐
- 已登录但未连接期间无法维持控制面热状态
- 下一次点击连接时，route resolver 仍可能重新进入 pending

## 3.4 resetConnectionRuntimeState() 清理范围过大

- 当前 [resetConnectionRuntimeState](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L4608-L4663) 会重置：
  - `lastLinksPayload`
  - `lastAccPayload`
  - `lastNELRaw`
  - `registeredSerial`
  - `registeredDevice`
  - `localSN`
  - `cloudSN`
  - deferred finalize 相关状态
  - warmup 调度状态
- 这会直接降低后续连接命中新鲜热缓存的概率。

## 3.5 当前日志收敛结论

基于本次运行日志的进一步收敛分析，当前问题判断需要补充以下结论，详细证据见
[past-chat-6a2f5ce25b9f6d53d6c2f0b4.md:L273-L306](file:///C:/Users/27786/AppData/Roaming/Trae/workspaceStorage/34d1fc5174a00fd0952f7a2e0cb0a75f/past-chats/past-chat-6a2f5ce25b9f6d53d6c2f0b4.md#L273-L306)。

### 结论

- 当前会话里只能确认 `3 次`明确的用户主动连接，不是 `4 次`。
- 第 4 个 `CONNECTED` 波峰并不是新的点击连接，而是连接后被 `IP_GROUP` 消息触发的一次重新 `apply`。
- 3 次主动连接的 Host 侧耗时约为 `1.39s / 1.31s / 1.17s`。
- 这说明当前瓶颈已经不是“首连路由慢”，而是“断开后 Core 被停掉，重连时重新拉起”的固定成本占主导。
- 第 3 次连接还存在一段隐藏尾延迟：Host 在 `1.17s` 就报 `CONNECTED`，但底层 `GLX session ready` 约晚了 `1.40s`，用户体感上的“真正可用”会更晚。

### 耗时判断

- `首次连接 1.39s` 的最大头是 `render/apply core config`，不是注册、拉 links 或查路由慢。
- `第 2 次 1.31s` 的最大头变成 `StartCore + controller ready`，这是当前最稳定的固定耗时。
- `第 3 次 1.17s` 在 Host 侧看起来更快，但底层 `GLX ACK/session ready` 仍有额外尾巴，所以不能把 Host 侧 `CONNECTED` 直接当成数据面 ready。
- 所谓“第 4 次连接”不应计入用户主动连接次数，它本质上是策略消息驱动的一次重新下发配置。

### 根因排序

- `根因 1`：`disconnect` 后 `Core` 被停掉，导致每次 reconnect 都要重新走 `StartCore -> wait controller -> rebuild runtime`，这是当前最主要的固定耗时来源。
- `根因 2`：`links cache` 虽然存在，但较容易被判定为 stale，连接时仍会重新走 `fetchConnectionPayload()`，缓存复用不充分。
- `根因 3`：连接状态机报 `CONNECTED` 偏早，Host 已显示成功，但 Core 侧 `GLX` 还没完全 ready，造成“看起来连上了但还要再等一下”的体感。
- `不是当前主因`：本次日志里并不是 `route pending / no_export_sn_from_acc` 卡住，路由相关步骤大多已经命中缓存或较快收敛。

### 最终判断

- 当前问题已经从“首连等待控制面数据下发”切换成“断开后只保住了 MQTT，没保住 Core 和足够多的热状态，所以重连仍接近半冷启动”。
- 更准确地说，当前状态是“控制面部分保热，数据面每次重建，缓存也没有充分命中”。
- 因此优先优化方向不应继续聚焦注册或路由接口，而应优先解决以下 3 件事：
  - `disconnect` 后减少对控制面热状态的清理
  - 提高 `links/route/NEL` 热缓存命中率
  - 修正 `CONNECTED` 判定，让它更接近 `GLX session ready`

### 一句话

- 当前会话里真正的主动连接只有 `3 次`，耗时约 `1.39s / 1.31s / 1.17s`；最大根因不是路由首次下发，而是 `Core 重启固定成本 + 缓存复用不足 + Host 提前报 CONNECTED`。

## 4. 设计原则

### 4.1 对外语义不变

- `disconnect` 仍然表示“断开业务数据面”
- `logout` 仍然表示“结束用户会话并停掉数据面”
- UI 层面不需要新增复杂按钮语义

### 4.2 控制面与数据面解耦

- `控制面` 负责维持登录态、配置态、路由态、订阅态、缓存态
- `数据面` 负责真实流量承载、GLX 链路、TUN 生效和流量转发

### 4.3 先做低风险，再做高收益增强

- 第一阶段优先保留控制面热状态，不改 `Core` 生命周期规范
- 第二阶段再评估是否引入 `warm core / idle core`

## 5. 目标模型

### 5.1 控制面组成

建议长期保热的控制面包含：

- `Host` 服务进程
- 已登录 `session`
- `mqttGateway`
- `messagePump`
- `routeResolver`
- `runtimeCache`
- 最近的 `links/acc/nel` 相关热数据
- `MQTT identity / 设备订阅关系`

### 5.2 数据面组成

建议按需启停的数据面包含：

- Core 内 GLX session
- `glxLinkManager`
- `glxDataPlane`
- TUN / 路由表生效态
- 与当前连接强绑定的 active tunnel

### 5.3 目标运行方式

#### 已登录未连接

- 控制面保持活跃
- 持续接收必要消息、推进 warmup、更新 route cache
- 不建立业务数据面
- 不让系统流量切入 TUN

#### 点击连接

- 优先复用已热的控制面状态
- 仅补齐必要的最小缺口
- 建立 GLX 数据面
- 生成并应用最终 Core 配置

#### 点击断开

- 关闭 GLX 数据面
- 释放 linkManager / dataPlane / active tunnel
- 保留控制面在线
- 按阶段决定是否停 Core

## 6. 分阶段方案

## 6.1 第一阶段：Host 控制面常开，Core 仍可停

这是推荐优先落地的版本。

### 目标

- 不改变 `disconnect -> StopCore()` 规则
- 仅调整控制面热状态保留策略

### 具体做法

#### A. messagePump 与登录态绑定，而不是与连接态绑定

- 修改 [syncMessagePumpWithSessionAndConn](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1882-L1897) 的判定方式：
  - 只要 `session` 有效，就允许 message pump 保持运行
  - 仅在 `logout` 或 Host 停止时真正停止 message pump

预期收益：

- 断开后仍能继续接收 `ACC`、`vnetip` 等运行时更新
- route ready 依赖更容易在用户点击连接前完成收敛

#### B. disconnect 时不要清空所有热缓存

- 将 [resetConnectionRuntimeState](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L4608-L4663) 拆分为两层：
  - `resetDataPlaneRuntimeState()`
  - `resetControlPlaneHotStateOnLogout()`
- `disconnect` 只调用前者
- `logout` 调用后者

`disconnect` 后建议保留：

- `lastLinksPayload`
- `lastAccPayload`
- `lastNELRaw`
- `selectedAcc`
- `lastGoodRoutes`
- `snNELCache`
- `registeredSerial / cloudSN / localSN`
- warmup 调度器状态

`logout` 后再清掉这些热状态，避免串用户会话。

#### C. 让 warmup 在已登录未连接期间持续有效

- 保留现有 `session-ready`、`mqtt-identity-ready` 触发点，见 [windows-first-connection-warmup-enhancement-plan.md](file:///D:/workspace/20260522/UgreenConnect/src/docs/windows-first-connection-warmup-enhancement-plan.md#L23-L42)。
- 补充“断开后可继续轻量 warmup”的能力：
  - 允许更新 `lastLinksPayload`
  - 允许继续推进 `TryResolvePrimaryACCRemoteRoute()`
  - 允许后台补齐 `ACC export SN` 和 `SN -> NEL`
- 明确禁止：
  - 断开态自动 apply 最终数据面配置
  - 断开态自动拉起 GLX 数据面

#### D. connect 时优先命中新鲜热缓存

- 当前主流程已经有 `freshWarmupLinksPayload()` 和 runtime cache fast-path，见 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2641-L2696)。
- 第一阶段要做的是把命中率拉高，而不是重写主流程：
  - 保留断开后的热数据
  - 避免被 `resetConnectionRuntimeState()` 提前清掉
  - 让连接时优先判定 `identity 是否变化`、`cache 是否足够新`

#### E. 减少重复的 MQTT identity 同步

- 当前每次连接都会执行 [syncMQTTGatewayIdentity](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3922-L3957)。
- 可以增加一个轻量判定：
  - 若 `session` 未变
  - `ctrl serial / cloudSN / topic` 未变
  - `mqttGateway` 当前健康
- 则跳过重复 identity sync，或只做轻量健康确认。

### 第一阶段预期收益

- 第 2 次及后续连接减少控制面等待
- 降低 `route pending` 和重复 `QueryDevices / QueryNEL` 的概率
- 不触碰 Core 常驻的产品争议点
- 风险主要落在缓存保鲜和 session 隔离，整体可控

## 6.2 第二阶段：Host 控制面常开，Core 进入 warm/idle 模式

这是在第一阶段验证有效后可评估的增强版。

### 目标

- `disconnect` 后不再真正 `StopCore()`
- 改为让 Core 进入 `idle no-TUN` 状态

### 具体做法

- 在 [disconnectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2914-L2952) 中：
  - 继续关闭 `linkManager`
  - 继续关闭 `dataPlane`
  - 继续关闭 Core 内 GLX session
  - 不再调用 `StopCore()`
  - 改为 apply 一份 `idle core config`
- Core 保留 controller 能力和进程存活，但不接管流量。

### 第二阶段的好处

- 消除 `StartCore + waitForCoreControllerReady` 这段固定开销
- 第 2 次及后续连接更接近“数据面恢复”

### 第二阶段的新增风险

- 断开后资源占用上升
- Core 长期空转的健康恢复策略更复杂
- 升级、卸载、异常退出场景要重新验证
- 与现有规范“disconnect 后停止 Core”存在文档口径差异

因此第二阶段不建议在第一阶段之前直接推进。

## 7. 目标时序

## 7.1 当前时序

### disconnect

1. 关闭 linkManager
2. 关闭 dataPlane
3. 停止 messagePump
4. 关闭 Core 内 GLX session
5. 停止 Core
6. 清掉大量连接运行态

### 下一次 connect

1. 启 Core
2. 等 controller ready
3. 重新做 register / identity / links
4. 再次尝试 route resolve
5. 再次做 `QueryDevices / QueryNEL`
6. handshake
7. render/apply

## 7.2 第一阶段目标时序

### disconnect

1. 关闭 linkManager
2. 关闭 dataPlane
3. 关闭 Core 内 GLX session
4. 保持 messagePump
5. 保留控制面热状态
6. 视现有规范决定是否停 Core

### 已登录未连接期间

1. messagePump 持续收消息
2. routeResolver 持续接收热更新
3. warm cache 继续保鲜
4. 只允许控制面收敛，不允许数据面生效

### 下一次 connect

1. 复用热缓存和 route 状态
2. 如需则轻量补齐 identity
3. 如需则启动 Core
4. 直接进入 handshake / render / apply

## 7.3 第二阶段目标时序

### disconnect

1. 关闭 GLX 数据面
2. apply idle no-TUN config
3. Core 保持存活
4. 控制面继续热运行

### 下一次 connect

1. 不需要重新 StartCore
2. 直接复用 controller、cache、route 状态
3. 建链并 apply 最终配置

## 8. 代码改动建议

## 8.1 第一阶段关键改点

### 1. `syncMessagePumpWithSessionAndConn()`

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1882-L1897)

建议：

- 改为以 `hasSession` 为主判据
- 可保留一个“后台热态允许列表”以便后续灰度

### 2. `disconnectOrchestrate()`

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2914-L2952)

建议：

- 将 `stopMessagePump()` 从 disconnect 主线移出
- 将“重置运行态”拆分为“仅数据面重置”和“控制面重置”

### 3. `resetConnectionRuntimeState()`

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L4608-L4663)

建议：

- 拆成：
  - `resetDataPlaneRuntimeState()`
  - `resetControlPlaneHotState()`
- 前者在 `disconnect` 用
- 后者在 `logout`、用户切换、session 失效时用

### 4. `syncMQTTGatewayIdentity()`

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3922-L3957)

建议：

- 增加 identity fingerprint
- 当 `SN / topic / topicType / exitTopic` 均未变化时跳过重复同步

### 5. `connectOrchestrate()`

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2545-L2860)

建议：

- 在进入 `FETCHING_LINKS` 前，先检查可复用热态：
  - 最近 `links` 是否够新
  - 最近 `acc` 是否够新
  - route resolver 是否已 ready
  - identity 是否未变
- 只有在这些条件不满足时，再回退到重路径

## 8.2 第二阶段关键改点

### 6. `ensureConnectionRuntimeReady()`

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L4565-L4605)

建议：

- 在 Core 处于 `warm/idle` 时直接通过
- 避免每次连接都走 `StartCore()`

### 7. `StartCore()` 与 idle config

位置：

- [StartCore](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L987-L1095)
- [startHostRuntime](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L544-L547)

建议：

- 复用已有 idle config 能力
- 为 Core 增加“已启动但未接管流量”的明确状态

## 9. 状态保留矩阵

| 状态/资源 | 已登录未连接 | disconnect 后 | logout 后 |
| --- | --- | --- | --- |
| Host 服务 | 保留 | 保留 | 保留 |
| session | 保留 | 保留 | 清理 |
| mqttGateway | 保留 | 保留 | 可停止或重置 |
| messagePump | 保留 | 保留 | 停止 |
| routeResolver | 保留 | 保留 | 清理 |
| lastLinksPayload | 保留 | 保留 | 清理 |
| lastAccPayload | 保留 | 保留 | 清理 |
| lastNELRaw | 保留 | 保留 | 清理 |
| lastGoodRoutes | 保留 | 保留 | 清理 |
| snNELCache | 保留 | 保留 | 清理 |
| GLX session | 无 | 关闭 | 关闭 |
| linkManager | 无或空 | 关闭/重建 | 关闭 |
| dataPlane | 无或空 | 关闭/重建 | 关闭 |
| Core 进程 | 第一阶段可停 | 第一阶段可停 | 停止 |
| Core 进程 | 第二阶段可 warm 保留 | 第二阶段保留 | 停止 |

## 10. 风险与边界

### 10.1 第一阶段风险

- 断开后 messagePump 保持运行，可能增加少量后台控制面流量
- 若控制面热状态未正确和 session 绑定，可能出现旧用户热缓存污染新用户
- 若热缓存保鲜策略过宽，可能使用陈旧 route 数据

### 10.2 第一阶段边界

- 必须明确：断开后不能自动恢复数据面
- 必须明确：logout 后必须清理跨用户态的热状态
- 必须明确：热缓存都需要 TTL、版本或 identity 绑定

### 10.3 第二阶段风险

- Core 常驻或 warm 保留会增加运行时复杂度
- 需要重新审视文档规范和安装/卸载/升级路径
- Core 崩溃恢复和空转健康检查要补充

## 11. 验证方案

### 11.1 日志埋点建议

建议新增以下日志分段：

- disconnect 后是否保留 messagePump
- connect 时是否命中热缓存 fast-path
- connect 时是否跳过 MQTT identity sync
- route ready 的来源：
  - `last-good-route-cache`
  - `mqtt-cache`
  - `mqtt-api`
  - `ctrl-fallback`
- 重连时是否重新 `StartCore`

### 11.2 功能验证

- 已登录后不连接，等待 1 分钟，确认控制面仍能更新缓存
- disconnect 后不退出 UI，等待消息推送，确认 route cache 可继续刷新
- disconnect 后立即 reconnect，确认平均耗时下降
- logout 后重新登录不同用户，确认不会复用旧用户 route/NEL 热状态

### 11.3 指标验证

重点跟踪：

- 第 2 次连接耗时 P50 / P90 / P99
- `CONNECT -> CONNECTED` 总时长
- `route pending` 命中率
- `QueryDevices` 调用次数
- `QueryNEL` 调用次数
- `StartCore` 调用次数

## 12. 推荐实施顺序

### P0：只加日志和指标

- 不改语义
- 先确认当前重连到底重复了哪些控制面动作

### P1：保留控制面热状态

- messagePump 改为按 session 保活
- disconnect 不再清空控制面热缓存
- connect 优先使用热缓存 fast-path
- 增加 MQTT identity 去重

这是最推荐优先落地的版本。

### P2：引入 warm core

- disconnect 后 Core 不退出，仅回到 idle
- connect 直接复用 controller

这一阶段建议放在 P1 稳定后灰度评估。

## 13. 最终建议

- 现阶段最值当的不是立刻把 `Core` 做成长期常驻，而是先把 `messagePump / warm cache / route resolver / MQTT identity` 做成“登录后持续热状态，断开后不清空”。
- 这样做可以在不改变外部语义的情况下，把大部分重复的控制面等待前移到点击连接之前。
- 一旦第一阶段验证收益稳定，再决定是否进入第二阶段，把 `Core` 也从“断开即退出”升级为“断开即 idle”。
- 从收益、风险和实施成本排序，这是一条更稳、更符合现有架构的演进路径。
