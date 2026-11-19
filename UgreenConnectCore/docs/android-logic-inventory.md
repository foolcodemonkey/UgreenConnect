# UgreenConnect Android 相关逻辑盘点

更新时间：2026-05-26
适用范围：`D:\workspace\20260522\UgreenConnect\src`

## 1. 结论

当前仓库中已经存在比较完整的 Android 侧接入骨架，但这套能力主要集中在 Go 侧的 `Host` 和 `Core`：

- `UgreenConnectHost` 负责接收 Android `VpnService` 传来的 TUN fd，并把它挂接到 core
- `UgreenConnectCore` 负责消费这个 fd，承接 TUN 数据面、DNS、规则匹配、Raw-IP 转发
- `third_party/sing-tun` 已带有 Android 专用的包名/UID 规则、VPN 监控和 Linux/Android TUN 适配
- 仓库里还包含 Android 打包脚本、资源同步脚本和专门的 Android runbook

但当前 `src` 目录下没有完整的 Android App 工程代码：

- 未发现 `*.kt`
- 未发现 `*.java`
- 未发现 `AndroidManifest.xml`

这说明当前代码库更像是“Android 宿主可接入的底层能力仓库”，而不是“已经包含 Android App 宿主本体”的单体工程。

## 2. 统计总览

按“显式 Android 文件名、Android build tag、Android 专用脚本/文档”统计，当前至少有以下几类 Android 相关内容：

### 2.1 显式 Android 文件/脚本/文档

1. `build-android-arm64.sh`
2. `sync-android-assets.sh`
3. `UgreenConnectHost/tun_fd_android.go`
4. `UgreenConnectHost/tun_fd_stub.go`
5. `UgreenConnectMQTT/config.android.example.json`
6. `UgreenConnectCore/listener/sing_tun/server_android.go`
7. `UgreenConnectCore/listener/sing_tun/server_notandroid.go`
8. `UgreenConnectCore/third_party/sing-tun/packages_android.go`
9. `UgreenConnectCore/third_party/sing-tun/monitor_android.go`
10. `UgreenConnectCore/third_party/sing-tun/packages_stub.go`
11. `UgreenConnectCore/hub/route/patch_android.go`
12. `UgreenConnectCore/dns/patch_android.go`
13. `UgreenConnectCore/android_tz.go`
14. `UgreenConnectCore/docs/android-three-process-minimal-runbook.md`
15. `UgreenConnectCore/docs/android-mihomo-tun-vpn-dataflow.md`

### 2.2 含 Android 关键分支的核心文件

1. `UgreenConnectHost/main.go`
2. `UgreenConnectHost/platform_overrides.go`
3. `UgreenConnectHost/child_env.go`
4. `UgreenConnectHost/ctrl_plane.go`
5. `UgreenConnectHost/http_outbound.go`
6. `UgreenConnectCore/listener/sing_tun/server.go`
7. `UgreenConnectCore/listener/config/tun.go`
8. `UgreenConnectCore/listener/inbound/tun.go`
9. `UgreenConnectCore/config/config.go`
10. `UgreenConnectCore/hub/route/configs.go`
11. `UgreenConnectCore/tunnel/rawip.go`
12. `UgreenConnectCore/tunnel/tunnel.go`
13. `UgreenConnectCore/component/process/process_linux.go`
14. `UgreenConnectCore/rules/common/uid.go`
15. `UgreenConnectCore/third_party/sing-tun/tun.go`
16. `UgreenConnectCore/third_party/sing-tun/tun_rules.go`
17. `UgreenConnectCore/third_party/sing-tun/tun_linux.go`
18. `UgreenConnectCore/third_party/sing-tun/redirect_linux.go`
19. `UgreenConnectCore/third_party/sing-tun/redirect_iptables.go`
20. `UgreenConnectCore/third_party/sing-tun/monitor_shared.go`
21. `UgreenConnectCore/third_party/sing-tun/monitor.go`

## 3. 架构角色划分

当前 Android 接入方案的职责边界非常明确：

### 3.1 Android 宿主 App

宿主 App 预计负责：

- 启动 `VpnService`
- 通过 `VpnService.Builder.establish()` 获取 TUN fd
- 把 fd 通过 unix socket 或其它 IPC 方式传给 `UgreenConnectHost`
- 调用 Host API 触发 `/api/host/tun/attach`
- 承担 UI、前台服务、权限申请、生命周期管理

注意：上述宿主 App 代码不在本仓库 `src` 目录内。

### 3.2 UgreenConnectHost

`UgreenConnectHost` 在 Android 架构中扮演“进程编排器 + Android TUN 挂接控制面”的角色：

- 接收宿主传来的 TUN fd
- 保存 fd 并通过 `ExtraFiles` 传给 core
- 根据 Android 场景渲染专用 core 配置
- 区分“控制面已连通但数据面尚未挂接”和“完整数据面已可用”两个阶段
- 提供 TUN attach/detach/status 的 HTTP API

### 3.3 UgreenConnectCore

`UgreenConnectCore` 在 Android 架构中扮演“数据面”的角色：

- 读取宿主传入的 TUN fd
- 建立 `system` TUN stack
- 劫持 DNS
- 执行规则匹配
- 进行 Raw-IP 出站选择和写回
- 在非 `cmfa` 场景下支持 Android 包名/UID 规则

### 3.4 third_party/sing-tun

`third_party/sing-tun` 是 Android TUN 能力的底层平台适配层：

- 适配 Android/Linux TUN 设备
- 处理 Android 默认网络和 VPN 状态变化
- 将包名映射为 UID 规则
- 在 Android 环境下处理 iptables/netlink/mark 相关逻辑

## 4. Host 侧 Android 逻辑

## 4.1 TUN fd 接收与挂接

关键文件：`UgreenConnectHost/tun_fd_android.go`

已实现的能力：

- Android build tag：仅 Android 构建时启用
- 在 runtime 目录创建 `tun-fd.sock`
- 通过 `SCM_RIGHTS` 从 unix socket 收取 TUN fd
- 将收到的 fd 保存到 `supervisor.androidTunFD`
- 把 fd 封装为 `os.File`，后续通过 `cmd.ExtraFiles` 传给 core

核心约定：

- Host 内部固定把 Android 继承 TUN fd 映射到子进程 fd `3`
- `file-descriptor: 3` 会被写进 core YAML

## 4.2 Android 专用 Host API

关键文件：`UgreenConnectHost/main.go`、`UgreenConnectHost/tun_fd_android.go`

已暴露接口：

- `/api/host/tun/attach`
- `/api/host/tun/detach`
- `/api/host/tun/status`

非 Android 构建下，`UgreenConnectHost/tun_fd_stub.go` 会返回 not implemented。

## 4.3 Android 启动参数覆盖

关键文件：`UgreenConnectHost/platform_overrides.go`

已实现的能力：

- 从 `UGREENCONNECT_BOOTSTRAP_FILE` 读取 Android bootstrap JSON
- 支持通过环境变量覆盖以下路径或参数：
  - `UGREENCONNECT_CORE_BIN`
  - `UGREENCONNECT_MQTT_BIN`
  - `UGREENCONNECT_HOME_DIR`
  - `UGREENCONNECT_RUNTIME_DIR`
  - `UGREENCONNECT_LOG_DIR`
  - `UGREENCONNECT_CONFIG_PATH`
  - `UGREENCONNECT_MQTT_CONFIG`
  - `UGREENCONNECT_HOST_API_SECRET`
  - `UGREENCONNECT_BUSINESS_API_BASE_URL`
  - `UGREENCONNECT_CTRL_API_BASE_URL`

这部分说明 Host 预期被 Android 宿主以“外部注参”的方式拉起。

## 4.4 Android 子进程环境修正

关键文件：`UgreenConnectHost/child_env.go`

已实现的能力：

- 给 core/mqtt 子进程补齐 `HOME`
- 设置 `CLASH_HOME_DIR`
- 给 core 设置 `CLASH_CONFIG_FILE`
- 给 mqtt 子进程设置 `UGREENCONNECT_MQTT_CONFIG`

代码注释中已明确说明：Android 上 linker 可能不会像桌面平台一样可靠传递 CLI 参数，因此这里改为环境变量兜底。

## 4.5 Android 两阶段连接模型

关键文件：`UgreenConnectHost/main.go`

已实现的行为：

- Android `connect` 阶段并不直接下发桌面版 tun 配置
- 在 `applyCoreConfigAndroidConnectPhase()` 中先写入 idle core 配置
- core 可以先以“控制面可用、数据面待 attach”的方式启动
- 等宿主侧 `VpnService` fd 就绪后，再由 `/tun/attach` 触发完整数据面重启

这和 Windows 桌面模式是显著不同的。

## 4.6 Android 专用 core YAML 渲染

关键文件：`UgreenConnectHost/ctrl_plane.go`

当 `androidInheritedTunFD > 0` 时，Host 会生成 Android 版 tun 配置：

- `stack: system`
- `file-descriptor: 3`
- `auto-route: false`
- `auto-detect-interface: false`
- `strict-route: false`
- `inet4-address: 172.19.0.1/30`
- `inet6-address: []`
- `dns-hijack: any:53`
- `icmp-mode: proxy`
- Android 下 `dnsPrimary` 和 `dnsFallback` 默认改为国内公共 DNS

这说明 Android 模式中，路由归 `VpnService`，core 只负责消费 fd 和转发。

## 4.7 Android attach 的 stub 降级与 bootstrap

关键文件：`UgreenConnectHost/tun_fd_android.go`

已实现的能力：

- 若控制面尚无完整 GLX 链路或本地 NEL 信息，Host 会先生成 `android-tun-stub`
- `android-tun-stub` 是一个最小可运行配置，规则默认 `MATCH,DIRECT`
- 后台会持续尝试刷新 acceleration links 和 local NEL
- 一旦完整数据面条件具备，再自动重启 core 切换到真正的 Android TUN 数据面配置

这部分是当前 Android 接入里最有工程化价值的一段逻辑。

## 4.8 Android HTTP 出站兜底

关键文件：`UgreenConnectHost/http_outbound.go`

已实现的能力：

- Android 分支下使用专门的 DNS dial 逻辑
- 对业务 HTTP 请求提供 Android DNS fallback

说明作者已经考虑到 Android 上解析链路与桌面平台不完全一致。

## 5. Core 侧 Android 逻辑

## 5.1 TUN 配置支持 Android 字段

关键文件：

- `UgreenConnectCore/listener/config/tun.go`
- `UgreenConnectCore/listener/inbound/tun.go`
- `UgreenConnectCore/config/config.go`
- `UgreenConnectCore/hub/route/configs.go`

已支持的 Android 相关配置字段：

- `include-android-user`
- `include-package`
- `exclude-package`
- `file-descriptor`

这意味着 core 的配置模型本身就是为 Android 场景留过扩展的。

## 5.2 Android 继承 fd 模式

关键文件：`UgreenConnectCore/listener/sing_tun/server.go`

已实现的行为：

- 当 `options.FileDescriptor > 0` 时，core 优先使用外部传入的 TUN fd
- Android inherited fd 模式下会禁用桌面那套 auto-route/netlink 假设
- 若传入 fd 且配置了 IPv6 地址，会主动丢弃 IPv6 地址配置

这和 Host 侧的 Android 渲染逻辑是一致的。

## 5.3 Android 包名/UID 规则

关键文件：

- `UgreenConnectCore/listener/sing_tun/server_android.go`
- `UgreenConnectCore/third_party/sing-tun/tun_rules.go`
- `UgreenConnectCore/third_party/sing-tun/packages_android.go`

已实现的能力：

- 通过 `/data/system/packages.xml` 建立包名和 UID 的映射
- 支持 `include-package`
- 支持 `exclude-package`
- 支持 `include-android-user`
- 最终转换成 `IncludeUID` / `ExcludeUID` 规则

限制也写得很清楚：

- Android 子进程若只是吃宿主传来的 TUN fd，通常没有权限读取 `/data/system/packages.xml`
- 这种情况下 `buildAndroidRules()` 会直接跳过包规则构建

也就是说：

- “Android 规则能力”在代码里存在
- 但“进程隔离后的实际权限”会限制这一能力是否真正可用

## 5.4 Android 默认网络/VPN 监控

关键文件：

- `UgreenConnectCore/third_party/sing-tun/monitor_android.go`
- `UgreenConnectCore/third_party/sing-tun/monitor_shared.go`
- `UgreenConnectCore/listener/sing_tun/server.go`

已实现的能力：

- 检测 Android VPN 是否启用
- 识别默认网络表
- 支持 `OverrideAndroidVPN`
- 当系统 VPN 状态变化时触发默认接口更新

这部分是 Android 平台网络切换时保持连通性的基础设施。

## 5.5 Android TUN 地址识别

关键文件：`UgreenConnectCore/tunnel/rawip.go`

已实现的行为：

- 内置 `172.19.0.0/16` 的 Android VPN TUN 前缀识别
- 用于识别 Android `VpnService` 侧送来的 TUN 数据包形态
- 配合 inbound raw-ip 包归一化、方向修正、写回注入使用

这说明 Raw-IP 数据面不是简单“平台无关”，而是已经包含 Android TUN 形态的专项兼容。

## 5.6 Android 进程/包名识别

关键文件：

- `UgreenConnectCore/tunnel/tunnel.go`
- `UgreenConnectCore/component/process/process_linux.go`
- `UgreenConnectCore/rules/common/uid.go`

已实现的能力：

- 在规则匹配链路里尝试解析 Android package name
- Android 和 Linux 共用 UID 规则基础设施

## 5.7 CMFA 专用 Android 补丁

关键文件：

- `UgreenConnectCore/hub/route/patch_android.go`
- `UgreenConnectCore/dns/patch_android.go`

已实现的行为：

- `android && cmfa` 下启用 embed mode
- Android + cmfa 场景下对系统 DNS 刷新逻辑做了独立分支

这表明 Android 构建并不只是“GOOS=android”，还考虑了 `cmfa` 这个构建维度。

## 6. third_party/sing-tun 的 Android 能力

## 6.1 Linux/Android TUN 设备适配

关键文件：

- `UgreenConnectCore/third_party/sing-tun/tun_linux.go`
- `UgreenConnectCore/third_party/sing-tun/tun.go`

已实现的能力：

- 支持 Linux/Android 的 TUN 打开和配置
- 识别 Android 上的 `/dev/tun`
- 支持通过 `FileDescriptor` 直接接管已有 TUN fd

## 6.2 Android 包管理解析

关键文件：`UgreenConnectCore/third_party/sing-tun/packages_android.go`

已实现的能力：

- 读取 `/data/system/packages.xml`
- 监听该文件变化
- 维护：
  - `package -> uid`
  - `shared package -> uid`
  - `uid -> package`

## 6.3 Android 规则展开

关键文件：`UgreenConnectCore/third_party/sing-tun/tun_rules.go`

已实现的能力：

- 按 `include-android-user` 计算用户空间范围
- 将 `include-package` 和 `exclude-package` 展开成 UID 区间
- 支持 Android 多用户空间模型

## 6.4 Android 路由/mark 处理

关键文件：

- `UgreenConnectCore/third_party/sing-tun/tun_linux.go`
- `UgreenConnectCore/third_party/sing-tun/redirect_linux.go`
- `UgreenConnectCore/third_party/sing-tun/redirect_iptables.go`

已实现的能力：

- Android 场景下使用 Linux 路由和 mark 逻辑的分支
- 区分 Android 上的 iptables/nftables 能力
- 有 `androidSu` 相关处理
- 存在 Android VPN 保护标记 `0x20000` 的逻辑

这部分更多是底层平台适配，当前 Host 的 fd-based Android 方案并不一定全部依赖这里，但它们说明底层库本身是懂 Android 的。

## 7. 构建与交付脚本

## 7.1 Android arm64 构建脚本

关键文件：`build-android-arm64.sh`

已实现的能力：

- 设置 `GOOS=android`
- 设置 `GOARCH=arm64`
- 构建：
  - `mihomo`
  - `mihomo-host`
  - `mihomo-mqtt-gateway`
- core 使用 `with_gvisor,cmfa` build tags
- 输出 Android process-mode 包

## 7.2 Android 资源同步脚本

关键文件：`sync-android-assets.sh`

已实现的能力：

- 将构建结果同步到 Android Studio App 目录
- 同步 runtime 配置到 `assets`
- 将 Go 二进制改名为 `.so` 放进 `jniLibs/arm64-v8a`
- 把 ELF `ET_EXEC` 改写为 `ET_DYN`

这说明作者的预期交付方式是：

- Go 产物作为 Android App 私有目录内的本地可执行或伪 so 产物
- 再由 Android 宿主负责启动这些进程

## 8. 当前缺口

虽然 Android 相关逻辑已经很多，但当前仓库仍然缺少几个关键部分：

### 8.1 缺少 Android App 宿主工程

当前未发现：

- `AndroidManifest.xml`
- `VpnService` 实现类
- Kotlin/Java 代码
- JNI/AIDL/IPC 桥接代码

这意味着：

- Go 侧已准备好
- Android 宿主侧并未纳入本仓库

### 8.2 包名规则存在权限前提

`server_android.go` 已明确说明：

- 子进程 core 在继承 fd 模式下通常无权读取 `/data/system/packages.xml`
- 因此 `include-package` / `exclude-package` 虽有实现，但未必能在当前进程架构中直接生效

### 8.3 Android attach 仍依赖完整数据面条件

Host 代码显示：

- 若没有完整 `Links`
- 若没有 local NEL
- 或 GLX 数据面未准备好

则 Android TUN attach 会退化到 stub 模式，数据面不完整。

## 9. 最终判断

如果只问“仓库里有没有 Android 逻辑”，答案是：

- 有，而且不少
- 已经覆盖了 Host、Core、底层 TUN 适配、构建脚本、运行文档

如果问“仓库里是不是已经有完整 Android 产品工程”，答案是：

- 不是
- 当前仓库更像 Android 宿主可对接的底层运行时
- 真正的 Android App 宿主工程大概率在别的仓库，或者尚未并入

## 10. 建议后续动作

若要继续推进 Android 版本，优先级建议如下：

1. 明确 Android 宿主工程的位置，确认是否已有 `VpnService`
2. 对齐宿主到 Host 的 fd 传递协议，确认 unix socket 方案是否定稿
3. 验证 Android attach 全链路是否能拿到完整 `Links + local NEL`
4. 确认包名规则是否需要由宿主预先展开成 UID，再下发给 core
5. 补一份“Android 宿主 App -> Host -> Core”时序图，便于联调
