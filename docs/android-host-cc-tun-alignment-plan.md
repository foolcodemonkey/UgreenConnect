# Android Host-CC TUN 对齐方案

## 1. 文档目标

本文用于定义当前 `UgreenConnect` 项目的 Android TUN 对齐方案。

本方案的核心前提不是“完全照搬官方 Android 客户端”，而是做清晰的边界划分：

- 保留 `Host` 从 `CC` 拉取配置的现有业务前提
- 保留 `Host` 负责 `ACC / NEL / Links` 等控制面编排
- 仅把 Android `TUN` 数据面的建立、接入、导流、DNS 语义和流量接管方式，尽量向官方 `ClashMetaForAndroid` 对齐

换句话说：

- 配置来源可以不同
- 控制面状态机可以不同
- 但 Android TUN 的接入模型不应继续和官方出现结构性分叉


## 2. 核心结论

当前项目最需要对齐官方的，不是“谁来拿配置”，而是“配置准备好以后，TUN fd 如何进入真正消费流量的核心”。

结论可以浓缩为一句话：

- `Host` 可以继续决定“什么时候数据面准备好了”
- 但 `Host` 不应该继续决定“Android TUN fd 以什么方式进入 tun stack”

推荐目标架构是：

- `Host` 继续做控制面编排与最终配置生产
- Android App 继续负责 `VpnService`
- TUN 创建完成后，fd 尽量直接交给 `Core/native tun bridge`
- 不再依赖 `Host` 作为长期 `fd` 中转层
- 不再依赖“attach 后 patch YAML + restart Core”完成 TUN 接管


## 3. 范围与非目标

### 3.1 本方案关注的内容

- Android `VpnService` 如何建立 TUN
- TUN fd 如何交付给真正消费流量的组件
- Android 侧 DNS / route / gateway / portal 语义如何与 Core 对齐
- Android 专属能力如何桥接到 tun stack，例如 `protect` 与 `querySocketUid`
- 当前两段式 attach 模型如何收敛成更接近官方的一段式数据面接入

### 3.2 本方案明确不改变的内容

- `Host` 从 `CC` 拉配置的业务模式
- `Host` 的存在本身
- `ACC / NEL / Links` 的控制面依赖关系
- 现有业务侧连接状态机为什么需要先等控制面就绪
- 你项目相对官方客户端的业务编排差异


## 4. 当前项目的实际链路

结合当前代码，现有 Android TUN 数据面路径大致如下：

1. Android 侧由 `UgreenConnectVpnService` 调用 `VpnService.Builder.establish()` 创建 TUN
2. `UgreenConnectVpnConfig` 提供当前 Builder 使用的地址、路由、DNS、MTU 等静态参数
3. App 通过 `UgreenConnectTunFdTransfer` 使用 Unix socket + `SCM_RIGHTS` 把 TUN fd 发送给 `Host`
4. `Host` 在 `tun_fd_android.go` 中监听 `tun-fd.sock`，接收这个 fd
5. `Host` 根据现场情况决定：
   - 渲染完整数据面 YAML
   - patch 现有 `last-good/current` 配置
   - 或回退到 `android-tun-stub`
6. `Host` 再通过 `restartCoreKeepingDesired()` 重启 `Core`
7. `Core` 通过继承 fd 的方式尝试接住 TUN 数据面

这条路径意味着当前 `Host` 同时承担了 3 个角色：

1. 控制面编排者
2. TUN fd 中转者
3. 数据面 attach 执行者

其中第 1 个角色是项目必需的。

第 2、3 个角色则是当前与官方 Android 实现最不对齐的地方。


## 5. 官方 ClashMetaForAndroid 的参考模型

官方 Android 端的核心链路可以概括为：

1. `TunService` / `TunModule` 使用 `VpnService.Builder` 建立系统 VPN/TUN
2. `establish()?.detachFd()` 直接得到 TUN fd
3. 这个 fd 立即传入 native/core 的 tun 启动接口
4. tun stack 直接成为该 fd 的第一消费者

官方模型的关键特征是：

- TUN fd 直接进入最终消费者
- Android `Builder` 参数与 Core tun 启动参数本质上属于同一个模型
- 对 Android 宣告的 DNS 通常是 TUN 内部虚拟地址，而不是公网 DNS
- attach TUN 不依赖 `restartCore`
- `VpnService.protect` 通过回调方式接到 tun 栈
- `ConnectivityManager.getConnectionOwnerUid()` 也通过回调方式接到 tun 栈

也就是说，官方不是“先把 TUN 建起来，再找中间层补接”。

官方是“建好 TUN 的同时，真正消费该 fd 的 tun stack 立即准备好接手”。


## 6. 当前与官方的真正差距

真正的差距不是：

- 官方从订阅拿配置，而你从 `CC` 拿配置

真正的差距是：

- 你把“控制面配置来源不同”扩展成了“数据面接入方式也完全不同”

更具体地说：

- 控制面编排不同，这可以接受
- Android TUN attach 路径不同，这才是当前结构性风险来源

因此，对齐目标应该是：

- 保留控制面差异
- 把数据面路径尽量压回官方 Android 客户端的思路


## 7. 当前方案的主要结构性问题

### 7.1 fd 没有直接交给最终消费者

当前路径是：

- `VpnService -> App -> Host -> patch/restart -> Core`

而不是：

- `VpnService -> Core bridge -> tun stack`

这会引入额外失败面：

- attach 时序漂移
- `Host` 接收到了 fd，但 `Core` 尚未处于可消费状态
- `Core` 只能通过重启来继承 fd
- attach 成败和 `Host` 状态机、配置 patch、端口占用纠缠在一起

### 7.2 Android Builder 参数和 Core tun 参数不是同一真相源

当前 Android 侧 Builder 由 `UgreenConnectVpnConfig` 驱动，而 `Host` 侧又会在 `tun_fd_android.go` 里重新渲染或 patch tun 段。

这会导致至少两套参数语义同时存在：

- Android 系统看到的一套
- Core 实际消费的一套

只要这两套配置出现漂移，就会产生“VPN 看起来建立成功，但业务数据面并没有按预期接管”的问题。

### 7.3 attach 过程依赖 patch、stub 和 restart

从当前 `tun_fd_android.go` 可以看出，TUN attach 过程里存在：

- `patchCoreYAMLForAndroidTUN`
- `renderAndroidTunCoreConfigYAML`
- `android-tun-stub`
- `startAndroidDataPlaneBootstrap`
- `restartCoreKeepingDesired`

这些逻辑本质上都在弥补同一个结构性问题：

- TUN fd 没有直接进入真正的 tun stack 消费路径

它们可以作为过渡期兼容手段，但不应继续作为长期正式路径。

### 7.4 DNS 模型与官方 Android 路径明显不一致

当前 Android 侧 `UgreenConnectVpnConfig` 使用的是公网 DNS：

- `223.5.5.5`
- `119.29.29.29`

同时注释里说明希望它们经全隧道进入 TUN 后，再由 Core `dns-hijack: any:53` 劫持到本地。

这与官方 Android 端“直接对系统宣告虚拟 TUN 内 DNS 地址”的模型不是一回事。

这种不一致容易带来：

- Android 认为自己在访问公网 DNS
- Core 却假设自己在接管一个虚拟 portal/dns 语义
- 最终 DNS 语义分层错位

### 7.5 Android 集成能力只对齐了一半

当前你项目里已经有 `protect(fd)` 方向的实现基础，这是对的。

但与官方相比，仍然缺一条重要能力：

- `querySocketUid`

如果后续要尽量对齐官方 Android tun 行为，仅有 `protect` 还不够，应该把：

- `markSocket`
- `querySocketUid`

都定义为 Android 到 Core bridge 的正式能力，而不是零散的辅助接口。


## 8. 目标架构

推荐目标架构如下：

```text
CC / MQTT / ACC / NEL
    ↓
Host（控制面编排层）
    ↓ 产出统一 DataplaneSpec
Android App Orchestrator
    ↓
VpnService.Builder
    ↓ establish().detachFd()
Core Tun Bridge
    ↓
mihomo Core Tun Stack
```

这个目标架构的含义是：

- `Host` 仍然负责数据面“何时可以开始”
- App 仍然负责 Android `VpnService`
- 但一旦 TUN 已创建，fd 就尽量直接交给 Core bridge
- `Host` 不再长期占据 TUN attach 数据路径中的核心位置


## 9. 职责重划分

### 9.1 Host 保留的职责

- 从 `CC` 拉取配置
- 等待 `ACC / NEL / Links` 就绪
- 解析当前连接所需的控制面上下文
- 产出最终数据面描述
- 维护控制面状态机
- 维护调试信息、运行态、控制器协同逻辑

### 9.2 Host 应逐步退出的职责

- 作为 Android TUN fd 的长期持有者
- 作为 TUN fd 的主接收端
- attach 后 patch tun YAML
- 依赖 `restartCoreKeepingDesired()` 完成 TUN 接管
- 依赖 `android-tun-stub` 作为正式数据面启动路径
- 依赖 bootstrap 重试去“补救”数据面 attach

### 9.3 Android App 保留的职责

- 申请 VPN 权限
- 启停前台 VPN Service
- 建立和销毁系统 TUN
- 暴露 Android 平台专属能力
- 维持 VPN 生命周期与系统交互

### 9.4 Android App 应新增或强化的职责

- 消费统一的 `VpnSpec`
- 在 TUN 创建成功后，把 fd 直接交给 Core bridge
- 确保 Android Builder 参数与 Core tun 参数来自同一版本 spec
- 把 `protect`、`querySocketUid` 等 Android 能力桥接到 tun stack

### 9.5 Core 保留的职责

- 流量收发
- DNS 处理
- 规则匹配
- 出站代理与策略执行
- TUN 栈内的真实数据面消费

### 9.6 Core 应补齐的职责

- 支持 Android 侧直接 attach TUN fd
- 提供明确的 tun bridge 启动接口
- 接收 Android 回调能力，例如：
  - `markSocket`
  - `querySocketUid`


## 10. 对齐原则

### 10.1 单一真相源

Android `VpnService.Builder` 的参数，和 Core tun 启动时使用的参数，必须来自同一个逻辑配置源。

不能长期并存以下双源模型：

- Android 侧一套静态 `UgreenConnectVpnConfig`
- Host 侧另一套 patch 后的 tun 配置

### 10.2 配置先就绪，再建 TUN

推荐顺序是：

1. `Host` 完成 `CC / ACC / NEL / Links` 等控制面准备
2. 生成最终数据面 spec
3. Android 按该 spec 建立 TUN
4. Core 使用同一份 spec 立即 attach

不推荐继续保持：

- 先建 TUN
- 再靠 attach 补丁链去修复数据面

### 10.3 fd 直接交给最终消费者

TUN fd 的存在目的，就是给 tun stack 消费。

因此长期目标必须是：

- fd 直接进入 Core bridge

而不是：

- fd 先进入 `Host`
- 再由 `Host` 通过 patch/restart 让 `Core` 间接接住

### 10.4 TUN attach 不能依赖 Core 重启

attach 本质是“开始消费 TUN fd”。

它不应成为：

- 一次配置修补流程
- 一次 Core 重启流程
- 一次端口重绑流程

### 10.5 Android DNS 语义必须与 Core DNS 语义一致

Android 被告知的 DNS 地址，必须与 Core 内部理解的 tun DNS 模型一致。

否则就会出现：

- Android 看到的是公网 DNS
- Core 期待的是虚拟 portal/dns
- 两层对 DNS 路径的理解不一致


## 11. 统一配置模型建议

建议把当前项目的运行时模型收敛到一个统一 `DataplaneSpec` 上。

这并不意味着要改变 `CC` 的来源。

它只意味着：

- 当 `Host` 完成控制面编排后，需要产出一个稳定、可版本化的数据面输出模型

### 11.1 DataplaneSpec

建议的顶层结构：

- `version`
- `hash`
- `runtimeConfig`
- `vpnSpec`
- `tunAttachSpec`

### 11.2 RuntimeConfig

供 `Core` 使用的完整运行时配置。

建议字段：

- `proxies`
- `proxyGroups`
- `rules`
- `dnsStrategy`
- `routeStrategy`
- `controllerMeta`
- `accelerationLinks`
- `nelContext`

### 11.3 VpnSpec

供 Android `VpnService.Builder` 使用。

建议字段：

- `sessionName`
- `mtu`
- `ipv4Address`
- `ipv4PrefixLength`
- `ipv6Address`
- `ipv6PrefixLength`
- `routes`
- `dnsServers`
- `allowIpv6`
- `allowBypass`
- `accessControlMode`
- `allowedPackages`
- `disallowedPackages`
- `metered`
- `blocking`

### 11.4 TunAttachSpec

供 Core bridge 启动 tun 栈使用。

建议字段：

- `fd`
- `stack`
- `gateway`
- `portal`
- `dns`
- `hijackDns`
- `allowIpv6`
- `markSocketCapability`
- `querySocketUidCapability`

### 11.5 一致性要求

`RuntimeConfig`、`VpnSpec` 和 `TunAttachSpec` 必须共享同一个：

- `version`
- `hash`

这样才能避免 Android 和 Core 消费不同代配置。


## 12. DNS 对齐方案

### 12.1 当前状态

当前 Android 侧使用公网 DNS，并希望通过全隧道 + Core `dns-hijack` 实现“事后接管”。

这是一种可以工作的工程性折中，但它和官方 Android 端的 DNS 语义并不一致。

### 12.2 官方方向

官方更接近以下模型：

- Android 看到的是 TUN 内虚拟 DNS 地址
- Core 在 tun 栈内部理解该地址的语义
- DNS 接管是模型内建的一部分，而不是 Android 先宣告公网 DNS、Core 再试图拦截

### 12.3 推荐对齐方向

长期建议是：

- Android `Builder.addDnsServer(...)` 对齐到虚拟 TUN DNS / portal 地址模型
- Core tun 启动参数同步使用同一组 `gateway / portal / dns`
- Core 再决定具体使用什么内部 DNS 模式，例如 `hijack`、`redir-host` 等

### 12.4 为什么 DNS 必须优先对齐

如果 DNS 模型不统一，最容易出现这些症状：

- 页面打不开
- DNS 解析和真正业务面出站不一致
- Android 层以为自己走的是公网 DNS
- Core 层却以为 DNS 已经被虚拟化接管


## 13. 路由对齐方案

Android `Builder.addRoute(...)` 和 Core 内部规则，不应再互相替代。

职责应该明确拆开：

- Android 路由决定“哪些流量进入 TUN”
- Core 规则决定“进入 TUN 后这些流量如何处理”

### 13.1 全隧道模式

如果目标是全隧道：

- Android 下发 `0.0.0.0/0`
- 需要 IPv6 时再下发 `::/0`
- Core 负责规则匹配、DNS 接管和出站策略

### 13.2 私网绕过模式

如果目标是排除私网：

- Android Builder 负责明确哪些网段不进入 TUN
- 仍要保证虚拟 portal/dns 地址在 TUN 路由语义内
- Core 负责进入 TUN 后的后续规则处理

### 13.3 当前风险点

当前路由语义分散在：

- Android 侧静态 `UgreenConnectVpnConfig`
- Host 侧 patch 后的 tun YAML

这意味着“什么流量应该进 TUN”与“Core 以为自己接到什么流量”之间存在漂移风险。


## 14. 应用控制对齐方案

应用级流量控制仍应放在 Android `VpnService.Builder` 层完成。

这与官方 Android 客户端的思路是一致的。

建议把 access control 抽象成 `VpnSpec` 的一部分，而不是长期硬编码。

推荐模式包括：

- 全量接管
- 仅允许指定 App
- 排除指定 App

同时应明确一条原则：

- 管理面、自身控制面、需要绕行 TUN 的内部进程必须被显式排除，避免环路

当前 `UgreenConnectVpnService` 仅 `addDisallowedApplication(packageName)`，可以作为最小实现，但不应视为最终完整模型。


## 15. Android 专属能力对齐方案

官方 Android tun 路径有两条非常关键的桥接能力：

- `markSocket`
- `querySocketUid`

### 15.1 markSocket

这对应 Android 的：

- `VpnService.protect`

作用是：

- 确保 Core 自己发出的出站 socket 不会再次回流进 TUN

### 15.2 querySocketUid

这对应 Android 的：

- `ConnectivityManager.getConnectionOwnerUid(...)`

作用是：

- 让 tun 栈更准确理解连接归属
- 为按连接、按应用、按 UID 的 Android 语义处理提供支撑

### 15.3 对当前项目的建议

这两条能力都应该被提升为：

- Android -> Core tun bridge 的正式接口

而不应长期停留在：

- 只有 `protect` 的零散能力
- 或者只存在于某个辅助服务中的局部接口


## 16. 推荐连接时序

推荐的连接时序如下：

```text
1. Host 启动
2. Host 完成 CC / ACC / NEL / Links 获取
3. Host 生成 DataplaneSpec(version = V)
4. App 判断 dataplaneReady(V)
5. App 按 VpnSpec(V) 启动 VpnService
6. VpnService establish().detachFd()
7. App 将 fd + TunAttachSpec(V) 直接交给 Core bridge
8. Core 立即启动 tun stack
9. Host 继续作为控制面状态机和热更新生产者
```

这套时序保留了你当前业务上的刚性前提：

- 必须先由 `Host` 完成 `CC` 相关配置准备

同时把 Android 数据面接入方式尽量压回官方模式。


## 17. 过渡形态与最终形态

### 17.1 推荐最终形态

- `Host` 保持控制面编排者角色
- App 创建 TUN
- App 直接把 fd 交给 Core bridge
- Core 立即启动 tun stack
- `Host` 不再 patch YAML 完成 attach
- `Host` 不再通过重启 `Core` 接住 TUN

### 17.2 可接受的过渡形态

如果短期无法马上做到完全直连，也可以有一个过渡态。

但即便是过渡态，也应满足以下原则：

- fd 接收端的逻辑归属应转向 Core bridge，而不是 `Host`
- `Host` 不再作为 TUN attach 的主决策者
- attach 不再依赖 `patch + stub + restart`

也就是说，过渡形态可以存在，但不能把当前两段式 attach 架构固化下来。


## 18. 组件保留、重构与退场建议

### 18.1 建议保留

- Android VPN 权限与前台服务编排
- `Host` 控制面逻辑
- `ACC / NEL / Links` 相关解析
- `protect(fd)` 能力
- Android VPN 生命周期管理

### 18.2 建议重构

- `UgreenConnectVpnConfig`：从静态常量源重构为动态 `VpnSpec` 消费端
- `UgreenConnectVpnService`：从静态 Builder 参数切换到统一 spec
- Android 与 Core 之间的 tun 启动桥接接口
- Android 侧状态机：避免把 TUN attach 当成“连接后补救动作”

### 18.3 长期建议退场

- `UgreenConnectTunFdTransfer` 作为“发送给 Host”的主路径
- `Host` 侧 `tun-fd.sock` 监听器作为正式 attach owner
- attach 时 patch YAML
- `android-tun-stub`
- `startAndroidDataPlaneBootstrap`
- `restartCoreKeepingDesired()` 作为正常 TUN attach 手段


## 19. 明确应避免的反模式

以下模式应被视为长期架构反目标：

- TUN fd 的主落点仍然是 `Host`
- `Host` 通过 patch `last-good/current` 配置来决定 attach
- attach 成功依赖 Core 重启
- Android 对系统宣告公网 DNS，而 Core 内部却按虚拟 portal/dns 语义处理
- Android 和 Core 消费的是不同代配置
- `stub` 配置成为稳定运行所必需的常态路径


## 20. 分阶段迁移路线

### 阶段 1：统一内部配置模型

目标：

- 定义统一的 `DataplaneSpec`

动作：

- 定义 `RuntimeConfig`
- 定义 `VpnSpec`
- 定义 `TunAttachSpec`
- 引入共享 `version/hash`

### 阶段 2：让 Android Builder 消费动态 spec

目标：

- Android `VpnService.Builder` 不再依赖纯静态常量

动作：

- 让 `UgreenConnectVpnService` 读取 `VpnSpec`
- 统一 MTU、route、DNS、access control、bypass 等参数来源

### 阶段 3：建立 Core Tun Bridge

目标：

- 建立 App 到 Core 的直接 attach 通道

动作：

- 设计 Android -> Core tun bridge API
- 支持 `fd + TunAttachSpec`
- 支持 `markSocket`
- 支持 `querySocketUid`

### 阶段 4：让 Host 退出 TUN attach 数据路径

目标：

- `Host` 只保留配置生产与控制面角色

动作：

- 退掉 fd 中转角色
- 退掉 attach 时 patch 逻辑
- 退掉 stub/bootstrap 逻辑
- 停止把 `restartCore` 作为 attach 手段

### 阶段 5：平台兼容性收尾

目标：

- 补齐和官方 Android tun 模型剩余的差距

动作：

- 梳理 IPv6 行为
- 梳理 `allowBypass`
- 梳理 per-app access control
- 梳理 portal / DNS 语义
- 验证前台 App 的真实业务流量行为


## 21. 验证标准

只有当以下条件同时成立时，才能认为 Android TUN 数据面已经基本对齐官方思路：

- TUN attach 不再依赖 `Core` 重启
- Android VPN 对系统宣告的 DNS 与 Core 实际处理的 DNS 语义一致
- 数据面启动不再依赖 `stub` 作为常态路径
- “哪些流量进 TUN”由同一份 `VpnSpec` 决定
- attach 期 `7890` / `1053 already in use` 等端口竞争显著下降
- 用户真实业务流量不再依赖“先 CONNECTED、后补 attach”这种补救链
- `Host` 状态机反映的是控制面 readiness 和数据面 readiness，而不是 attach patch 流程


## 22. 最终建议

本项目最合理的战略选择不是“去掉 Host”，而是“让 Host 停止主导 Android TUN attach”。

最终建议可以概括为：

- 保留 `Host from CC`
- 保留 `Host` 作为控制面编排者
- 保留 Android App 作为 `VpnService` 入口
- 让 TUN fd 尽量直接进入 `Core/native tun stack`
- 让 Android Builder 参数与 Core tun 参数共享同一份 spec
- 把 `patch + stub + restart` 从长期正式路径中退出


## 23. 一句话总结

`Host` 应继续决定“什么时候可以启动 Android 数据面”，但不应继续决定“TUN fd 如何进入 tun stack”。
