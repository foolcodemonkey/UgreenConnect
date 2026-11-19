# mihomo Android 与 Windows 平台 TUN 流量拦截流程对比

## 1. 结论先行

对于 GitHub 上的 `mihomo` 而言，Android 和 Windows 都支持 TUN 模式，但两端的“流量进入 TUN”的实现责任并不一样。

- Windows 侧：`mihomo` 自己创建 TUN 网卡，自己配置地址、DNS、路由和相关防泄漏规则，直接接管系统流量入口。
- Android 侧：`mihomo` 只能消费已经建立好的 TUN fd，真正向系统申请 VPN 权限、创建 `VpnService`、建立 TUN 的动作必须由宿主 App 完成。

所以两端虽然最终都会把 IP 包交给 `mihomo` 做规则匹配和代理转发，但工程边界完全不同：

- Windows 偏“核心自己接管网络”
- Android 偏“宿主协同 + 核心处理数据面”

## 2. 一张表看懂核心差异

| 维度 | Android | Windows |
|---|---|---|
| TUN 创建者 | 宿主 App 的 `VpnService` | `mihomo` 通过 `Wintun` 创建 |
| 系统授权 | 必须经过 Android VPN 授权流程 | 通常依赖管理员权限和驱动能力 |
| `mihomo` 拿到的对象 | 已建立好的 TUN 文件描述符 fd | 自己创建的 TUN adapter/session |
| 流量导入 TUN 的方式 | `VpnService.Builder` 配地址、路由、DNS 后 `establish()` | `mihomo` 自己设置 IP、DNS、route、metric |
| `auto-route` 的本质 | 更偏宿主 VPN 路由接管 | 真正改 Windows 路由表 |
| DNS 接管方式 | 依赖 VPN 路由和 DNS 劫持；受系统 Private DNS 等机制影响 | 依赖网卡 DNS、路由和 `strict-route` 下的 WFP 防泄漏规则 |
| App 维度控制 | 可按 package / Android user 控制 | 没有 Android package 语义 |
| 架构重点 | `VpnService` 生命周期、前台服务、fd 传递 | Wintun、路由切换、DNS、防火墙/WFP |

## 3. Android 平台的数据路径

### 3.1 总体流程

Android 上不是 `mihomo` 自己去“申请并创建 VPN”，而是宿主 App 先完成系统侧动作：

1. 宿主 App 请求 Android VPN 权限
2. 启动 `VpnService`
3. 通过 `VpnService.Builder` 配置：
   - TUN 地址
   - 路由
   - DNS
   - MTU
4. 调用 `establish()`
5. Android Framework 返回 `ParcelFileDescriptor`
6. 宿主提取底层 fd
7. 宿主把 fd 交给 `mihomo`
8. `mihomo` 基于该 fd 读取入站 IP 包、做规则匹配、代理转发、回包

### 3.2 Android 侧的职责边界

Android 上真正负责“把系统流量送进 TUN”的是 `VpnService`，不是 `mihomo` 本体。

`mihomo` 在 Android 上更像一个 TUN 数据面引擎，负责：

- 读取 TUN fd 中的原始 IP 包
- 做 DNS 劫持和解析策略处理
- 做规则匹配
- 连接对应 outbound
- 把回包写回 TUN fd

但它不能脱离宿主 App，自己完成这些系统级动作：

- 在 Manifest 中声明 `VpnService`
- 弹出系统 VPN 授权
- 调 `VpnService.Builder.establish()` 建 TUN

### 3.3 `mihomo` 在 Android 代码路径中的体现

Android 侧在你当前仓库的实现里也明确体现了这个边界。

`[tun_fd_android.go](/d:/workspace/mihomo/src/UgreenConnectHost/tun_fd_android.go:414)` 里有一条关键注释：

```go
// auto-route off: routing is done by Android VpnService; core only reads/writes the TUN fd.
```

这句话已经把 Android 侧模型说透了：

- 路由接管由 `VpnService` 做
- `mihomo core` 只负责读写 TUN fd

另外在 `[ctrl_plane.go](/d:/workspace/mihomo/src/UgreenConnectHost/ctrl_plane.go:902)` 到 `[ctrl_plane.go](/d:/workspace/mihomo/src/UgreenConnectHost/ctrl_plane.go:906)` 的配置拼装逻辑里，Android inherited fd 模式下也会直接写入：

```yaml
file-descriptor: <fd>
auto-route: false
strict-route: false
auto-detect-interface: false
```

这说明 Android inherited fd 模式下，核心不再假设自己拥有桌面平台那套自动路由能力。

### 3.4 Android 特有的规则能力

Android 侧还会带来桌面平台没有的规则维度，例如：

- `include-android-user`
- `include-package`
- `exclude-package`

但要注意，在 inherited fd 模式下，某些基于包管理器的扩展逻辑会被弱化或跳过，因为核心子进程并不一定具备完整读取 Android 包信息的条件。

## 4. Windows 平台的数据路径

### 4.1 总体流程

Windows 上的路径更直接，`mihomo` 基本可以自己完成 TUN 接管：

1. `mihomo` 调用 `Wintun` 创建虚拟网卡
2. 启动 session，拿到 packet 收发能力
3. 设置 TUN 网卡地址、MTU、DNS
4. 如开启 `auto-route`，向系统路由表写入要劫持的路由
5. 如开启 `strict-route`，再加 WFP 规则降低泄漏风险
6. 系统流量被导入 Wintun
7. `mihomo` 读取 IP 包并继续做规则匹配和代理转发

### 4.2 `Wintun` 创建与初始化

`[tun_windows.go](/d:/workspace/mihomo/src/UgreenConnectCore/third_party/sing-tun/tun_windows.go:41)` 到 `[tun_windows.go](/d:/workspace/mihomo/src/UgreenConnectCore/third_party/sing-tun/tun_windows.go:65)` 展示了 Windows 侧典型入口：

```go
adapter, err := wintun.CreateAdapter(...)
session, err := adapter.StartSession(...)
err = nativeTun.configure()
```

也就是说：

- TUN 设备由核心自己创建
- 不需要宿主额外先去申请一个系统级 VPN 对象
- 核心自己拿到这个设备的读写会话

### 4.3 地址、DNS、路由配置

在 `[tun_windows.go](/d:/workspace/mihomo/src/UgreenConnectCore/third_party/sing-tun/tun_windows.go:68)` 之后，Windows 侧会直接：

- 给 TUN 网卡设置 IPv4/IPv6 地址
- 设置 DNS server
- 关闭自动 metric，必要时把 metric 压低
- 根据 `BuildAutoRouteRanges(false)` 生成的路由范围写入系统路由表

这说明 Windows 的 `auto-route` 不是抽象概念，而是实际写 OS routing table。

### 4.4 `strict-route` 与 WFP

在 `[tun_windows.go](/d:/workspace/mihomo/src/UgreenConnectCore/third_party/sing-tun/tun_windows.go:180)` 之后，代码会打开 Windows Filtering Platform：

- 创建动态 WFP session
- 创建 sublayer
- 给当前进程加 permit 规则
- 给指定接口加 allow 规则
- 对某些 DNS/出站路径加 block 或保护规则

这一步的目的不是“让流量进入 TUN”，而是“在流量已经由路由导入 TUN 的前提下，进一步防止绕过 TUN 造成泄漏”。

## 5. 两端最本质的不通点

## 5.1 权限模型不通

Android 把 VPN 视作 Framework 资源：

- 必须有宿主 App
- 必须有 `VpnService`
- 必须经过用户授权

Windows 不要求这一层 Framework VPN 对象，程序可以直接借助驱动和系统 API 完成 TUN 接管。

## 5.2 流量入口归属不通

Android：

- 流量入口由宿主 `VpnService` 持有
- `mihomo` 只是接手 fd 后处理数据面

Windows：

- 流量入口由 `mihomo` 自己通过 `Wintun + route` 建起来

## 5.3 路由接管方式不通

Android：

- 常见是 `VpnService.Builder.addRoute()` / `addDnsServer()` 这一套系统 VPN 语义
- inherited fd 模式下，核心通常不做桌面那套 `auto-route`

Windows：

- 核心直接写网卡地址、DNS、路由和接口 metric
- `auto-route` 是实打实的系统路由表修改

## 5.4 应用级隔离能力不通

Android：

- 天然适合做按应用、按 Android user 的 VPN 纳管

Windows：

- 没有 Android package/user 级别能力
- 更偏向按接口、路由、进程保护规则做控制

## 5.5 DNS 泄漏治理方式不通

Android：

- 受系统 DNS 栈、Private DNS、宿主 VPN 配置完整性影响更大

Windows：

- 依赖接口 DNS、路由和 WFP 保护
- `strict-route` 的意义更偏“减少绕过代理的非预期解析路径”

## 6. 典型时序对比

### 6.1 Android

```text
User
  -> Host App
  -> Android VpnService
  -> establish() returns TUN fd
  -> Host passes fd to mihomo
  -> mihomo reads packets from fd
  -> rule match / dns / outbound
  -> mihomo writes response packets back to fd
```

### 6.2 Windows

```text
mihomo
  -> Create Wintun adapter
  -> Start Wintun session
  -> Configure IP / DNS / MTU
  -> Add routes / adjust metric
  -> Optional WFP strict-route rules
  -> System traffic enters Wintun
  -> mihomo reads packets
  -> rule match / dns / outbound
  -> mihomo writes packets back to Wintun
```

## 7. 对客户端实现的含义

如果你以后要基于 `mihomo` 做客户端，两端的开发重点应该拆开看。

### 7.1 Android 重点

- `VpnService` 生命周期管理
- 前台服务与系统保活
- fd 传递与重建
- 断线后重新 attach
- Android 系统限制适配
- App/package 范围控制

### 7.2 Windows 重点

- Wintun 驱动初始化
- TUN 网卡配置
- 路由切换与回滚
- DNS 设置与刷新
- `strict-route`/WFP 防泄漏
- 管理员权限与服务化部署

## 8. 最终判断

“Android 版 mihomo 和 Windows 版 mihomo 都是 TUN 模式”这句话成立，但只能说明二者最后都在处理 TUN 中的 IP 包。

如果问题是“利用 TUN 网卡拦截流量的流程有啥不通”，那么最准确的答案是：

- Windows 是 `mihomo` 自己创建并接管 TUN 入口
- Android 是宿主 App 先通过 `VpnService` 从系统拿到 TUN，再把 fd 交给 `mihomo`

所以：

- Windows 是“核心自己接管网络”
- Android 是“宿主负责系统接入，核心负责数据面处理”

这就是两端流程上最本质的不通点。

## 9. 参考

- `mihomo` TUN 文档  
  https://wiki.metacubex.one/config/inbound/tun/
- `mihomo` Android TUN 相关实现  
  https://github.com/MetaCubeX/mihomo/blob/Alpha/listener/sing_tun/server_android.go
- `mihomo` 通用 TUN 监听实现  
  https://github.com/MetaCubeX/mihomo/blob/Alpha/listener/sing_tun/server.go
- `sing-tun` Windows TUN 实现（由 `mihomo` 引入）  
  https://github.com/MetaCubeX/mihomo/blob/Alpha/listener/sing_tun/../../third_party/sing-tun/tun_windows.go
