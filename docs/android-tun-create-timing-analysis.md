# Android 平台 TUN 网卡创建时机分析

## 1. 目标问题

本文回答两个问题：

1. 对 `mihomo` 来说，Android 平台的 TUN 网卡应该在什么时机创建才合理。
2. 对当前工程（`android_ugreenconnect` + `UgreenConnectHost/Core`）来说，现有创建时机是否合理，是否存在偏早问题。

## 2. 结论先行

结论分两层：

- 从 `mihomo` 官方模型和 Android 平台约束看，**合理时机不是 App 启动时，也不是用户刚点连接就立即 `establish()`，而是控制面已经准备到“可以立刻进入数据面”时，再由宿主创建 `VpnService` TUN，并马上把 fd 交给 core。**
- 从当前工程实现看，**现在的 TUN 创建时机整体上是合理的，因为 `establish()` 发生在 `HostConnectApi.connect()` 之后，而不是之前。**
- 但当前实现还有一个边界问题：**进入 `retryAndroidDataplane()` 的条件偏宽，`CONNECTED` 和 `CONNECTED_CONTROL` 都会触发 `startTunnel()`。这意味着在 ACC-only 或 `ROUTE_TABLE_PENDING` 等尚未真正可 attach 的场景下，也可能过早创建 TUN。**

一句话概括：

> 当前工程的创建时机大方向是对的，但“允许开始建 TUN”的判定还不够严格。

## 3. `mihomo` 官方模型下的合理时机

### 3.1 Android 与 Windows 的本质差异

Windows 上，TUN 创建是 core apply 完整配置后的结果；core 自己创建 Wintun，并自己写系统路由。

Android 上，`mihomo` 官方模型是 inherited-fd：

- 宿主 App 通过 `VpnService.Builder.establish()` 创建 TUN
- 宿主把 fd 交给 `mihomo`
- `mihomo` 通过 `file-descriptor` 消费该 fd

这说明 Android 的 TUN 创建时机，本质上由宿主控制，而不是由 core 自己控制。

### 3.2 为什么不能太早创建

Android 一旦执行 `VpnService.Builder.establish()`：

- 系统会把匹配路由的流量导向该 VPN/TUN
- 如果此时 core 还没准备好消费 fd
- 或 Host 还没 ready
- 或 attach 还会失败

那么结果就是：

- 流量黑洞
- DNS 看起来异常
- 页面打不开
- 用户感知是“VPN 已连上，但流量不通”

所以 Android 上最合理的时机不是“先建 TUN，再慢慢准备数据面”，而是：

1. 用户授权已完成
2. Host 进程已启动
3. 控制面连接已完成到可接管阶段
4. 已经准备马上执行 `sendTunFd()` 和 `/api/host/tun/attach`
5. 此时再 `establish()`

### 3.3 合理时机的工程表达

如果用状态机表达，Android 上最合理的 TUN 创建时机应当接近：

- `CONNECTED_CONTROL`

或者更精确地说：

- “Host 已 ready，且 attach 成功概率已足够高”的状态

而不是：

- `DISCONNECTED`
- `CONNECTING`
- 刚发起 Host connect 还未完成控制面的时候

## 4. 当前工程的实际时序

### 4.1 App 侧当前顺序

当前 Android UI 连接流程在 [AppRootScreen.kt](/d:/workspace/mihomo/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt:382) 到 [AppRootScreen.kt](/d:/workspace/mihomo/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt:476)：

1. `prepareSuspend(activity)`  
   这里只是申请 VPN 权限，还没有创建 TUN。
2. 启动/唤醒 Host
3. 刷新 token、同步 Host 会话
4. 调 `HostConnectApi.connect()`
5. 当 Host 状态是 `CONNECTED` 或 `CONNECTED_CONTROL` 时，进入 `retryAndroidDataplane()`
6. 在 `retryAndroidDataplane()` 中：
   - `UgreenConnectVpn.startTunnel(context)` 创建 TUN
   - `UgreenConnectTunFdTransfer.sendTunFd(...)` 发送 fd
   - `HostTunApi.attach()` 触发 Host/core attach

关键点在 [AppRootScreen.kt](/d:/workspace/mihomo/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt:622) 到 [AppRootScreen.kt](/d:/workspace/mihomo/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt:636)。

### 4.2 Host 侧当前顺序

Host 在 Android 下不会在 connect 阶段直接启用 TUN 数据面，而是先准备控制面。

见 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1990) 到 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:2000)：

- Android 分支会进入 `applyCoreConfigAndroidConnectPhase(cfg)`
- core 保持 idle 配置
- 如果此时还没有 Android fd，则状态设为 `CONNECTED_CONTROL`
- 等待后续 `tun/attach`

这说明当前工程的设计意图非常明确：

- Host connect 阶段先做控制面
- TUN 建立和 attach 在后面单独完成

这和 Android 平台的合理模型是一致的。

## 5. 对当前时机的判断

## 5.1 哪些部分是合理的

当前实现有三点是正确的：

### 第一，`prepareSuspend()` 早于 Host connect 不是问题

`prepareSuspend(activity)` 只是处理系统授权，不是 `establish()`。

所以它虽然发生在 `HostConnectApi.connect()` 之前，但这不等于“提前创建 TUN”。  
这一步不会把系统流量导入 TUN，因此没有黑洞问题。

### 第二，真正的 `establish()` 发生在 Host connect 之后

真正创建 TUN 的动作在 `UgreenConnectVpn.startTunnel(context)` 里，而它只在 Host 已经返回可接受状态后触发。

这比“刚点连接就先 `establish()`”明显更合理。

### 第三，fd 创建后立即 handoff

当前流程不是：

- 建 TUN
- 等很久
- 再 attach

而是：

- 建 TUN
- 立刻 `sendTunFd`
- 立刻 `/tun/attach`

这符合 Android inherited-fd 模式的最佳实践。

## 5.2 哪些地方还不够严谨

当前实现最主要的问题不是“时机完全错误”，而是：

**触发 TUN 创建的 Host 状态判定过宽。**

当前逻辑把下面两个状态都视为可进入 `retryAndroidDataplane()`：

- `CONNECTED`
- `CONNECTED_CONTROL`

见 [AppRootScreen.kt](/d:/workspace/mihomo/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt:433) 到 [AppRootScreen.kt](/d:/workspace/mihomo/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt:441)。

但 Host 侧的 `CONNECTED` 并不总是表示“Android attach 一定能成功”。

### 场景 A：ACC-only 直达 `CONNECTED`

Host 在没有 Links 的情况下会直接进入 `CONNECTED`，见 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1601) 到 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1614)。

这表示：

- 控制面已连
- 但没有 NC Links
- 不一定具备 Android TUN 所需的完整 GLX 数据面

此时如果 App 看到 `CONNECTED` 就立即建 TUN，再去 attach，Host 可能只能生成 `android-tun-stub`，最终 attach 失败。

### 场景 B：`CONNECTED_CONTROL + ROUTE_TABLE_PENDING`

Host 在 ACC 导出 SN 未就绪、或 route table 尚未准备好时，会进入 `CONNECTED_CONTROL` 并等待后续补齐，见 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1617) 到 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1625)、[main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1693) 到 [main.go](/d:/workspace/mihomo/src/UgreenConnectHost/main.go:1715)。

这说明：

- `CONNECTED_CONTROL` 本身也有“可立即 attach”和“只是控制面通了但数据面未 ready”两种子状态

所以单纯用 `CONNECTED_CONTROL` 作为建 TUN 条件，也还是偏粗。

## 5.3 最终判断

综合判断如下：

- **当前工程的 TUN 创建时机不算早。**
- **它已经避免了最差方案：在 Host connect 之前就先 `establish()`。**
- **但它也还没有做到最优，因为现在是用“宽泛的 Host 状态”触发 TUN 创建，而不是用“明确的数据面可 attach 状态”触发。**

所以结论应当写成：

> 当前实现“基本合理，但仍有偏早触发的边界风险”。

## 6. 我认为更合理的判定标准

Android 宿主创建 TUN 的最佳条件，不应是：

- `HostConnectApi.connect()` 返回成功
- 或 Host 状态是 `CONNECTED`
- 或 Host 状态是 `CONNECTED_CONTROL`

而应更接近：

- Host 已 ready 接收 fd
- Host 当前不是 `ROUTE_TABLE_PENDING`
- 当前 attach 不会落入 `android-tun-stub`
- 当前具备完整数据面配置，或至少 attach 成功率足够高

如果现阶段不改 Host API，最实际的表达可以是：

- **继续保持“先 Host connect，再建 TUN”的大顺序不变**
- 但把“何时开始 `startTunnel()`”的条件收紧

## 7. 对当前工程的建议

### 建议 1

保留当前总顺序：

1. VPN 授权
2. Host connect
3. TUN establish
4. fd 传输
5. attach

这个大顺序是对的，不建议改成“点连接就先建立 TUN”。

### 建议 2

收紧 Android 侧建 TUN 的触发条件，不要只看：

- `CONNECTED`
- `CONNECTED_CONTROL`

而要结合 Host 的 `errorCode` / `errorMessage` / 更细状态，避免在这些场景过早建 TUN：

- `ROUTE_TABLE_PENDING`
- ACC-only 无 Links
- attach 预期只会落到 `android-tun-stub`

### 建议 3

如果允许改 Host API，最好新增一个更明确的可判定状态，例如：

- `ANDROID_TUN_ATTACH_READY`

或者增加一个布尔字段，例如：

- `androidTunAttachReady: true|false`

这样 App 就不需要用 `CONNECTED` / `CONNECTED_CONTROL` 去猜测 attach 时机。

## 8. 最终结论

对于 `mihomo` Android 平台，TUN 网卡创建的合理时机应当是：

> **控制面已完成到可立即切入数据面的阶段，再由宿主调用 `VpnService.Builder.establish()`，随后立即把 fd 交给 Host/core。**

对当前工程的判断是：

> **当前 TUN 创建时机总体合理，方向正确，不属于明显过早；但触发条件偏宽，仍存在在 ACC-only 或 route-table 未就绪场景下偏早创建 TUN 的边界风险。**

所以最终评价不是“当前时机错误”，而是：

> **当前方案可用，但还可以更严格、更稳。**
