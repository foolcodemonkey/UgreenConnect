# Windows 内存优先连接快照改造方案

## 1. 背景

- 当前连接主流程已经具备三层来源：
  - 内存热缓存
  - `runtime cache`
  - 远端拉取
- 但实际运行时，连接仍然频繁回退到远端，导致：
  - 重连没有明显吃到本地热状态收益
  - `fetchConnectionPayload()`、route resolve、NEL 收敛仍重复发生
  - 用户体感更像“半冷启动”
- 这次方案的目标不是推翻现有控制面/数据面分离架构，而是把缓存复用逻辑从“临时拼装 + 严格秒级 freshness”改成“统一连接快照 + enough-to-connect 命中”。

## 2. 问题判断

### 2.1 当前不是没有缓存

- `supervisor` 内已经保存了：
  - `lastLinksPayload`
  - `lastAccPayload`
  - `lastNELRaw`
  - `registeredSerial / localSN / cloudSN`
  - 相关代码见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L234-L289)。
- `routeResolver` 内已经保存了：
  - `snNELCache`
  - `lastGoodRoutes`
  - `selectedAccSN`
  - `accConfig`
  - 相关代码见 [route_resolver.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L95-L124)。
- 所以当前问题不是“没有缓存”，而是“缓存虽然存在，但散落在两边，没有形成一份可直接复用的连接材料包”。

### 2.2 当前为什么总 miss

- 内存热缓存的 freshness 窗口只有 `2s`，定义见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L57-L58)。
- `freshWarmupLinksPayload()` 当前要求：
  - `serial` 一致
  - `links` 存在且很新
  - `acc` 很新
  - `warmupAt` 很新
  - `pendingReason` 为空
  - route resolver 当场 ready
  - 相关逻辑见 [freshWarmupLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2223-L2273)。
- 这意味着当前命中规则更像“所有条件都要完美”，而不是“关键材料够了就先跑起来”。
- 大白话就是：
  - 不是锅里没饭
  - 而是验收标准太严格
  - 稍微不够热、不够齐，就整锅倒掉重新做

### 2.3 现有 `runtime cache` 不是主问题

- 当前 `runtime cache` 的 `links` TTL 已经有 `30s`，见 [runtime_cache.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/runtime_cache.go#L12-L12)。
- 本地读取逻辑也已经存在，见 [loadConnectionInputsFromLocal](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/runtime_cache.go#L330-L348)。
- 所以本次优化不建议删除 `runtime cache`。
- 正确方向是：
  - `内存缓存做主`
  - `runtime cache 做兜底`
  - 远端拉取作为最后回退

## 3. 目标

### 3.1 总体目标

- 把连接缓存收敛成一份统一的内存连接快照。
- 让 `manual click` 优先消费这份快照，而不是连接时再去各处分散取值。
- 把当前 `2s 强一致命中` 改成 `30s enough-to-connect 命中`。
- 把 route last-good、local NEL、selected ACC 提升为正式快路径输入。

### 3.2 一句话方案

- `内存连接快照优先`
- `runtime cache 只做兜底`
- `远端拉取最后回退`

## 4. 目标模型

### 4.1 新增统一连接快照

建议在 `supervisor` 中新增统一内存结构，例如：

```go
type connectionSnapshot struct {
    Identity struct {
        RegisteredSerial string
        LocalSN          string
        CloudSN          string
        Fingerprint      string
        UpdatedAt        time.Time
    }

    Links struct {
        Payload     map[string]any
        Source      string
        Fingerprint string
        UpdatedAt   time.Time
    }

    ACC struct {
        Payload       map[string]any
        SelectedSN    string
        SelectedAt    time.Time
        UpdatedAt     time.Time
    }

    Route struct {
        PrimarySN   string
        PrimaryNEL  string
        Route40     uint64
        Source      string
        UpdatedAt   time.Time
    }

    LocalNEL struct {
        Value     string
        UpdatedAt time.Time
    }

    Warmup struct {
        UpdatedAt     time.Time
        PendingReason string
        Hint          string
    }
}
```

这份结构不是为了替代现有所有字段，而是为了把当前分散在 `supervisor` 与 `routeResolver` 的关键连接输入收敛成一份统一视图。

### 4.2 快照必须包含的最小连接材料

连接快路径至少要能直接拿到：

- `identity/serial`
- `links`
- `local NEL`
- `primary route`
- `selected ACC`

其中：

- `identity` 来自 `registeredSerial / localSN / cloudSN`
- `links` 来自 `lastLinksPayload`
- `local NEL` 来自 `lastNELRaw`
- `primary route` 来自 `lastGoodRoutes`
- `selected ACC` 来自 `selectedAccSN`

## 5. 命中规则

### 5.1 从 full-fresh 改成 enough-to-connect

当前命中逻辑的问题是把“是否足够连接”与“是否每项都刚刚更新”绑在了一起。

新的命中规则建议拆成三层。

### 5.2 第一层：身份一致

必须满足：

- `registeredSerial` 一致
- `localSN / cloudSN` 未发生用户态变化
- `selectedAccSN` 没有与当前身份冲突

如果身份不一致，直接失效。

### 5.3 第二层：关键输入齐全

只要以下条件满足，就允许走内存快路径：

- `links` 有效
- `local NEL` 有值
- `primary route` 可得
- `identity` 已就绪

这里的 `primary route` 优先使用 `lastGoodRoute`，而不是要求连接时现场再次同步证明 route ready。

### 5.4 第三层：分层 TTL

建议 TTL 不再共用一个秒级窗口，而是按字段区分：

- `links TTL = 30s`
- `acc TTL = 30s`
- `local NEL TTL = 30s`
- `last-good route TTL = 5min`
- `SN -> NEL TTL = 5min`

说明：

- `links/acc/local NEL` 属于短时热数据，适合 `30s`
- `last-good route`、`SN -> NEL` 属于收敛结果，不适合用 `2s`

### 5.5 `pendingReason` 不再作为 hard miss

当前只要 `lastWarmupPendingReason` 非空，就会导致内存热缓存 miss。

本方案建议改成：

- `pendingReason` 只用于日志说明
- 如果关键连接材料已经齐全，允许继续走内存快路径
- 只有在关键字段缺失时，才把它作为辅助 miss 原因

## 6. 快照更新机制

### 6.1 平时维护，不在 connect 时现拼

快照应当在数据变化时持续刷新，而不是连接时临时聚合。

推荐触发点：

- `setLastLinksPayload()` 后更新快照
- `setLastAccPayload()` 后更新快照
- `resolveAndRegisterLocalNEL()` 成功后更新快照
- `rememberLastGoodRoute()` 成功后更新快照
- `applyRegisteredCtrlIdentity()` 成功后更新快照
- `selectedAccSN` 变化后更新快照

### 6.2 route 视图收敛

建议在 `routeResolver` 中新增一个“当前 primary route 快照导出”接口，供 `supervisor` 聚合为统一连接快照。

导出的最小内容为：

- `PrimarySN`
- `PrimaryNEL`
- `Route40`
- `Source`
- `UpdatedAt`

## 7. 连接流程改造

### 7.1 目标顺序

将连接流程显式改造为：

1. `ensureConnectionRuntimeReady()`
2. `fetchUgreenConnectRegister()`
3. `applyRegisteredCtrlIdentity()`
4. 读取统一内存连接快照
5. 先判断 `memory snapshot hit`
6. miss 后再尝试 `runtime cache`
7. 仍不足时才回退远端

### 7.2 命中后的行为

如果统一内存快照命中：

- 直接复用快照中的 `links`
- 直接复用快照中的 `local NEL`
- 直接复用快照中的 `primary route`
- 进入后续 `resolve/render/apply`
- 不再重新执行“为了证明 route ready 而再次等待”的慢路径

### 7.3 未命中的行为

如果统一内存快照未命中：

- 再尝试 `runtime cache`
- 只有本地兜底也不够时，才执行：
  - `fetchConnectionPayload()`
  - NEL 远端查询
  - route 再次收敛

## 8. 代码改动建议

### 8.1 `supervisor` 新增统一快照字段

位置：

- [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L202-L289)

建议：

- 新增 `connectionSnapshot`
- 新增 `refreshConnectionSnapshotLocked()` 或同等方法

### 8.2 `freshWarmupLinksPayload()` 退化为兼容辅助

位置：

- [freshWarmupLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2223-L2273)

建议：

- 不再作为“整条连接是否命中”的唯一入口
- 新增统一判定方法，例如：
  - `evaluateConnectionSnapshot()`
  - `canUseMemoryConnectionSnapshot()`

### 8.3 `connectOrchestrate()` 改成先判统一快照

位置：

- [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2545-L2855)

建议：

- 在 `applyRegisteredCtrlIdentity()` 成功后，优先判断统一内存快照
- 命中则直接进入快路径
- 只有 miss 才回退到 `runtime cache` 和远端

### 8.4 `routeResolver` 导出 primary route 快照

位置：

- [TryResolvePrimaryACCRemoteRoute](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L351-L384)

建议：

- 保留现有 last-good route 优先机制
- 增加一个只读导出接口，用于让 `supervisor` 获取当前 primary route 的 last-good 结果

### 8.5 参数调整

建议调整：

- `connectionWarmupCacheFreshWindow: 2s -> 30s`
- `pendingReason: hard miss -> soft signal`

## 9. runtime cache 的新角色

### 9.1 不删除，但降级为兜底

- `runtime cache` 不再是连接时的主要命中来源
- 它的职责变成：
  - Host 重启后的恢复兜底
  - 崩溃恢复兜底
  - 登录恢复兜底

### 9.2 推荐读取策略

- 默认优先内存快照
- 仅在内存快照缺关键材料时，再尝试 `runtime cache`
- 不建议为了连接而每次强依赖一次同步读盘

## 10. 日志与验证

### 10.1 新增统一决策日志

建议新增一类日志，例如：

- `connection-snapshot-decision`

至少包含：

- `serial`
- `identityMatch`
- `linksReady`
- `localNELReady`
- `routeReady`
- `selectedAccMatch`
- `decision`
- `missReason`
- `linksAge`
- `accAge`
- `localNELAge`
- `routeAge`

### 10.2 关键指标

重点跟踪：

- `memory snapshot hit ratio`
- `runtime cache fallback ratio`
- `remote fetch ratio`
- 第 2 次连接耗时 `P50 / P90 / P99`
- `fetchConnectionPayload()` 调用次数
- `QueryNEL()` 调用次数

## 11. 分阶段实施建议

### P0：止血

- 将 `connectionWarmupCacheFreshWindow` 从 `2s` 提升到 `30s`
- 将 `pendingReason` 从 hard miss 改成日志信号
- 连接时优先信 `lastGoodRoute`

### P1：统一内存连接快照

- 新增 `connectionSnapshot`
- 在 `links/acc/nel/route/identity` 更新时同步刷新
- 新增统一命中判定

### P2：连接主流程改造

- `manual click` 默认先判统一内存快照
- miss 后再查 `runtime cache`
- 再 miss 才走远端

### P3：补齐观测

- 增加命中决策日志
- 增加命中率和 miss reason 指标

## 12. 最终建议

- 这次优化不建议继续停留在“把 `2s` 调大”这种参数层面。
- 真正能从根上解决问题的，是把当前分散在 `supervisor` 与 `routeResolver` 的连接输入统一收敛成一份内存连接快照。
- 一旦形成统一快照，连接命中逻辑就可以从“所有字段都得秒级完美”转成“身份一致且关键材料齐全即可连接”。
- 这会让第 2 次及后续连接真正进入 `memory-first` 模式，而不是每次都重新去证明自己已经有的数据。
