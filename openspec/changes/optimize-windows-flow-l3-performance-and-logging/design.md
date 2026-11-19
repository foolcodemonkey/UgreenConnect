## Context

当前 Host 在 `logging_profile.go` 中读取或创建 `ugreenconnect-logging.json`，缺省 `debugEnabled=true`。`host_logging.go` 根据该 bool 设置 Host `slog`，并由 `runtimeCoreLogLevelText()` 把同一 bool 渲染为 Core YAML 的 `debug` 或 `info`。

这存在四个问题：

1. Windows 已有 `HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect` 机器级配置，但日志级别仍依赖额外 JSON。
2. bool 无法表达 `warning/error/silent`。
3. Release 安装仍可能以 debug 长期运行。
4. 即使 debug 被过滤，部分调用点仍先执行 `fmt.Sprintf`、payload stringify 或统计快照。

数据面方面，发送侧 PacketView/frame pool 已完成。剩余明确成本包括：

- `writeDatagram()` 在 UDP syscall 期间持有 `connMu`
- 每个业务包更新 `lastRxAt/lastTxAt` 时获取 `s.mu`
- 每个 GLX frame 获取 time epoch 的 `RLock`
- 回包 `InjectInbound()` 使用 `buffer.MakeWithData(packet)`，会复制到新的 gVisor chunk
- TCP 使用两个独立 netstack endpoint，mihomo 在两个 `net.Conn` 间执行双向 Relay

实机没有出现 queue drop，单 worker 当前不是已证实瓶颈。

## Goals / Non-Goals

**Goals**

- Windows Release 首次安装默认使用 info
- 注册表可切换完整日志级别，Host/Core/MQTT 保持一致
- Windows 不再生成 logging JSON
- 正式 info 模式显著降低日志格式化和磁盘 I/O
- 建立可重复的 CPU/alloc/mutex/block profile 基线
- 删除低风险逐包 telemetry 锁
- 删除 GLX 回包到 gVisor 的中间数据复制
- 仅在证据充分时优化 transport lock 与 TCP Relay
- 保持 packet ordering、网络恢复和现有 NC 兼容

**Non-Goals**

- 不实现日志级别热更新 API 或 UI
- 不把日志级别作为账号配置或 MQTT 下发策略
- 不删除 TCP Relay 或第二个 gVisor netstack
- 不实现 NC 原生 `net.Conn/net.PacketConn`
- 不在本 change 启用多 writer、vectored UDP 或无锁 route table

## Decisions

### 1. Effective log level is one immutable startup value

Host 启动早期解析：

```text
Windows:
  valid HKLM LogLevel -> use canonical value
  missing/read error/invalid -> debug + one diagnostic

Non-Windows:
  preserve current platform logging profile
```

内部模型不再使用 `DebugEnabled bool`，而使用：

```go
type runtimeLogLevel struct {
    Canonical string
    Source    string
    Warning   string
}
```

字段名可以按代码风格调整，但必须保留 effective value、source 和 warning。有效 source 至少区分 `windows_registry`、`platform_config` 和 `default_debug`。

Host `slog.LevelVar` 映射：

| Registry | Host slog | Core YAML |
|---|---:|---|
| `debug` | Debug | `debug` |
| `info` | Info | `info` |
| `warning` / `warn` | Warn | `warning` |
| `error` | Error | `error` |
| `silent` | 高于 Error 的禁用级别 | `silent` |

runtime/health 诊断可以输出 effective level 和 source，但不得输出其他注册表内容。

### 2. Registry ownership follows the existing installer metadata boundary

注册表位置固定为注册表编辑器中现有的 UgreenConnect 键，实现时使用其 64 位视图：

```text
HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect\LogLevel (REG_SZ)
```

安装器负责首次默认值，Host 只读。Host 不修改注册表，也不提供写 API。

Inno 定义：

```text
DefaultLogLevel=info
```

`ShouldWriteLogLevel` 只在值不存在时返回 true。Release 打包脚本显式传递 `/DDefaultLogLevel=info`。诊断安装包可以显式使用 `/DDefaultLogLevel=debug`。

### 3. Windows legacy JSON migration is one-way

Windows 启动不再调用 JSON load-or-create。注册表成功解析或 fallback 决策完成后：

- 不再创建 `ugreenconnect-logging.json`
- 如果发现旧版本自动生成文件，删除失败只记录 warning，不阻断 Host
- 安装包 whitelist 删除该文件

非 Windows build 保留现有 JSON 行为。平台分离必须使用 build tags，防止 Windows registry 包进入 Android/Linux 构建。

### 4. Disabled logs must be cheap

Host 日志调用在 `fmt.Sprintf` 前检查 `logger.Enabled`。高频 payload、hexdump、route snapshot 和 JSON stringify 也必须位于 enabled guard 之后。

Core 保持错误和状态转换完整，高频成功日志采用：

- first event + every N events sampling
- 周期 summary
- debug-only detailed payload

info 模式不得生成 debug event 后再依赖 sink 丢弃。

### 5. Profiles are the optimization gate

使用五组固定 workload：

1. connected idle 10 分钟
2. 单 TCP bulk 60 秒
3. 32 TCP 并发 60 秒
4. whiteDns + 普通 UDP/QUIC 60 秒
5. Google US、gov.hk HK、CN DIRECT 混合 5 分钟

每组记录：

- throughput、P50/P95/P99、CPU、working set、GC
- CPU/heap/allocs/mutex/block profile
- `/runtime/glx` copy/pool/queue/flow counters
- log bytes、lines 和各级别数量
- BFD、recovery、route mismatch 和 session reset

profile 只通过现有本地认证 Core controller/named pipe 获取。debug profiler 不得监听未认证公网或 LAN 地址。

任一高风险优化只有同时满足以下条件才实施：

- 目标热点占 CPU、allocation 或 mutex wait 至少 5%
- 有能够稳定复现的 benchmark/integration workload
- 修改后目标热点至少降低 10%，或端到端 CPU 至少降低 5%
- throughput 不下降超过 3%，P95 不恶化超过 5%

不满足门槛时，任务以 profile 证据和“不修改”决策完成。

### 6. Telemetry timestamps use atomics

`lastRxAt`、`lastTxAt` 保存 Unix nano 或等价单调时间数值，逐包更新使用 atomic store。runtime snapshot 再转换为 `time.Time`。

GLX time epoch/base/diff 使用单个 immutable snapshot，通过 `atomic.Pointer`/`atomic.Value` 发布，发送路径只 load 一次。握手更新时构造新 snapshot 后原子替换。

session state、waiters、recovery 和 lifecycle 仍使用原锁，不能借性能改造扩大无锁范围。

### 7. Inbound packet ownership is explicit

新增等价于以下语义的深模块接口：

```go
type InboundPacket interface {
    ReadFrom(read func([]byte) (int, error)) (int, error)
    Bytes() []byte // borrowed, read-only
    CommitFrame(frameLength int, payloadOffset int) bool
    Release()
}
```

由 `component/flowl3` 分配 gVisor-owned View lease。lease 内部通过 gVisor `View.ReadFrom` 调用一次 GLX UDP read callback，避免直接写 `View.AsSlice()` 这种未受依赖契约支持的行为；`Bytes()` 只提供同步只读借用。并发 lease 上限为 256；未提交的 View 由有界本地池复用，已提交的 View 所有权交给 gVisor。解析 GLX header 后：

- FlowL3 业务 inner IP：提交 ownership 给 engine，engine inject 后释放
- control/probe/route mismatch/invalid frame：GLX 立即释放
- fallback raw-IP consumer：可以 materialize 一次并增加 fallback counter
- 关闭、read error、panic：defer 保证释放

具体接口名可以调整，但不能把 gVisor `buffer.View` 暴露给 Host 或跨模块长期保存裸 slice。

新增指标：

- `inboundOwnedWrites`
- `inboundCopyFallbacks`
- `inboundBufferPoolHits/Misses/Bypass`
- `inboundBufferReadWaiters`
- `inboundBufferOutstanding`

`inboundBufferReadWaiters` 表示合法阻塞在 UDP read 的空 lease；`inboundBufferOutstanding` 只表示已经读到但尚未提交/释放的帧，必须在 idle/drain 后回到零。

pprof 只允许挂载到 Windows named-pipe controller。TCP、TLS 和 Unix controller 均不挂载 profiler；pipe 配置 secret 时，profile 请求与其他 controller API 使用同一 Bearer 校验。

### 8. Transport write ownership remains ordered

首先添加 mutex/block profile 和 `writeDatagram` wait/duration histogram。只有门槛满足时才重构。

允许的目标模型是“单 ordered writer owns active UDP transport”：

- data、control、BFD 都提交 write request
- writer 内部分配 `pktSeq` 并执行 UDP write
- control/BFD 有有界优先级，不能被 bulk data 饿死
- recovery 通过 generation 消息替换 transport
- old transport 的 request 不得在新 generation 提交
- frame buffer 在 write completion 后归还池

禁止简单地把 `connMu` 删除后让多个 goroutine 并发 `UDPConn.Write`，因为 syscall 调度可能破坏 `pktSeq` wire 顺序和 recovery 边界。

### 9. Relay optimization is adapter-based and reversible

当前 sing `bufio.Copy` 已使用 pooled buffer。只有 profile 证明 gonet/Relay 为显著热点时，才为出站 gVisor TCP connection 实现 sing `ReadWaiter`/`ExtendedConn` 适配。

要求：

- 保留 read/write deadline
- 保留 half-close、FIN、RST、EOF 和 cancellation 语义
- buffer ownership 明确，错误路径不泄漏
- 可通过 feature flag 回退普通 `net.Conn`
- 不改变 NC wire 或 Flow route ownership

### 10. Single packet worker stays the default

当前实机 `queueDrops=0` 且 queue 最终排空，因此单 worker 继续作为默认。可以增加 batch-drain 微优化，但不能增加并发 writer。

只有持续压力测试显示 queue saturation 且 ordered writer 已能证明 wire 顺序时，才允许在后续 change 讨论多 worker。

## Failure Handling

### Missing or invalid registry value

回退 debug，输出一次包含 value status 和 source 的 warning。不得阻止 Host、Core 或 Windows 服务启动。

### Legacy JSON cleanup failure

记录 warning，继续启动。不得因为文件被占用而回退 JSON 配置。

### Owned inbound buffer exhaustion

不得无限分配。达到有界上限后允许走兼容 copy fallback，并增加 counter；如果 fallback 也失败，按现有 unknown/drop 语义处理并记录原因。

### Profile gate not met

保留现有实现，将 profile、阈值和“不修改”结论写入 tasks notes。不得为了完成 checkbox 强行重构。

### Performance regression

任一阶段出现 throughput、P95、queue drop、BFD 或 recovery 回归时，只回滚该阶段；注册表日志级别与 profile 基线不需要一起回滚。

## Rollout

1. 先交付注册表日志契约和 Release info 默认值。
2. 建立 debug/profile 基线。
3. 交付 telemetry atomic 化。
4. 以 feature flag 灰度 owned inbound buffer。
5. 根据 profile 决定是否进入 ordered writer 和 Relay adapter。
6. 完成长稳后移除 owned-buffer feature flag 的旧默认，但保留 copy fallback。

## Verification

### Host

```powershell
cd D:\workspace\20260630\UgreenConnect\src\UgreenConnectHost
go test ./...
```

### Core

```powershell
cd D:\workspace\20260630\UgreenConnect\src\UgreenConnectCore
go test -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel
go test -race -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel
go test -tags with_gvisor -run '^$' -bench '^BenchmarkGLXFrameAssembly$' -benchmem ./adapter/outbound
```

### Installer

```powershell
cd D:\workspace\20260630\UgreenConnect\src
.\build-all-release-x64.ps1 -SkipUi
.\package-windows-installer.ps1
```

### Windows acceptance

- Fresh Release install writes `LogLevel=info`.
- Existing `LogLevel=debug` survives upgrade and repair install.
- Invalid/missing value falls back debug and does not prevent connection.
- Host and generated Core YAML report the same effective level.
- info mode log volume under the fixed workload is at most 20% of debug baseline, with all WARN/ERROR/FATAL and state transitions preserved.
- Google US、gov.hk HK、CN DIRECT、whiteDns UDP 均保持现有路由。
- `copyFallbacks=0`、`queueDrops=0`、`writeErrors=0`。
- owned inbound path 启用时 `inboundCopyFallbacks=0`，drain 后 outstanding 为零。
- 24 小时长稳无 buffer、tuple、endpoint、goroutine 或 log handle 泄漏。
