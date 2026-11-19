## Why

当前仓库已经具备较多 Android 接入基础能力，但这些能力仍然分散在方案文档、Host/Core 代码分支和单点实验逻辑中，尚未形成一套可以持续推进、可验证、可分阶段交付的规范化变更。

具体表现为：

- `UgreenConnectHost` 已具备 Android `tun fd` 接收、attach API、Android 分支配置渲染等能力
- `UgreenConnectCore` 已具备 `file-descriptor`、Android TUN、UID/package 规则等底层能力
- 仓库中已有多份 Android 分析文档，但还缺少一份统一的 change 来约束目标边界、状态机、接口和交付顺序
- Android 宿主 App 不在当前仓库中，导致 App/Host/Core 三段联调边界容易漂移

如果继续只靠分散方案推进，后续容易出现以下问题：

- Android 连接时序与 Windows 路径继续混用
- `Host`、Android App、`Core` 对 TUN attach 的责任边界不清晰
- `VpnService.Builder` 参数与 `Core` 实际消费参数不一致
- 联调阶段缺少统一验收标准，导致“能跑起来”和“真正打通”被混为一谈

## What Changes

### 1. Define a spec-driven Android end-to-end integration baseline

为 Android 端打通建立一套 OpenSpec 变更基线，明确以下三方职责：

- Android App 负责 `VpnService`、权限、前台服务和 TUN fd 生产
- `UgreenConnectHost` 负责控制面编排、连接状态机、attach API 和 Android 数据面启动时机
- `UgreenConnectCore` 负责消费继承的 TUN fd，承接规则、DNS、raw-ip 和回写

### 2. Standardize the Android control-plane-first connection model

把 Android 连接流程明确收敛为“控制面先就绪，数据面后 attach”的模型，并定义最小状态边界：

- `CONNECTING`
- `CONNECTED_CONTROL`
- `ANDROID_TUN_WAIT_ATTACH`
- `CONNECTED`

该模型要求 Android 端不得直接复用 Windows 的“一次 connect 即默认数据面可用”语义。

### 3. Define the Android TUN attach contract

明确 Android App 到 Host 的 attach 协议，包括：

- TUN fd 交付方式
- `/api/host/tun/attach`
- `/api/host/tun/detach`
- `/api/host/tun/status`
- attach 前置条件
- attach 失败与降级行为

### 4. Introduce a unified dataplane spec for Android

定义 Android 端统一的数据面模型，约束至少包含以下输出：

- `RuntimeConfig`
- `VpnSpec`
- `TunAttachSpec`

要求 Android `VpnService.Builder` 和 `Core` TUN 启动参数来自同一代配置，避免 Android 侧和 Core 侧各自维护一套真相源。

### 5. Standardize Android-specific dataplane rendering and behavior

规范 Android 模式下的关键行为，包括：

- inherited fd 模式
- `stack: system`
- Android DNS 和 `dns-hijack`
- `auto-route: false`
- Android IPv6 初期策略
- attach/restart/stub 的过渡边界

### 6. Add phased rollout and verification requirements

把“安卓端打通”拆成可执行的阶段：

- Host Android foundation
- TUN attach chain
- 状态机接入
- Android 专用渲染
- 端到端联调
- 打包与发布

并定义明确验收标准，避免只验证单点日志不验证真实业务流量。

## Capabilities

### New Capabilities

- `android-end-to-end-integration`: 规范 Android App、Host、Core 三方在控制面、TUN attach、数据面配置和联调验收上的统一行为

### Modified Capabilities

_None._

## Impact

- `UgreenConnectHost/main.go` - Android 连接状态机、attach API、启动流程集成
- `UgreenConnectHost/tun_fd_android.go` - Android TUN fd 接收、attach/detach/status 细节
- `UgreenConnectHost/ctrl_plane.go` - Android inherited-fd 配置渲染
- `UgreenConnectHost/platform_overrides.go` - Android runtime bootstrap
- `UgreenConnectHost/child_env.go` - Android 子进程环境兜底
- `UgreenConnectHost/http_outbound.go` - Android DNS/HTTP 出站兜底
- `UgreenConnectCore/listener/config/tun.go` - Android TUN 配置字段约束
- `UgreenConnectCore/listener/sing_tun/server_android.go` - Android attach 消费路径
- `UgreenConnectCore/third_party/sing-tun/*` - Android TUN、UID/package、monitor 能力
- `build-android-arm64.sh` - Android 二进制构建链路
- `sync-android-assets.sh` - Android 资源同步和打包交付链路
- Android 宿主 App 仓库/工程 - `VpnService`、fd 传递、Host API 调用、生命周期编排
