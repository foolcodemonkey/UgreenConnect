## Why

Flow-over-L3 的第一轮拷贝优化已经消除了 gVisor PacketBuffer 提前展平和 GLX frame 二次复制。2026-07-17 实机快照显示：

- `packetViewWrites == outboundPackets == 23285`
- `copyFallbacks=0`、`txPacketViewFallbacks=0`
- GLX frame pool 命中率约 99.88%
- `queueDrops=0`、`writeErrors=0`、`oooRx=0`、`dropRx=0`
- 池化 PacketView frame 微基准为 `84.62-93.86 ns/op`、`0 B/op`、`0 allocs/op`

因此，继续优化的重点已经从 frame allocation 转移到日志 I/O、逐包锁、GLX 回包注入复制，以及 TCP Relay/第二个 gVisor netstack。当前 Windows 日志仍默认开启 debug；一次运行日志中约有 118462 条 DEBUG、文件接近 20 MB。大量控制帧、BFD 和周期统计日志会产生不必要的格式化、锁竞争与磁盘 I/O。

现有日志开关由运行目录中的 `ugreenconnect-logging.json` 提供 `debugEnabled`。它只能表达 debug/info 两档，还增加一个运行时 JSON 文件，与现有 `HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect` 机器级安装配置契约重复。Release 安装也没有稳定地把正式环境默认设置为 info。

本 change 建立一个 Windows 注册表日志级别契约，并在真实 profile 证据约束下继续优化 Flow-L3。目标是降低正式版 CPU、GC、锁等待和日志 I/O，同时保持 NC、GLX wire、route40、BFD、mihomo rules、单 NC 多逻辑出口以及现有 Flow 语义不变。

## What Changes

### 1. Add a machine-level Windows log-level contract

使用现有 UgreenConnect 注册表键：

```text
HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect
  LogLevel    REG_SZ
```

支持的规范值为 `debug`、`info`、`warning`、`error`、`silent`，读取时大小写不敏感，并接受 `warn` 作为 `warning` 的兼容别名。

Windows Host 每次进程启动时读取该值，并将同一有效级别用于：

- Host `slog`
- embedded MQTT gateway 日志过滤
- Host 生成的 Core YAML `log-level`
- idle、bootstrap、reload 和最终业务配置

注册表缺失、读取失败或值非法时回退 `debug`，并记录一次明确诊断。修改注册表后通过重启 Host 服务生效，本 change 不实现运行中热切换。

### 2. Make Release installer default to info without overwriting diagnostics

Release 安装器的 `DefaultLogLevel` 必须为 `info`。首次安装或旧版本升级且 `LogLevel` 不存在时写入 `info`；升级、修复安装不得覆盖已存在的人工选择。

开发者直接运行未安装二进制、测试环境缺失注册表、或显式构建 debug 安装包时仍可使用 `debug`。打包脚本必须显式传递 Release 默认值，避免依赖隐藏的脚本状态。

### 3. Retire the Windows logging JSON

Windows 不再创建或读取 `ugreenconnect-logging.json`。成功解析注册表后，可以删除由旧版本自动生成的该文件。安装包不再打包它。

非 Windows 平台保留现有文件配置行为，本 change 不改变 Android/Linux 日志配置来源。

### 4. Reduce disabled and repetitive logging cost

- Host/Core 在级别未启用时不得先执行昂贵字符串格式化或 payload dump。
- 高频成功日志必须采样或降到 debug。
- session ready/recovery、BFD 状态转换、WARN、ERROR 和 FATAL 必须完整保留。
- info 模式下不得输出逐包成功日志、控制帧 hexdump 或周期性 debug stats。

### 5. Establish a reproducible performance profile gate

使用现有 Core debug profiler，通过本地认证 controller/named pipe 捕获 CPU、heap、allocs、mutex 和 block profile。不得为了 profile 新增未认证 TCP listener。

所有后续优化必须在同一设备、同一 NC、同一配置和同一 workload 下提供 before/after 数据。没有 profile 证据的高风险优化不得进入正式路径。

### 6. Remove low-risk per-packet telemetry locks

将 `lastRxAt`、`lastTxAt` 和只读 GLX time snapshot 从逐包 mutex 更新改成原子或不可变快照。控制状态转换仍使用现有锁。

### 7. Add owned-buffer inbound injection

当前 GLX read buffer 的 inner IP 会通过 `buffer.MakeWithData` 再复制到 gVisor View。新增明确的 owned inbound buffer contract，让 GLX 将一个有释放回调的 buffer 所有权同步交给 FlowL3Engine。正常注入不再执行 read buffer -> gVisor chunk 的中间复制；route miss、未知包、控制帧、关闭和异常路径必须释放一次且仅一次。

保留兼容 `InjectInbound([]byte)` fallback，并提供 runtime copy/fallback 指标。

### 8. Gate transport-lock and Relay changes on profiles

如果 mutex profile 证明 `connMu`/UDP write 是显著热点，则引入保持 `pktSeq` wire 顺序的单 writer ownership 模型；否则保留当前实现并记录“不满足优化门槛”。

如果 CPU/alloc profile 证明 TCP Relay/gonet 路径是显著热点，则为 gVisor TCP endpoint 增加 sing `ReadWaiter/ExtendedConn` 适配并单独灰度；否则继续使用当前池化 `bufio.Copy`。

### 9. Keep ordering-sensitive experiments out of scope

本 change 不默认启用：

- 多 packet worker
- 并发 UDP socket write
- Windows vectored UDP/WSASend
- NC 原生 Flow 协议
- 自定义 DIRECT NAT

## Capabilities

### New Capabilities

- `windows-runtime-log-level`: Windows 注册表日志级别、Release 默认值、Host/Core 一致性与旧 JSON 迁移
- `flow-l3-runtime-performance`: profile 门禁、逐包锁优化、owned-buffer 回包注入及受控的 transport/Relay 优化

## Impact

- `UgreenConnectHost/logging_profile.go`
- 新增 Windows/non-Windows logging profile 分层与测试
- `UgreenConnectHost/host_logging.go`
- `UgreenConnectHost/ctrl_plane.go`
- `UgreenConnectHost/internal/mqttgateway/*`
- `installer/UgreenConnect.iss`
- `package-windows-installer.ps1`
- `build-all-release-x64.ps1`
- `UgreenConnectCore/adapter/outbound/glx.go`
- `UgreenConnectCore/adapter/outbound/glx_frame_writer.go`
- `UgreenConnectCore/component/flowl3/*`
- `UgreenConnectCore/common/net/sing.go`，仅在 Relay profile 门槛满足时
- Core runtime snapshot、benchmark、race test 和 Windows 实机验收脚本

## Assumptions For Review

1. `LogLevel` 同时控制 Host、embedded MQTT 和 Core，不为三个进程分别设置注册表值。
2. Release 安装只在值不存在时写 `info`；升级保留人工 `debug`。
3. 修改注册表后重启 Host 服务生效，不做热更新。
4. Windows 迁移到注册表后不再保留 `ugreenconnect-logging.json`；Android/Linux 不变。
5. `connMu`、Relay 和 vectored UDP 不按主观判断修改，必须通过 profile 门槛。

## Boundaries

- 不修改 NC、出口设备或 GLX wire format。
- 不改变 Flow-over-L3 的域名证据、whiteDns、HK/US ExitTarget 或 DIRECT 规则语义。
- 不降低 WARN/ERROR/FATAL 的可见性。
- 不将 pprof 暴露到未认证网络端口。
- 不以吞吐提升为由破坏 GLX `pktSeq` 顺序、BFD 控制时序、网络重绑或 drain 生命周期。
