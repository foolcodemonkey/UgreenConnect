## Context

当前 `UgreenConnect` 项目已经具备 Android 相关的底层能力，但整体仍处于“能力存在、规范未收束”的状态。

已有基础主要包括：

- `UgreenConnectHost` 已实现 Android `tun fd` 接收、attach/detach/status API、Android 启动参数覆盖和 attach 过渡逻辑
- `UgreenConnectCore` 已支持 `file-descriptor`、Android TUN、raw-ip、UID/package 规则及 Android 平台监控
- 仓库中已经存在 `android-adaptation-plan.md`、`android-host-cc-tun-alignment-plan.md`、`android-logic-inventory.md` 等前置分析
- Android 宿主 App 不在当前仓库中，因此 App/Host/Core 边界需要显式定义

本次 change 不直接替代已有方案文档，而是把它们收敛为一版可执行的规范化变更，作为后续 Android 联调、实现拆分和验收的统一依据。

## Goals / Non-Goals

**Goals:**

- 明确 Android App、`UgreenConnectHost`、`UgreenConnectCore` 的责任边界
- 统一 Android 连接模型，采用“控制面先就绪、数据面后 attach”的状态机
- 明确 TUN fd 的交付协议、attach API 和失败处理边界
- 为 Android 建立统一 `DataplaneSpec` 输出，避免 Android Builder 和 Core 渲染双源漂移
- 为后续分阶段实现提供任务拆分和验收标准

**Non-Goals:**

- 本 change 不直接实现 Android 宿主 App 代码
- 本 change 不要求一次性去掉所有现有 `stub`、`patch`、`restart` 过渡逻辑
- 本 change 不重写 Windows 主链路，也不改变 Windows 数据面模型
- 本 change 不在第一阶段内承诺完整 IPv6、完整 per-app UID 规则和所有 Android ROM 兼容问题都同时落地

## Decisions

### 1. Use a control-plane-first Android state model

Android 打通必须与 Windows 连接语义分离。Android 上：

- `connect` 首先建立控制面可用态
- Android 宿主 App 在控制面具备数据面所需上下文后，独立建立 `VpnService`
- TUN fd 建立成功后，再通过 attach API 进入完整数据面

推荐状态模型为：

- `CONNECTING`
- `CONNECTED_CONTROL`
- `ANDROID_TUN_WAIT_ATTACH`
- `CONNECTED`

如果实现上不需要单独暴露 `ANDROID_TUN_WAIT_ATTACH`，也至少需要在 runtime 中可区分“控制面已连接但数据面未 attach”。

### 2. Keep Android App as TUN producer, Host as orchestrator, Core as consumer

职责分工固定如下：

- Android App：
  - 申请 VPN 权限
  - 管理 `VpnService`
  - 调用 `VpnService.Builder.establish()`
  - 获取并转交 TUN fd
  - 调用 Host attach/status API
- `UgreenConnectHost`：
  - 保持控制面主导地位
  - 决定数据面何时允许 attach
  - 保管 attach 状态与失败原因
  - 为 `Core` 准备 Android 数据面配置
- `UgreenConnectCore`：
  - 成为 TUN fd 最终消费者
  - 负责 TUN 收发、DNS、规则、raw-ip 和写回

该分工不要求短期内把 `Host` 从 attach 路径完全移除，但长期目标仍然是减少 `Host` 对 attach 的补丁式控制。

### 3. Introduce a unified DataplaneSpec

为了避免 Android Builder 参数和 `Core` 渲染参数双源漂移，定义统一数据面模型：

- `RuntimeConfig`
- `VpnSpec`
- `TunAttachSpec`

设计约束：

- 三者必须共享同一份 `version/hash`
- Android `VpnService.Builder` 只消费 `VpnSpec`
- `Host` 给 `Core` 的 attach/render 只消费 `RuntimeConfig` 和 `TunAttachSpec`
- 任何 Android 专属行为都不应通过另一套未版本化常量偷偷覆盖

### 4. Standardize inherited-fd Android dataplane behavior

Android inherited-fd 模式作为本期主路径，关键行为固定为：

- `Core` 使用 `file-descriptor`
- TUN stack 使用 `stack: system`
- Android 下不依赖桌面风格 `auto-route`
- Android 路由归 `VpnService`
- `dns-hijack` 与 Android `Builder` 的 DNS 宣告必须按同一模型解释

过渡期允许保留：

- `android-tun-stub`
- attach 后重新应用完整配置
- 必要时的数据面 bootstrap

但这些逻辑必须被标记为过渡能力，而不是 Android 长期正式模型。

### 5. Define explicit attach preconditions and failure modes

attach 不再只是“收到 fd 就启动”，而必须校验：

- Host 控制面是否 ready
- ACC / NEL / links 是否满足最小条件
- 当前是否已有可复用的 route cache
- 当前是否只能进入 stub 模式

attach API 返回结果至少要能区分：

- attach 成功并进入完整数据面
- attach 成功但进入 stub 过渡态
- attach 被拒绝，原因是控制面未就绪
- attach 失败，原因是 fd 不存在或已失效

### 6. Roll out in phases, not in one cut-over

本 change 按六个阶段推进：

1. Host Android foundation
2. TUN fd attach chain
3. Android state model integration
4. Android-specific dataplane rendering
5. End-to-end validation
6. Packaging and release alignment

这样做的原因是 Android 宿主 App 不在当前仓库中，必须允许 Host/Core 侧先把契约和联调面稳定下来。

## Risks / Trade-offs

**Risk: 现有过渡逻辑长期固化**
如果只把现有 attach/stub/restart 逻辑文档化，而不标明长期目标，容易把过渡实现固化为正式架构。
-> 缓解：spec 中明确要求区分正式能力与过渡能力。

**Risk: Android 宿主 App 不在当前仓库，接口容易漂移**
Go 侧先行推进时，App 侧实际实现可能与文档约定不一致。
-> 缓解：把 fd 传递协议、attach API、状态返回和验收标准写进 capability spec。

**Risk: Builder 参数和 Core 渲染继续双源**
如果仍保留 Android 静态常量和 Host patch 双轨模型，后续问题会非常隐蔽。
-> 缓解：要求引入统一 `DataplaneSpec`，并以版本/hash 对齐消费端。

**Risk: Android ROM 和权限差异带来非功能性问题**
例如 `packages.xml` 权限、前台服务策略、系统 DNS/VPN 限制等。
-> 缓解：第一期聚焦端到端联通和 TUN attach 主链路，把 ROM 差异作为兼容性收尾项。

**Trade-off: 不一次性消灭所有旧逻辑**
短期保留 `stub` 和 attach 过渡链路会增加复杂度，但能降低回归风险。
-> 取舍：先把联调主链路打通，再逐步收敛为更接近官方 Android 模型的实现。
