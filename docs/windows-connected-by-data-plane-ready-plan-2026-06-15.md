# Windows 以 Data-Plane Ready 作为 CONNECTED 判据改造方案

## 1. 结论先行

- 当前 Windows 端 `CONNECTED` 报早的根因，不是 `GLX` 建链本身异常，而是 `Host` 把“配置已下发成功”误当成了“数据面已可用”。
- 根修方向不是新增 IPC，而是复用现有 `HTTP over Named Pipe` controller 通道，让 `Core` 正式暴露 `data-plane ready` 契约，`Host` 只在收到该信号后再置 `CONNECTED`。
- 方案应优先基于现有 `Core /runtime/glx` 能力扩展，而不是平地再造一条新通道。
- 本次改造只针对 Windows 路径；Android 现有 `CONNECTED_CONTROL -> attach -> CONNECTED` 语义不在本方案内调整。

## 2. 背景与现状

### 2.1 当前问题

- Windows 连接主流程里，`Host` 在 `applyRenderedCoreConfigAndMarkConnected()` 中，只要 `applyCoreConfigWithRollback()` 返回成功，就立刻执行 `setConnectState("CONNECTED")`，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3507-L3557)。
- 这代表的真实语义只是：
  - 配置已生成
  - 配置已校验
  - 配置已写入并通知 `Core reload/start`
  - `Core` 没有立刻返回错误
- 但这并不等价于：
  - `GLX` 会话已进入 ready
  - 数据面已真正可承载流量

### 2.2 Core 侧真实 ready 信号

- 现有日志里，`GLX` 真正进入可用态的关键事件是：
  - `portRegister ACK received`
  - `state transition ... from=1 to=2`
  - `session ready`
- 这些日志对应代码位置分别在 [glx.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/adapter/outbound/glx.go#L2354-L2363) 和 [glx.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/adapter/outbound/glx.go#L2116-L2125)。
- 因此，当前语义错位可以明确表达为：
  - `Host CONNECTED = apply success`
  - `Core session ready = data-plane ready`

### 2.3 当前 Host/Core 通信通道

- Windows 下 `Host` 默认把 controller 解析成 `pipe`，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1015-L1044)。
- `Host` 启动 `Core` 时会把 named pipe 地址通过 `-ext-ctl-pipe` 传入，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1081-L1092)。
- `Core` 也原生支持 `-ext-ctl-pipe` 参数，见 [UgreenConnectCore/main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/main.go#L46-L58)。
- `Core` 在 named pipe 上实际跑的是 HTTP REST API，而不是自定义裸管道协议，见 [server.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/hub/route/server.go#L292-L320)。
- `Host` 侧 controller client 也是标准 `http.Client`，只是 `DialContext` 换成 `dialPipe()`，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L5179-L5199)。

### 2.4 现有基础能力

- `Core` 现有 router 已挂出 `/runtime` 路由，其中包含 `/runtime/glx`，见 [server.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/hub/route/server.go#L122-L129) 和 [runtime.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/hub/route/runtime.go#L41-L46)。
- `Core /runtime/glx` 当前返回 `outbound.GLXRuntimeSnapshot()` 的结果，见 [runtime.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/hub/route/runtime.go#L67-L69)。
- `GLXRuntimeSnapshot()` 已能输出 `sessionCount`、`sessions[]`、`remoteAddr`、`linkId`、收发统计等观测信息，见 [glx.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectCore/adapter/outbound/glx.go#L2686-L2725)。
- 结论：这次改造不是从零开始，已经有可复用的 controller 观测面，只缺一个稳定、明确、可供 `Host` 判定的 readiness 契约。

## 3. 问题拆解

### 3.1 当前混在一起的两件事

- `Host 成功`
  - 编排完成
  - 配置完成
  - Core 接单成功
- `Core 成功`
  - `GLX` session ready
  - 数据面真正可用

- 当前实现把前者直接映射成后者，因此 UI 和日志会出现“看起来已经连上，但真实流量还要再等一下”的体感偏差。

### 3.2 这不是简单的日志问题

- 如果 `CONNECTED` 继续沿用旧语义，那么：
  - UI 会提前报成功
  - Host API 会对调用方提供错误承诺
  - 后续耗时分析会低估真实连接完成时间
  - 和控制面保热、数据面按需恢复等优化方案会互相干扰

### 3.3 例外路径必须单独定义

- 并不是所有 Windows 连接都会创建 `GLX/NC links`。
- 当前 `connectOrchestrate()` 中，如果 `linksPayload` 为空，会直接走 ACC 控制面模式并置 `CONNECTED`，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3038-L3057)。
- 因此新规则必须区分两类连接：
  - `有 NC/GLX 数据面链路`
  - `无 NC/GLX 链路，仅控制面成功`
- 否则会把 ACC-only 场景错误卡死在等待 `GLX ready`。

## 4. 改造目标

### 4.1 总体目标

- 将 Windows 下“有数据面链路的连接”之 `CONNECTED` 唯一判据改成：
  - `Core 明确确认 data-plane ready`

### 4.2 具体目标

- `CONNECTED` 只表示真实可用，而不是“Host 已把配置下发完”。
- `Host` 继续负责对外暴露统一连接状态机，但最终成功时刻由 `Core readiness` 决定。
- 尽量复用现有实现：
  - 复用当前 `Named Pipe + HTTP controller`
  - 复用当前 `/runtime/glx`
  - 复用当前 `CONNECTED_CONTROL`、`DEGRADED` 等状态语义

### 4.3 非目标

- 不新增新的 IPC 机制。
- 不重写整套 Windows 连接编排主流程。
- 不在第一阶段把 `data-plane ready` 扩展成复杂业务 SLA 判据。
- 不调整 Android 连接完成语义。
- 不保留任何 `新 Host / 老 Core` 兼容回退路径。

## 5. 目标语义与状态模型

### 5.1 语义重定义

- `CONNECTED`
  - 对于有数据面链路的 Windows 连接：`Core 已确认 data-plane ready`
  - 对于无数据面链路的 ACC-only 连接：控制面完成即可成立

- `CONNECTED_CONTROL`
  - 表示控制面已通，但还不能进入数据面建立阶段
  - 当前主要用于：
    - `ROUTE_TABLE_PENDING`
    - 其他控制面就绪但前置条件未满足的场景

- `DATA_PLANE_CONNECTING`
  - 表示路由、NEL、配置 apply 已经完成
  - `Core` 已开始建立 `GLX` 数据面
  - `Host` 正在等待 `Core readiness`

- `DEGRADED`
  - 表示连接流程失败或等待超时
  - 本方案新增一种典型错误码：
    - `DATA_PLANE_NOT_READY`

### 5.2 Windows 目标状态迁移

#### A. 无 links 的 ACC-only 路径

- `REGISTERING_DEVICE`
- `FETCHING_LINKS`
- `CONNECTED`

#### B. 有 links 且路由未就绪

- `REGISTERING_DEVICE`
- `FETCHING_LINKS`
- `CONNECTED_CONTROL(code=ROUTE_TABLE_PENDING)`
- 路由补齐后继续：
  - `RESOLVING_NEL`
  - `APPLYING_CORE_CONFIG`
  - `DATA_PLANE_CONNECTING`
  - `CONNECTED`

#### C. 有 links 且主流程直达

- `REGISTERING_DEVICE`
- `FETCHING_LINKS`
- `RESOLVING_NEL`
- `APPLYING_CORE_CONFIG`
- `DATA_PLANE_CONNECTING`
- `CONNECTED`

#### D. 超时失败分支

- `APPLYING_CORE_CONFIG`
- `DATA_PLANE_CONNECTING`
- `DEGRADED(code=DATA_PLANE_NOT_READY)`

## 6. 设计原则

### 6.1 只让 Core 定义数据面 ready

- `ready=true` 必须由 `Core` 自己给出。
- `Host` 不允许通过解析日志、sleep 固定时长、观察会话数是否大于 0 等方式自行猜测。

### 6.2 第一阶段判据保持最小正确

- 第一阶段 `data-plane ready` 的最小判据定义为：
  - `GLX session ready`
- 暂不引入以下复合条件：
  - 首包业务流成功
  - DNS 可达验证
  - 多链路全量一致性判断

### 6.3 优先增量改造

- 优先扩展现有 `/runtime/glx` 返回模型。
- 只有当现有结构无法承载稳定契约时，才额外新增 `/data-plane/status` 别名接口。

## 7. Core 侧方案

### 7.1 新增正式的 GLX runtime readiness 状态

- 当前 `GLXRuntimeSnapshot()` 更偏观测快照，不是契约化状态。
- 需要在 `Core` 内部补一份稳定、线程安全、可供 `Host` 判定的 `GLXRuntimeState`。

建议最小结构：

```go
type GLXRuntimeState struct {
    HasDataPlane   bool      `json:"hasDataPlane"`
    Ready          bool      `json:"ready"`
    Phase          string    `json:"phase"`
    Active         bool      `json:"active"`
    SessionReady   bool      `json:"sessionReady"`
    RemoteAddr     string    `json:"remoteAddr,omitempty"`
    LinkID         uint32    `json:"linkId,omitempty"`
    LastReadyAt    time.Time `json:"lastReadyAt,omitempty"`
    LastTransition time.Time `json:"lastTransition,omitempty"`
    LastError      string    `json:"lastError,omitempty"`
}
```

字段说明：

- `HasDataPlane`
  - 当前配置是否真的存在需要等待的 `GLX/NC` 数据面
- `Ready`
  - Host 最终判定 `CONNECTED` 的唯一布尔量
- `Phase`
  - 用于中间态展示和日志排障
- `SessionReady`
  - 明确保留底层真实含义

### 7.2 状态更新时机

- 加载到需要 `GLX` 的配置，但会话尚未 ready：
  - `HasDataPlane=true`
  - `Ready=false`
  - `Phase=data_plane_connecting`
  - `Active=true`

- 收到 `portRegister ACK` 且进入 ready：
  - `SessionReady=true`
  - `Ready=true`
  - `Phase=session_ready`
  - 更新 `LastReadyAt`

- 主动断开、会话关闭、reload 到非 GLX 配置：
  - `Ready=false`
  - `SessionReady=false`
  - 根据原因置为：
    - `idle`
    - `closed`
    - `reloading`
    - `failed`

- ACC-only 或 idle 配置：
  - `HasDataPlane=false`
  - `Ready=false`
  - `Phase=not_applicable`

### 7.3 controller API 设计

优先方案：

- 保持现有 `/runtime/glx` 路径不变，扩展其返回字段。
- 让它从“观测快照”升级成“观测 + readiness 契约”。

建议返回结构：

```json
{
  "hasDataPlane": true,
  "ready": true,
  "phase": "session_ready",
  "sessionCount": 1,
  "primarySession": {
    "active": true,
    "sessionReady": true,
    "remoteAddr": "61.145.124.80:2288",
    "linkId": 276,
    "lastReadyAt": "2026-06-15T14:14:03.736+08:00",
    "lastError": ""
  },
  "sessions": [
    {
      "remoteAddr": "61.145.124.80:2288",
      "linkId": 276
    }
  ]
}
```

字段要求：

- `ready`
  - `Host` 的唯一成功判据
- `phase`
  - 必须稳定、可枚举
- `hasDataPlane`
  - 让 `Host` 能区分“无需等待”与“正在等待”
- `primarySession`
  - 保留可排障上下文，避免 `Host` 解析整个 `sessions[]`

### 7.4 phase 枚举建议

- `not_applicable`
- `idle`
- `data_plane_connecting`
- `session_ready`
- `reconnecting`
- `closed`
- `failed`

### 7.5 为什么不建议第一阶段直接新增 `/data-plane/status`

- 现有 `/runtime/glx` 已经存在，可直接复用。
- `Host` 与 `Core` 都已在现有 controller 协议下工作，不需要再引入第二套同义路径。
- 如果后续要对外公开更稳定的产品契约，可以在第二阶段增加 `/data-plane/status` 作为只读别名，但不是本阶段必需项。

## 8. Host 侧方案

### 8.1 apply 成功后的新语义

当前逻辑：

- `applyCoreConfigWithRollback()` 成功
- 立刻 `CONNECTED`

改造后逻辑：

- `applyCoreConfigWithRollback()` 成功
- 如果当前连接 `hasDataPlane=false`
  - 直接 `CONNECTED`
- 如果当前连接 `hasDataPlane=true`
  - 切到 `DATA_PLANE_CONNECTING`
  - 轮询 `Core /runtime/glx`
  - 只有 `ready=true` 时才切到 `CONNECTED`

### 8.2 新增等待函数

建议新增：

- `waitForCoreDataPlaneReady(ctx)`

职责：

- 通过现有 controller 通道请求 `/runtime/glx`
- 解析：
  - `hasDataPlane`
  - `ready`
  - `phase`
- 返回：
  - `ready`
  - `not_applicable`
  - `timeout`
  - `error`

建议伪代码：

```go
func (s *supervisor) waitForCoreDataPlaneReady(ctx context.Context) error {
    ticker := time.NewTicker(100 * time.Millisecond)
    defer ticker.Stop()

    for {
        st, err := s.fetchCoreGLXRuntime(ctx)
        if err == nil {
            if !st.HasDataPlane {
                return nil
            }
            if st.Ready {
                return nil
            }
        }

        select {
        case <-ctx.Done():
            return ctx.Err()
        case <-ticker.C:
        }
    }
}
```

### 8.3 轮询策略建议

- 超时：`5s`
- 轮询间隔：`100ms`
- 单次 controller 请求超时：`500ms`

原则：

- 不使用固定 `sleep` 充当 ready 判据
- 不解析日志文本
- 不依赖“会话数 > 0”这类弱信号

### 8.4 Host 状态迁移调整点

- 在 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L3507-L3557) 对 Windows 分支进行调整：
  - 删除 `apply` 成功后直接 `CONNECTED`
  - 改为 `DATA_PLANE_CONNECTING -> wait -> CONNECTED`

- 现有 `android` 分支保留：
  - 已 attach fd 的分支仍可直接 `CONNECTED`
  - 未 attach 的分支仍走 `CONNECTED_CONTROL`

### 8.5 Host 对 Core readiness 契约的强依赖

本方案按“发布时 `Host/Core` 必然一起发布且全部为最新版本”设计，不保留兼容回退。

要求：

- `Host` 请求 `/runtime/glx` 后，必须读取并使用以下字段：
  - `ready`
  - `hasDataPlane`
  - `phase`
- 上述字段缺失、类型错误、语义不完整时，不允许回退到旧语义：
  - 不允许 `apply success -> CONNECTED`
- 应直接视为契约破坏，并进入失败分支。

原因：

- 本次改造目标就是一步到位把 `CONNECTED` 从“apply 成功”改成“data-plane ready”。
- 只要保留旧语义回退，`CONNECTED` 就仍然可能在某些路径上报早，方案目标会被自己破坏。
- 既然发布模型是 `Host/Core` 同步发版，就没有必要为旧契约继续留口子。

### 8.6 契约异常与超时策略

当 `/runtime/glx` 返回缺少必需字段，或字段值无法支持 readiness 判定时：

- `Host` 切到：
  - `DEGRADED(code=CORE_READINESS_CONTRACT_INVALID)`
- 错误信息应包含：
  - 缺失或非法字段名
  - 原始响应摘要
  - 当前 controller 地址

当 `hasDataPlane=true` 且在超时时间内始终没有 `ready=true`：

- `Host` 切到：
  - `DEGRADED(code=DATA_PLANE_NOT_READY)`
- 错误信息应包含：
  - 最后一次 `phase`
  - 最后一次 `lastError`
  - controller 请求是否成功

不建议：

- 超时后仍然报 `CONNECTED`
- 超时后一直卡在 `DATA_PLANE_CONNECTING`

## 9. Host API 与 UI 调整

### 9.1 `/api/host/status` 返回语义

当前 `connectStatusData` 只暴露 `State`、`ErrorCode`、`Connecting` 等字段，定义见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L169-L179)。

建议补充字段：

```go
type connectStatusData struct {
    State          string    `json:"state"`
    ErrorCode      string    `json:"errorCode,omitempty"`
    ErrorMessage   string    `json:"errorMessage,omitempty"`
    UpdatedAt      time.Time `json:"updatedAt"`
    Connecting     bool      `json:"connecting"`
    HasDataPlane   bool      `json:"hasDataPlane"`
    DataPlaneReady bool      `json:"dataPlaneReady"`
    DataPlanePhase string    `json:"dataPlanePhase,omitempty"`
}
```

要求：

- `state=CONNECTED` 时：
  - 若 `hasDataPlane=true`，则 `dataPlaneReady` 必须为 `true`
- `state=DATA_PLANE_CONNECTING` 时：
  - `hasDataPlane=true`
  - `dataPlaneReady=false`

### 9.2 UI 文案建议

- `CONNECTED_CONTROL`
  - “控制面已连接”
- `DATA_PLANE_CONNECTING`
  - “正在建立加速链路”
- `CONNECTED`
  - “已连接”
- `DEGRADED(code=DATA_PLANE_NOT_READY)`
  - “链路建立超时，请重试”

### 9.3 现有内部状态判断同步调整

- 当前 `connectStatusLocked()` 会把 `APPLYING_CORE_CONFIG` 等状态统一视为 `blocked`，见 [main.go](file:///D:/workspace/20260522/UgreenConnect/src/UgreenConnectHost/main.go#L1863-L1897)。
- 这里需要把 `DATA_PLANE_CONNECTING` 也纳入“连接进行中但未 ready”的中间态。
- 与 `messagePump`、延迟 apply、控制面保热等逻辑相关的状态白名单，也要同步补上 `DATA_PLANE_CONNECTING`，避免后续流程误判为异常状态。

## 10. 日志与观测

### 10.1 Host 侧新增日志

- `data-plane wait start hasDataPlane=%t`
- `data-plane wait polling phase=%s ready=%t`
- `data-plane ready confirmed by core phase=%s`
- `data-plane ready timeout phase=%s err=%v`
- `data-plane ready contract invalid err=%v`

### 10.2 Core 侧新增日志

- `glx runtime state updated phase=data_plane_connecting`
- `glx runtime state updated phase=session_ready`
- `glx runtime state updated phase=closed`
- `glx runtime state updated phase=failed err=%v`

### 10.3 继续保留现有关键日志

- `portRegister ACK received`
- `state transition ... to=2`
- `session ready`

原因：

- 这些日志与新 readiness 契约互相校验，有助于联调期间验证状态切换是否准确。

## 11. 测试清单

### 11.1 Core 侧

- `GLX` 建链开始时，`/runtime/glx.phase=data_plane_connecting`
- 收到 `portRegister ACK` 后，`ready=true`
- 断链后，`ready=false` 且 `phase=closed/reconnecting/failed`
- ACC-only 配置下，`hasDataPlane=false`

### 11.2 Host 侧

- `apply` 成功但 `Core ready=false` 时：
  - 状态停在 `DATA_PLANE_CONNECTING`
  - 不允许进入 `CONNECTED`
- `Core ready=true` 到达时：
  - Host 正确切到 `CONNECTED`
- `/runtime/glx` 缺少 `ready/hasDataPlane/phase` 时：
  - Host 正确进入 `DEGRADED(code=CORE_READINESS_CONTRACT_INVALID)`
- `Core` readiness 超时时：
  - Host 正确进入 `DEGRADED(code=DATA_PLANE_NOT_READY)`

### 11.3 联调验证

记录以下时间点：

- `apply start`
- `apply success`
- `DATA_PLANE_CONNECTING`
- `portRegister ACK received`
- `session ready`
- `Host CONNECTED`

预期：

- `Host CONNECTED` 必须晚于或等于 `session ready`
- 二者时间差应收敛到一个很小范围内，仅包含轮询与接口处理开销

## 12. 实施顺序

### P1：Core readiness 契约化

- 在 `GLX` 会话生命周期里维护正式 runtime state
- 扩展 `/runtime/glx` 返回：
  - `hasDataPlane`
  - `ready`
  - `phase`
  - `primarySession`

### P2：Host 接入等待逻辑

- 新增 `fetchCoreGLXRuntime()`
- 新增 `waitForCoreDataPlaneReady()`
- 调整 Windows `applyRenderedCoreConfigAndMarkConnected()`：
  - `apply -> DATA_PLANE_CONNECTING -> wait -> CONNECTED`

### P3：补异常与失败分支

- 为 readiness 契约异常增加 `CORE_READINESS_CONTRACT_INVALID`
- 为等待超时增加 `DATA_PLANE_NOT_READY`

### P4：同步 UI 与 API

- `/api/host/status` 补充 data-plane 字段
- UI 显示 `DATA_PLANE_CONNECTING`

### P5：补测试与验收

- 单测
- Host/Core 联调日志校验
- 真实环境下验证 `CONNECTED` 与 `session ready` 对齐

## 13. 风险与收益

### 13.1 收益

- `CONNECTED` 语义与真实可用时刻一致
- UI 不再“提前成功”
- 状态、日志、用户体感三者一致
- 后续做连接耗时分析更准确
- 为“控制面常开、数据面按需恢复”等优化提供正确基础语义

### 13.2 风险

- 需要同时修改 `Host` 与 `Core`
- `Host` 与 `Core` 必须同步发版，否则 readiness 契约会被破坏
- 如果 `phase` 定义不稳定，后续 UI 与日志语义会再次漂移
- 如果 ACC-only 场景没有正确区分 `hasDataPlane=false`，会误伤无 links 路径

## 14. 最终方案

- Windows 继续使用现有 `Named Pipe + HTTP controller` 通道，不新增新的 IPC 机制。
- `Core` 在现有 `/runtime/glx` 基础上补齐正式的 `data-plane readiness` 契约，最小正确判据定义为 `GLX session ready`。
- `Host` 在 Windows 有数据面链路的场景下，不再把 `applyCoreConfigWithRollback()` 成功直接映射为 `CONNECTED`，而是先进入 `DATA_PLANE_CONNECTING`，等待 `Core ready=true` 后再切到 `CONNECTED`。
- 无 links 的 ACC-only 路径保持直接 `CONNECTED`，Android 路径保持现有 `CONNECTED_CONTROL / CONNECTED` 语义不变。
- `Host` 强依赖 `Core /runtime/glx` 的新 readiness 契约，缺失字段直接视为错误，不保留旧语义回退。

## 15. 一句话方案

- 复用现有 `HTTP over Named Pipe` controller 和已有 `/runtime/glx` 能力，在 `Core` 中把 `GLX session ready` 契约化为正式的 `data-plane ready` 状态；`Host` 在 Windows 有数据面链路时，`apply` 成功后先进入 `DATA_PLANE_CONNECTING`，等待 `Core ready=true` 后再置 `CONNECTED`，从根本上消除“Host 已显示成功但数据面尚未真正可用”的语义偏差。
