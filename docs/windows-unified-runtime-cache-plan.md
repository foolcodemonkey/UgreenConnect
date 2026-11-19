# Windows 统一缓存 JSON 实施方案

## 1. 目标

- 将当前分散的缓存类 runtime 文件统一收敛到一个文件：
  - `runtime/runtime-cache.json`
- 点击连接时统一按以下顺序取数据：
  - 内存
  - `runtime-cache.json`
  - 远端 Ctrl API / MQTT
- 远端成功后立即回写 `runtime-cache.json`，让下一次连接和 Host 重启后都能复用。
- 最终删除旧的缓存类 JSON 文件，避免再次出现“文件已经有了，但主流程没统一读取”的时序问题。

## 2. 范围边界

### 2.1 纳入统一缓存的内容

- `edge-acc-config.json`
- `vnetip-mapping.json`
- `acc-route-cache.json`
- `selected-acc-device.json`
- 新增 `links` 缓存 section

### 2.2 不纳入本次统一缓存的内容

- `auth-session.json`
- `host-runtime.json`
- `logs/*`
- `core-config.generated.yaml`
- `core-config.last-good.yaml`
- 各类调试 snapshot 文件

### 2.3 原因

- 本次目标是统一“连接缓存”，不是把 runtime 目录里所有文件都做成一个万能 JSON。
- 登录态、运行态、日志、生成产物与连接缓存不是同一职责，强行合并会放大风险和改动面。

## 3. 现状与问题

- 当前缓存读写分散在 [route_resolver.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L992-L1006) 定义的 4 个文件路径中：
  - `vnetip-mapping.json`
  - `edge-acc-config.json`
  - `selected-acc-device.json`
  - `acc-route-cache.json`
- `routeResolver` 初始化时只会在 [newRouteResolver](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L204-L224) 做一次回读。
- 连接主流程仍在 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2874)，其中 Links 仍主要依赖：
  - 内存热缓存 [freshWarmupLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2269-L2319)
  - 远端 [fetchConnectionPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3355-L3382)
- 当前没有统一的“连接前显式刷新 runtime 缓存”步骤，所以会出现：
  - 磁盘上已有部分文件
  - 但 manual click 没有统一先读本地
  - miss 后又走 Ctrl API / MQTT
  - 最终掉进 route pending 和 deferred retry

## 4. 方案结论

- 采用一个统一的 `runtime-cache.json` 承载所有连接缓存。
- 所有需要 `SN / NEL / route / links / selectedSN / ACC / vnetip` 的地方，统一改成：
  - 内存命中优先
  - 内存 miss 读 `runtime-cache.json`
  - 本地 miss 才走远端
  - 远端成功立即更新内存并回写 `runtime-cache.json`
- 旧缓存文件在迁移完成后全部删除：
  - `edge-acc-config.json`
  - `vnetip-mapping.json`
  - `acc-route-cache.json`
  - `selected-acc-device.json`
- `runtime-cache.json` 必须绑定当前登录身份：
  - 退出登录时清空
  - 新登录成功后按需重新生成
  - 服务端下发新缓存数据时实时更新

## 5. 目标文件结构

建议统一结构如下：

```json
{
  "registeredSerial": "string",
  "updatedAt": "RFC3339Nano",
  "accConfig": {
    "...": "沿用 edgeAccConfigUpdate"
  },
  "vnetip": {
    "...": "沿用 edgeVNetIPUpdate"
  },
  "selectedAcc": {
    "selectedSN": "string",
    "updatedAt": "RFC3339Nano"
  },
  "routes": {
    "sn": {
      "registeredSerial": "string",
      "sn": "string",
      "nel": "string",
      "route40": 0,
      "routeExt": 0,
      "routeLabel": 0,
      "routeSource": "string",
      "updatedAt": "RFC3339Nano"
    }
  },
  "links": {
    "registeredSerial": "string",
    "payload": {},
    "source": "ctrl-api|warmup-cache|local-cache",
    "updatedAt": "RFC3339Nano",
    "fingerprint": "string"
  }
}
```

## 6. 代码改动总览

### 6.1 新增文件

- 新增 `UgreenConnectHost/runtime_cache.go`

### 6.2 新增结构

- `runtimeCacheFile`
- `runtimeCachedLinks`
- `runtimeCacheStore`

### 6.3 新增职责

- `runtimeCacheStore` 负责：
  - 加载 `runtime-cache.json`
  - 提供内存镜像
  - 按 section 更新
  - 原子写回
  - 兼容迁移期从旧文件导入

建议接口：

```go
type runtimeCacheStore struct {
    path string
    mu   sync.RWMutex
    data runtimeCacheFile
}

func newRuntimeCacheStore(path string) *runtimeCacheStore
func (c *runtimeCacheStore) Load() error
func (c *runtimeCacheStore) Snapshot() runtimeCacheFile
func (c *runtimeCacheStore) Update(fn func(*runtimeCacheFile)) error
func (c *runtimeCacheStore) ClearRoutesForSN(sn string) error
```

## 7. 具体改哪里

### 7.1 routeResolver 初始化

- 在 [newRouteResolver](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L204-L224) 中增加 `runtimeCacheStore` 初始化。
- 初始化顺序改为：
  1. 加载 `runtime-cache.json`
  2. 从缓存文件装填 `accConfig / vnetip / routes / selectedAcc`
  3. 仅在缓存文件不存在或 section 缺失时，才兼容回读旧文件

### 7.2 routeResolver 的旧文件路径函数

- 下列函数目前定义了旧缓存文件路径，见 [route_resolver.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L992-L1006)：
  - [mappingFilePath](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L992-L994)
  - [accConfigFilePath](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L996-L998)
  - [selectedACCDeviceFilePath](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1000-L1002)
  - [accRouteCacheFilePath](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1004-L1006)
- 新增：
  - `runtimeCacheFilePath()`
- 迁移完成后，上述 4 个旧路径函数及其调用点可以删除。

### 7.3 routeResolver 的读写函数

- 以下旧函数保留函数名，但内部改为读写 `runtime-cache.json` 对应 section：
  - [loadPersistedACCRoutesFromDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1053-L1089)
  - [writePersistedACCRoutesToDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1091-L1105)
  - [writeVNetIPUpdateToDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1187-L1193)
  - [readVNetIPUpdateFromDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1195-L1204)
  - [writeEdgeAccToDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1227-L1233)
  - [readEdgeAccFromDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1235-L1244)
  - [writeSelectedACCDeviceToDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1607-L1613)
  - [loadSelectedACCDeviceFromDisk](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1615-L1637)
- 这样可以最大程度减少调用方改动面。

### 7.4 route 命中逻辑

- [TryResolvePrimaryACCRemoteRoute](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L291-L324) 保留现有判定逻辑。
- [lookupLastGoodRouteForSN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1134-L1185) 继续作为本地 route 命中入口，但数据源改成统一缓存的 `routes` section。
- `rememberLastGoodRoute()` 成功后，继续更新 `lastGoodRoutes` 内存态，同时回写 `runtime-cache.json.routes`。

### 7.5 selected ACC 读写

- [SetSelectedACCSN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1352-L1384) 和 [ResetSelectedACCSN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1386-L1396) 改为更新统一缓存里的 `selectedAcc` section。
- `ResetSelectedACCSN()` 不再删除单独文件，而是清空统一缓存中的 `selectedAcc` 字段。

### 7.6 connect 主流程

- 在 [connectOrchestrate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2584-L2874) 中新增两步：
  - `refreshRuntimeCachesFromDisk()`
  - `loadConnectionInputsFromLocal(serial string)`
- 推荐落点：
  1. `fetchUgreenConnectRegister()` 成功拿到 `serial`
  2. 立刻执行 `refreshRuntimeCachesFromDisk()`
  3. 先查 [freshWarmupLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2269-L2319)
  4. miss 后查 `runtime-cache.json.links`
  5. route ready 检查优先消费 `runtime-cache.json.routes`
  6. 本地不足再回退 [fetchConnectionPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3355-L3382) 和 MQTT `resolveNELBySN()`
  7. 远端成功后立即回写统一缓存

### 7.7 Links 持久化

- 目前 [setLastLinksPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2337-L2354) 只更新内存。
- 需要增加：
  - `saveLinksPayloadToRuntimeCache(serial, payload, source)`
- 写入时机：
  - [fetchConnectionPayload](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3355-L3382) 成功后
  - warmup 命中新鲜 Links 或 warmup 拉到新 Links 后
- 读取时机：
  - manual click 中 warm cache miss 后，优先尝试统一缓存的 `links` section

### 7.8 warmup 路径

- [scheduleConnectionInputsWarmup](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1989-L2029) 和其后续 warmup 成功路径要补一条统一缓存写回。
- 目标是：warmup 不再只是“热内存预热”，而是“热内存 + runtime-cache.json 双写”。

### 7.9 本机 NEL 路径

- [resolveAndRegisterLocalNEL](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3432-L3469) 不必改成落盘独立 section。
- 原因：本方案里真正需要持久化的是可复用连接输入，local NEL 仍按现有逻辑参与连接即可，先不扩大范围。

## 8. 推荐的新辅助函数

- `runtimeCacheFilePath() string`
- `refreshRuntimeCachesFromDisk() error`
- `loadConnectionInputsFromLocal(serial string) (payload map[string]any, source string, ok bool)`
- `saveLinksPayloadToRuntimeCache(serial string, payload map[string]any, source string) error`
- `saveACCConfigToRuntimeCache(cfg edgeAccConfigUpdate) error`
- `saveVNetIPToRuntimeCache(cfg edgeVNetIPUpdate) error`
- `saveSelectedACCToRuntimeCache(state selectedACCDeviceState) error`
- `saveRouteToRuntimeCache(state persistedACCRouteState) error`
- `clearRuntimeCacheOnLogout() error`
- `hydrateRuntimeCacheAfterLogin() error`

## 9. 连接流程改造后的顺序

```text
manual click
  -> fetchUgreenConnectRegister()
  -> refreshRuntimeCachesFromDisk()
  -> try memory warm cache
  -> try runtime-cache.json.links
  -> try runtime-cache.json.accConfig / vnetip / routes / selectedAcc
  -> if local enough:
       continue resolve/render/apply
     else:
       fetch remote missing pieces
       update memory
       write runtime-cache.json
       continue resolve/render/apply
```

## 10. 登录与退出登录生命周期

### 10.1 退出登录

- 退出登录时，`runtime-cache.json` 应视为当前账号的连接缓存，必须清空。
- 原因：
  - 其中包含 `registeredSerial`
  - 包含上一次账号下的 `selectedAcc`
  - 包含该账号对应的 `links / routes / accConfig / vnetip`
- 如果不清空，会有两个风险：
  - 下一个账号误用上一个账号的连接缓存
  - 登录后主流程先命中本地，导致串账号或串设备状态
- 实施建议：
  - 在 logout 主流程成功后调用 `clearRuntimeCacheOnLogout()`
  - 同时清空内存态：
    - `lastLinksPayload`
    - `lastAccPayload`
    - `snNELCache`
    - `lastGoodRoutes`
    - `selectedAccSN`

### 10.2 首次登录

- 首次登录成功后，不要求立刻把所有 section 一次性写满。
- 正确策略是：
  - 登录成功后允许创建空的 `runtime-cache.json`
  - 当首次连接、warmup、服务端推送拿到有效数据后，再按 section 增量写入
- 这样可以避免：
  - 登录完成时人为构造一份空但看似有效的完整缓存
  - 连接流程误把“只有壳子没有内容”的 JSON 当成命中
- 换句话说：
  - 首次登录后可以创建文件
  - 但只有拿到真实的 `links / acc / vnetip / route / selectedAcc` 时才写对应 section

### 10.3 换账号重新登录

- 如果用户退出后重新登录的是另一个账号：
  - 必须先清掉旧 `runtime-cache.json`
  - 再用新账号重新生成缓存
- 如果产品流程里存在“静默换 token / 切租户 / 切设备身份”：
  - 只要会导致 `registeredSerial` 或账号身份变化，也应按 logout + fresh login 处理

## 11. 服务端下发更新规则

- 统一原则：
  - 服务端推送一旦成功写入内存，就必须同步回写 `runtime-cache.json`
- 也就是说，这个文件不只是“点击连接后的本地结果缓存”，还应是“当前服务端最新下发状态”的本地镜像。

### 11.1 应写回缓存的更新来源

- ACC 配置更新：
  - 当前由 `applyEdgeAccUpdate()` 落内存并持久化
  - 改造后应更新 `runtime-cache.json.accConfig`
- vnetip 更新：
  - 当前由 `applyEdgeVNetIPUpdate()` 落内存并持久化
  - 改造后应更新 `runtime-cache.json.vnetip`
- selected ACC 更新：
  - UI 选择或服务端指定变更后，应更新 `runtime-cache.json.selectedAcc`
- route 更新：
  - `rememberLastGoodRoute()` 成功后，应更新 `runtime-cache.json.routes`
- links 更新：
  - Ctrl API 获取成功
  - warmup 拉到新 links
  - 未来若服务端推送 links，也应更新 `runtime-cache.json.links`

### 11.2 写回时机

- 建议规则是“谁更新内存，谁顺手更新缓存”：
  - MQTT / message pump 收到推送后
  - Ctrl API 拉取成功后
  - warmup 成功后
  - 用户切换 selected ACC 后
- 不要等到“下次连接”时再统一补写，否则会再次回到时序不稳定的问题。

### 11.3 连接中的行为

- 如果连接过程中服务端又下发了新的 ACC / vnetip / route：
  - 先更新内存
  - 再更新 `runtime-cache.json`
  - 如当前状态允许，继续沿用已有的唤醒逻辑触发 data-plane apply
- 这样可以保证：
  - 本次连接继续推进
  - 下一次连接也直接受益

## 12. 具体函数落点

### 12.1 登录成功后

- 登录入口在 [handleLogin](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/auth_api.go#L110-L137)
- token 持久化和登录成功回调在 [captureTokens](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/auth_api.go#L609-L645)
- `authGateway` 初始化及 session 回调注册在 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L578-L583)
- session 变化统一汇总入口在 [handleAuthSessionChanged](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1892-L1899)

建议改法：

- 在 `captureTokens()` 成功拿到有效 session 后，不只保存 `auth-session.json`，还应触发：
  - `hydrateRuntimeCacheAfterLogin()`
  - `handleAuthSessionChanged(true)` 的现有 warmup 调度继续保留
- 在 `hydrateRuntimeCacheAfterLogin()` 中只做两类动作：
  - 初始化空的 `runtime-cache.json` 或最小骨架
  - 清理与当前账号不匹配的旧缓存 section
- 不要在 login 成功瞬间伪造完整缓存，真实缓存仍由：
  - warmup
  - Ctrl API
  - message push
  逐步填充

### 12.2 退出登录后

- logout API 入口在 [handleLogout](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/auth_api.go#L155-L174)
- 实际清 session 在 [clearSession](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/auth_api.go#L648-L657)
- session 变化回调仍会落到 [handleAuthSessionChanged](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1892-L1899)

建议改法：

- 在 `clearSession()` 中，除删除 `auth-session.json` 外，再触发：
  - `clearRuntimeCacheOnLogout()`
- 在 `handleAuthSessionChanged(false)` 中，除当前已有的：
  - `syncMessagePumpWithSessionAndConn()`
  - `clearScheduledConnectionInputsWarmup()`
  之外，再补：
  - 清空 supervisor 内存缓存
  - 清空 routeResolver 内存缓存
- 推荐新增统一方法，例如：
  - `s.clearConnectionRuntimeCachesOnLogout()`
  - 其中内部调用 `runtimeCacheStore.Clear()` 和 routeResolver/supervisor 的内存重置

建议清空的内存态：

- `lastLinksPayload`
- `lastAccPayload`
- `lastWarmupPendingReason`
- `snNELCache`
- `lastGoodRoutes`
- `selectedAccSN`
- `accRouteStates`

### 12.3 登录态变化与 message pump

- 当前 session 变化后会走 [syncMessagePumpWithSessionAndConn](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1875-L1890)
- 这部分逻辑应保留，因为服务端推送刷新缓存依赖 message pump 在线

建议改法：

- `handleAuthSessionChanged(true)`：
  - 保留当前 `scheduleConnectionInputsWarmup("session-ready", ...)`
  - 并在 warmup 成功时同步写 `runtime-cache.json`
- `handleAuthSessionChanged(false)`：
  - 停止后台 warmup
  - 停止 message pump
  - 清空本地统一缓存与内存缓存

### 12.4 服务端推送: vnetip

- 入口在 [handleEdgeVNetIPMessage](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L406-L425)
- 当前实际落内存和持久化的实现点在 [applyEdgeVNetIPUpdate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L658-L669)

建议改法：

- 保留 `handleEdgeVNetIPMessage()` 作为消息入口
- 保留 `applyEdgeVNetIPUpdate()` 作为统一写入入口
- 将 `writeVNetIPUpdateToDisk()` 的实现改成写 `runtime-cache.json.vnetip`
- 如有必要，在 `applyEdgeVNetIPUpdate()` 内顺手更新统一缓存的 `updatedAt`

### 12.5 服务端推送: ACC

- 入口在 [trySaveAccJSONFromMessage](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/message_pump.go#L479-L522)
- 当前 ACC 内存更新和持久化入口在 [applyEdgeAccUpdate](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L671-L765)

建议改法：

- 保留 `trySaveAccJSONFromMessage()` 作为消息入口
- 保留 `applyEdgeAccUpdate()` 作为统一写入入口
- 将 `writeEdgeAccToDisk()` 的实现改成写 `runtime-cache.json.accConfig`
- `setLastAccPayload()` 继续保留内存热缓存能力
- 若 message pull 后处理拿到了可复用的 route/NEL，也应继续写回 `runtime-cache.json.routes`

### 12.6 服务端推送: route

- route 的本地持久化入口仍是 `rememberLastGoodRoute()`
- route 本地命中入口仍是 [lookupLastGoodRouteForSN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1134-L1185)

建议改法：

- `rememberLastGoodRoute()` 改为统一更新：
  - 内存 `lastGoodRoutes`
  - `runtime-cache.json.routes`
- render/apply 若明确判断 route 无效，则调用：
  - `runtimeCacheStore.ClearRoutesForSN(sn)`

### 12.7 服务端推送: selected ACC

- UI 改选中设备入口在 [SetSelectedACCSN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1352-L1384)
- 清空选中设备入口在 [ResetSelectedACCSN](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/route_resolver.go#L1386-L1396)

建议改法：

- `writeSelectedACCDeviceToDisk()` 改成更新 `runtime-cache.json.selectedAcc`
- `loadSelectedACCDeviceFromDisk()` 改成从统一缓存读取
- logout 时 `selectedAcc` section 必须一起清空

### 12.8 连接流程中的 serial 绑定

- 注册 serial 的入口在 [fetchUgreenConnectRegister](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/ctrl_plane.go#L81-L108)
- serial 应用到 supervisor 的入口在 [applyRegisteredCtrlIdentity](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L2077-L2094)

建议改法：

- `connectOrchestrate()` 在拿到新 `serial` 后继续调用 `refreshRuntimeCachesFromDisk()`
- `loadConnectionInputsFromLocal(serial)` 必须强校验：
  - `runtime-cache.json.registeredSerial`
  - `links.registeredSerial`
  - `routes[*].registeredSerial`
- serial 不一致时直接整体 miss，不允许沿用旧账号或旧设备缓存

## 13. 失效与护栏

- `registeredSerial` 不一致：
  - 整体 miss
- 账号已退出或登录身份已变化：
  - 直接清空整个 `runtime-cache.json`
- `selectedSN` 或当前 primary SN 不匹配：
  - route miss
- `links` 使用短 TTL：
  - 建议 `10s ~ 30s`
- `routes` 维持现有 freshness：
  - `5min`
- render / apply 若明确报路由失效：
  - 清理对应 `routes[sn]`
- 任何 section 解析失败：
  - 只让该 section miss，不拖垮整个进程

## 14. 删除旧文件的迁移步骤

### Phase 1: 引入统一缓存，不删旧文件

- 新增 `runtime_cache.go`
- 新增 `runtime-cache.json`
- 所有新结果双写：
  - 旧文件
  - `runtime-cache.json`

### Phase 2: 主流程改成优先读统一缓存

- `connectOrchestrate()` 改为先读统一缓存
- `routeResolver` 初始化改为先读统一缓存
- 旧文件仅作为兼容导入源

### Phase 3: 停止写旧文件

- 停止写：
  - `edge-acc-config.json`
  - `vnetip-mapping.json`
  - `acc-route-cache.json`
  - `selected-acc-device.json`
- 启动时如果发现旧文件存在，只做一次迁移导入到 `runtime-cache.json`

### Phase 4: 删除旧逻辑

- 删除旧文件路径函数
- 删除旧文件读写函数中的兼容分支
- runtime 目录最终只保留：
  - `runtime-cache.json`
  - 非缓存类文件

## 15. 风险

- 单文件成为热点，写入冲突会增加。
- 单文件损坏会同时影响 ACC / vnetip / route / links。
- 迁移期容易出现“旧文件与新文件内容不一致”。
- 若未处理好 logout 生命周期，会出现跨账号误用缓存。

### 风险控制

- 必须使用原子写：
  - 临时文件
  - `os.Rename`
- 必须做 section 级校验，坏 section 只局部降级。
- 必须保留清晰日志：
  - `runtime cache hit`
  - `runtime cache miss`
  - `runtime cache stale`
  - `runtime cache section invalid`
- 必须保留身份相关日志：
  - `runtime cache cleared on logout`
  - `runtime cache initialized after login`
  - `runtime cache updated from server push`

## 16. 验证清单

- 首次连接成功后：
  - `runtime-cache.json` 内应出现 `accConfig / vnetip / routes / links / selectedAcc`
- 退出登录后：
  - `runtime-cache.json` 应被清空或删除
  - 内存缓存不再可命中
- 重新登录后：
  - 首次连接前允许文件为空或仅有基础身份字段
  - 首次拉到有效数据后逐步写入各 section
- 第二次连接开始时：
  - 应优先命中 `runtime-cache.json`
  - miss 时日志里必须带出明确原因
- Host 重启后再次连接：
  - 应能从 `runtime-cache.json` 回填 ACC / vnetip / route / links
- 切换 `selectedSN` 后：
  - 不误用旧 route
  - 新 SN 成功解析后正确写回 `routes`
- 服务端推送新的 ACC / vnetip / route 后：
  - 内存态立即更新
  - `runtime-cache.json` 同步更新
- 删除 `runtime-cache.json` 后再连接：
  - 能正常回退远端并重新生成缓存

## 17. 最小落地版本

- 第一版建议只做以下必要改动：
  - 新增 `runtime-cache.json`
  - 引入 `runtimeCacheStore`
  - 合并 `accConfig / vnetip / routes / selectedAcc / links`
  - `connectOrchestrate()` 增加 `refreshRuntimeCachesFromDisk()` 和 `loadConnectionInputsFromLocal()`
  - 远端成功后统一回写缓存
  - logout 时清空缓存
  - 服务端推送更新时同步刷新缓存
- 这版已经能实现你要的核心目标：
  - 点击连接时先读一个 JSON
  - 这个 JSON 不够再去远端
  - 远端成功后再写回这个 JSON
  - 退出登录后不会残留上一个账号的缓存
