# mihomo Android TUN / VPN 整体数据流程分析

更新时间：2026-04-30  
适用范围：Android 平台下，宿主 App + `VpnService` + mihomo core 的协同架构

---

## 1. 结论先行

在 Android 平台，**mihomo 可以承接 TUN/VPN 数据面能力，但不能单独创建 Android 的 `VpnService` 服务进程**。

原因不是 mihomo 不支持 TUN，而是 Android 平台权限模型决定：

- `VpnService` 必须由 **Android App 宿主**声明在 Manifest 中并由系统拉起
- 用户授权 VPN 权限，也必须通过 Android Framework 完成
- TUN 设备通常由宿主通过 `VpnService.Builder.establish()` 建立
- mihomo 接收已经建立好的 TUN 文件描述符（fd）或依赖宿主桥接后，负责后续的 **路由、DNS、规则匹配、转发、出站代理**

换句话说：

> Android App 负责“拿系统权限、建立 VPN 外壳”，mihomo 负责“吃到 TUN 流量后把数据转发出去”。

---

## 2. 整体角色划分

Android 侧推荐分层如下：

### 2.1 宿主 App / Host 层

负责：

- 发起 VPN 权限申请
- 启动 `VpnService` / 前台服务
- 建立 TUN 接口
- 获取 TUN 文件描述符（fd）
- 启动 mihomo core 进程 / 库实例
- 把 fd、配置、路由策略、包过滤条件传给 mihomo
- 承载 UI 状态查询、连接按钮、日志展示、会话管理

### 2.2 mihomo Core 层

负责：

- 接收 TUN 输入流量
- 构建 TUN stack
- 执行 DNS 劫持 / DNS 路由
- 根据规则决定直连 / 代理 / 拒绝 / 特殊出站
- 管理代理出站连接
- 处理 TCP / UDP / NAT / ICMP（取决于配置）
- 将处理后的流量从物理网络发出

### 2.3 Android 系统层

负责：

- 提供 `VpnService` 生命周期
- 提供 VPN 权限弹窗与授权
- 为 App 提供 TUN 设备 fd
- 维护底层 VPN 网络栈接入

---

## 3. 代码层面的直接证据

### 3.1 mihomo 支持由外部传入 TUN fd

在 `listener/config/tun.go` 中，TUN 配置包含：

- `FileDescriptor int 'yaml:"file-descriptor" json:"file-descriptor"'`

这说明 TUN 不是必须由 mihomo 自己创建，也支持“**宿主外部传入文件描述符**”的模式。

### 3.2 mihomo 在 TUN 初始化时显式接收 fd

在 `listener/sing_tun/server.go` 中：

- `if options.FileDescriptor > 0 { ... }`
- `tunOptions.FileDescriptor = options.FileDescriptor`

这意味着：

- 如果外部传了 fd，mihomo 会优先按这个 fd 绑定真实 TUN
- 它会尝试从 fd 反查接口名
- 后续基于该 TUN 构建自己的 stack 和数据面处理链路

### 3.3 Android 专用规则在 core 内已存在

在 `listener/sing_tun/server_android.go` 中：

- `//go:build android && !cmfa`
- `tunOptions.BuildAndroidRules(packageManager, l.handler)`

说明 mihomo 在 Android 下不是“完全不懂平台”，而是已经具备：

- Android 专用构建分支
- package / UID 维度的流量选择能力
- 包名解析与 Android 用户空间映射能力

所以它是 **支持 Android TUN 数据面的**，只是 **不直接承担 Framework 级的 `VpnService` 创建职责**。

---

## 4. 整体数据流程

下面按“从用户点击连接到业务流量转发”的完整主线说明。

### 阶段 A：用户发起连接

1. 用户在 Android UI 点击“连接”
2. 宿主 App 检查是否已有 VPN 授权
3. 若未授权，则调用 Android VPN 权限申请流程
4. 用户同意后，宿主启动 `VpnService` / Foreground Service

### 阶段 B：宿主建立 TUN

1. `VpnService.Builder` 配置地址、路由、DNS、MTU
2. 调用 `establish()`
3. Android 系统返回一个 `ParcelFileDescriptor`
4. 宿主提取底层 fd

此时关键点是：

- TUN 是 Android 系统给宿主的
- 不是 mihomo 直接向系统申请出来的

### 阶段 C：宿主启动 mihomo 并注入 fd

1. 宿主组装 mihomo 配置
2. 在 TUN 配置段里写入 `file-descriptor`
3. 启动 mihomo core（独立进程、共享库、JNI 桥接均可）
4. mihomo 在 `listener/sing_tun/server.go` 中读取 `options.FileDescriptor`
5. 使用该 fd 构造 `tun.Options`
6. 调用 `tunNew(tunOptions)` 建立 TUN 处理对象
7. 调用 `tun.NewStack(...)` 启动协议栈

### 阶段 D：流量进入 mihomo TUN 数据面

1. 设备应用流量被路由到 Android VPN TUN
2. TUN 包通过 fd 进入 mihomo
3. mihomo TUN stack 解析 IP / TCP / UDP 数据包
4. 根据配置执行：
   - DNS 劫持
   - 规则匹配
   - 包名 / UID / Android user 过滤
   - 目标地址分类

### 阶段 E：规则决策与出站转发

1. mihomo 根据 rule / proxy group / outbound 选择路径
2. 对 TCP 建立代理连接或直连连接
3. 对 UDP 执行 NAT / 映射 / 转发
4. 将最终流量发往：
   - 直连网络
   - 代理节点
   - 特定 tunnel / wireguard / masque 等出站

### 阶段 F：响应回流

1. 上游响应返回到 mihomo
2. mihomo 将响应包写回 TUN stack
3. Android 系统把这些包交还给目标 App
4. 目标 App 认为自己拿到了正常网络响应

---

## 5. 流程图

## 5.1 控制面流程图

```mermaid
sequenceDiagram
  participant UI as Android UI
  participant Host as Host App / Service
  participant Sys as Android VpnService Framework
  participant Core as mihomo Core

  UI->>Host: 点击连接
  Host->>Sys: 请求 VPN 权限
  Sys-->>Host: 用户授权结果
  Host->>Sys: 启动 VpnService + establish()
  Sys-->>Host: 返回 TUN ParcelFileDescriptor
  Host->>Core: 启动 mihomo + 注入 file-descriptor
  Core-->>Host: TUN listener / stack ready
  Host-->>UI: 连接成功，进入运行态
```

## 5.2 数据面流程图

```mermaid
flowchart LR
  A[App 流量] --> B[Android VPN / TUN]
  B --> C[宿主提供的 TUN fd]
  C --> D[mihomo sing_tun listener]
  D --> E[TUN Stack]
  E --> F[DNS 劫持 / 包名UID规则 / 路由规则]
  F --> G{出站决策}
  G -->|DIRECT| H[直连网络]
  G -->|PROXY| I[代理节点]
  G -->|SPECIAL TUNNEL| J[WG / Masque / 其他出站]
  H --> K[响应返回]
  I --> K
  J --> K
  K --> E
  E --> B
  B --> L[目标 App 收到响应]
```

## 5.3 职责边界图

```mermaid
flowchart TB
  subgraph Android_System[Android System]
    S1[VpnService 生命周期]
    S2[VPN 权限]
    S3[TUN fd 提供]
  end

  subgraph Host_App[Host App]
    H1[UI / 状态管理]
    H2[启动前台服务]
    H3[调用 establish]
    H4[把 fd 与配置交给 mihomo]
  end

  subgraph Mihomo_Core[mihomo Core]
    M1[TUN 接入]
    M2[DNS / 规则 / 路由]
    M3[TCP / UDP 转发]
    M4[代理出站]
  end

  Host_App --> Android_System
  Android_System --> Host_App
  Host_App --> Mihomo_Core
```

---

## 6. 关键配置项含义

结合 `listener/config/tun.go`，Android 场景重点关注：

- `enable`: 是否启用 TUN
- `stack`: TUN 协议栈类型
- `dns-hijack`: DNS 劫持入口
- `auto-route`: 是否自动路由
- `auto-detect-interface`: 是否自动识别默认出口接口
- `include-uid` / `exclude-uid`: 按 UID 过滤
- `include-android-user`: 按 Android user 过滤
- `include-package` / `exclude-package`: 按包名过滤
- `file-descriptor`: 宿主注入的 TUN fd

其中 Android 最关键的是：

> `file-descriptor` 是“宿主把 Android VPN 建好的 TUN 交给 mihomo”的接缝点。

---

## 7. 不能误解的点

### 7.1 “支持 Android TUN” ≠ “能自己创建 Android VpnService”

mihomo 现在的能力边界是：

- **能使用 TUN**
- **能处理 Android 平台下的包过滤与转发**
- **不能脱离宿主 App，独立向 Android Framework 申请并创建 VpnService**

### 7.2 `file-descriptor` 设计本身就说明它依赖宿主提供入口

如果 core 完全自己包办 Android VPN 外壳，就不需要如此显式地暴露 `file-descriptor` 配置。

该设计恰恰说明：

- 平台壳层负责建 TUN
- core 负责消费 TUN

### 7.3 Android14+ 对网络监控更敏感

`listener/sing_tun/server.go` 中已有注释：

- `don't start NetworkUpdateMonitor because netlink banned by google on Android14+`

说明 Android 平台上的网络接口探测、默认路由感知等逻辑，也必须受系统限制影响，宿主层经常需要更多配合。

---

## 8. 推荐落地架构

如果要做 Android 客户端，建议采用：

### 方案 A：宿主 App + 独立 mihomo 进程

链路：

`Android App -> VpnService -> 建 TUN -> fd -> mihomo 进程`

优点：

- 宿主与 core 解耦较清晰
- 便于做热重启、崩溃隔离

缺点：

- 进程通信更复杂
- fd 传递、生命周期管理更麻烦

### 方案 B：宿主 App + JNI / c-shared 嵌入 core

链路：

`Android App -> VpnService -> fd -> JNI bridge -> mihomo core library`

优点：

- 调用链更短
- fd 传递更直接

缺点：

- 崩溃隔离差
- Android / JNI 封装成本更高

---

## 9. 一句话总结

一句话概括整个 Android 数据流：

> **Android 宿主 App 先通过 `VpnService` 向系统拿到 TUN fd，再把这个 fd 交给 mihomo；mihomo 基于该 fd 构建 TUN stack，完成 DNS、规则匹配、代理转发和回包。**

再强调一次最终判断：

- **可以开启 TUN / VPN 数据面：可以**
- **能否由 mihomo 自己创建 Android `VpnService` 进程：不可以，必须宿主配合**
