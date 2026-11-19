# UgreenConnect Flow-over-L3 最终架构方案

> 文档状态：核心代码已落地，待 Windows 实机、性能与灰度验收  
> 架构决策：选择方案 A（Flow-over-L3），继续兼容现有 NC raw-IP  
> 适用代码库：`D:\workspace\20260630\UgreenConnect\src`  
> 参考基线：`D:\workspace\20260629\UgreenConnect\src\docs\ugreenconnect-flow-architecture-evolution.md`  
> 更新日期：2026-07-20

## 1. 最终结论

UgreenConnect 的目标数据面确定为：

```text
Windows 全量业务流量进入 TUN
    -> mihomo 入站协议栈还原 TCP/UDP Flow
    -> DNS mapping / fake-ip / SNI / HTTP Host / IP / GEOIP / 端口规则
    -> DIRECT：mihomo 原生物理 socket
    -> 加速：GLXFlowAdapter
        -> 客户端出站 gVisor netstack 重新生成完整 IP 包
        -> 复用现有 GLX raw-IP session（网络会话）
        -> 复用现有 NC、route40 和出口设备
```

该方案恢复 mihomo 的标准 Flow 处理能力，但不要求 NC 理解 Flow，也不新增 NC Flow 协议。NC 看到的仍然是完整 IPv4/IPv6 报文，现有 GLX Header、route40、Link、Tunnel、BFD 和出口转发继续使用。

最终数据面保留三种明确出口：

| 出口 | 承载对象 | 实现 |
|---|---|---|
| `DIRECT` | 不需要加速的 TCP/UDP Flow | mihomo 原生 Direct adapter，通过物理网卡 socket 出站 |
| `FLOW_OVER_L3` | 需要加速的 TCP/UDP Flow | 出站 gVisor netstack 生成 IP 包，再进入 GLX raw-IP |
| `RAW_IP` | ICMP、GRE、ESP、企业私网和其他无法表达为 Flow 的 L3 报文 | 当前 `RawIPWriter` 路径 |

在 `flow_over_l3` 模式中，TCP/UDP 默认一律走 Flow，包括普通企业 TCP/UDP。只有确实依赖原始源端口或端到端 L3 语义的企业策略，才允许显式声明 raw TCP/UDP compatibility；该能力必须经过全局五元组冲突检查，不能作为普通流量的隐式 fallback。

方案 A 在本项目中不再只是临时 PoC，而是当前确定的目标架构。NC 原生 Flow 可以作为未来独立项目研究，但不属于本次改造范围。

### 1.1 代码落地状态（2026-07-15）

本轮已经完成以下实现：

- 新增带 `with_gvisor` 构建门禁的共享 `component/flowl3`，实现 TCP/UDP endpoint、SYN 前 ownership、IPv4 分片归属、packet pump、回包注入、容量限制、tombstone、runtime snapshot 和 drain。
- GLX 恢复标准 `DialContext` / `ListenPacketContext` Flow 入口；每条 Flow 固定 `ExitTarget`、SN、NEL、route40 和 generation，fake-ip 不允许进入 GLX。
- HK/US 等逻辑出口复用一个物理 NC session；配置注册表合并同 session 的全部逻辑 route40，不再由后注册出口覆盖前一个出口。
- Flow 模式下 TUN TCP/UDP 不再被 `RawIPWriter` 提前截流，继续使用 mihomo fake-ip、DNS mapping、sniffer、规则引擎和原生 DIRECT；ICMP 等非 TCP/UDP 保留 RAW_IP。
- Flow 模式不再维护 Host whiteDns 动态真实 IP 池。Core 使用 mihomo `nameserver-policy` 和 TTL resolver cache，经所选 GLX FlowL3 UDP 出口按需查询 whiteDns；解析出的真实 IP 只固定在当前 Flow 内。
- Host 输出版本化 `ugreenconnect-dataplane`，Core 在激活前交叉校验 VNet、MTU、NC transport、全部出口和 GLX proxy；`/configs` reload 使用 pending/abort/commit 事务。
- Host 已将最终策略引用的出口收敛为 `RequiredExitSet`：所有出口的同 generation `SN/NEL/route40/routeLabel` 预热并完成状态注册后，才允许渲染 Flow YAML、激活 TUN 和进入 `CONNECTED`；缺失出口保持 `ROUTE_TABLE_PENDING`，路由晚到后自动继续同一 pending generation。
- Flow YAML 现在携带 `required-exit-set`，Core 会拒绝未声明、未匹配或超出该集合的 Flow proxy，避免部分出口配置绕过 Host 屏障。
- 回包顺序固定为 FlowL3 ownership -> 迁移期 protected-DNS/raw UDP ownership -> 显式 RAW_IP ownership；未知 TCP/UDP fail closed，不再盲目回注 TUN。
- 关闭顺序固定为 FlowL3 drain -> GLX session drain -> TUN listener cleanup；Flow 与 legacy raw-IP 可以在回滚期间复用同一 NC session。

仍未完成的发布门槛：

- Windows + 真实 NC 的 Mode 0、Mode 1 双 Direction、Mode 2 全矩阵实测。
- Google/HK/普通 DIRECT 网站、QUIC、ICMP、whiteDns TTL/失败隔离的连续实机验收。
- 20 次 Wi-Fi/热点/有线切换、长稳、吞吐、P50/P95/P99、CPU、内存和 GC 对比。
- 生产灰度与默认值切换；当前 feature flag 默认仍为 `raw_ip`。

本轮自动验证：

- `go test -race -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel ./hub/route ./config -count=1` 通过。
- Core 上述关键包不带 `with_gvisor` 的 fail-closed 回归通过。
- `UgreenConnectHost` 全量 `go test ./... -count=1` 通过。
- Core 173 个包分别在 tagged/untagged 下使用 `go test -vet=off ./... -run "^$"` 完成全编译；仓库既有非常量格式串会使全仓默认 `go vet` 失败，本轮未把该历史问题计作 FlowL3 通过项。
- Markdown 围栏和 `git diff --check` 通过。

Windows 测试产物：

| 文件 | 构建 | SHA-256 |
|---|---|---|
| `output/release/windows-flow-over-l3/UgreenConnectCore.exe` | Go 1.25.5、Windows amd64 v3、`with_gvisor` | `63E1D381421FC4F18A3BC8D2752AE24F8D1623B676A341D98129176123FF7BC0` |
| `output/release/windows-flow-over-l3/UgreenConnectHost.exe` | Go 1.25.5、Windows amd64 v3 | `DA4793EC8E1369788092728639E15922F748D0EB312A3C21A00C1C81C699F522` |

启用测试必须让 Windows 服务参数包含 `-glx-data-payload-mode flow_over_l3`。仅替换 exe 而继续使用旧服务参数时，Host 会按设计保持 `raw_ip`，不能据此判断 Flow-over-L3 是否生效。

### 1.2 默认 Flow 测试包（2026-07-16）

为便于新安装和独立实机测试，Host 增加 `flow_default` 构建标签。普通构建不带该标签时默认值仍为 `raw_ip`；测试构建带该标签时，`-glx-data-payload-mode` 的默认值为 `flow_over_l3`。显式命令行参数始终优先于构建默认值。

| 文件 | 构建 | SHA-256 |
|---|---|---|
| `output/release/windows-flow-default/UgreenConnectCore.exe` | Go 1.25.5、Windows amd64 v3、`with_gvisor` | `63E1D381421FC4F18A3BC8D2752AE24F8D1623B676A341D98129176123FF7BC0` |
| `output/release/windows-flow-default/UgreenConnectHost.exe` | Go 1.25.5、Windows amd64 v3、`flow_default` | `A23B3281144733A1EE5A7C1711D0E02AE0994779580762DFE565D2B307BF6E75` |
| `output/release/UgreenConnect-FlowDefault-win-x64.zip` | 上述两个标准命名 EXE | `28A0D0D0247550BF78DF7489B5692ECD499305A6C3B8573ED836EF5439747604` |
| `output/release/package-flow-default/UgreenConnect_Setup_1.0.0.132.exe` | Inno Setup 6 安装包，内含 Flow 默认 EXE、UI、配置和运行时 | `0A32E61C916767F07BF69E8137DA441540349CCFCB32F998D6B7168CFDE9E4F6` |

`UgreenConnectHost.exe -h` 已验证显示 `(default "flow_over_l3")`，二进制构建元数据已验证分别包含 `flow_default` 和 `with_gvisor`。普通 Host 与 `flow_default` Host 两套测试均通过，Core 的 `component/flowl3` 和 `adapter/outbound` tagged 测试通过。

已有 Windows 服务若命令行中显式保存了 `-glx-data-payload-mode raw_ip`，仅替换 EXE 后仍会运行 raw-IP。这不是默认构建失效；必须重新安装服务，或把现有服务参数改为 `flow_over_l3`。新安装且没有显式覆盖参数时，此测试包默认启用 Flow-over-L3。

### 1.3 Flow whiteDns 去池化（2026-07-17）

本轮完成 Flow 模式 whiteDns 去池化：Host 不再预解析白名单域名，不再创建 `WhiteDomainRefreshCoordinator`，不再生成 `acc-white-domain-ip-pool.json`、动态 hosts/IP-CIDR 或 `white-dns-dynamic/bootstrap` Route Plan group。升级启动时会删除遗留 pool JSON。

Core 已有的 `resolver.ResolveIP` 继续作为唯一真实目标解析入口。Host 只负责输出分组 `nameserver-policy`；mihomo resolver 按 DNS TTL 缓存，通过 `whiteDns#PROXY_xx` 查询，GLX 在交给出站 gVisor 前保证目标是真实 IPv4。网络恢复不再强刷全部域名，也不再把连接状态切到 `WHITE_DNS_REFRESHING`。legacy `raw_ip` 的池和 readiness 逻辑保留在兼容分支。

本轮 Windows 测试产物位于 `output/release/windows-flow-white-dns-on-demand-20260717/`：

| 文件 | 构建 | SHA-256 |
|---|---|---|
| `UgreenConnectCore.exe` | Go 1.25.5、Windows amd64 v3、`with_gvisor` | `6D4450687AD2FDD1A0693A280852B750D1AF8B413011E5D425A9E8E74A59E0CB` |
| `UgreenConnectHost.exe` | Go 1.25.5、Windows amd64 v3、`flow_default` | `1CF7B6838604EAAC8F6F07E4A7489DB5C66E9D364AE4931859BDF0A64E87C7A6` |

### 1.4 不改 NC 的 Flow-L3 拷贝优化（2026-07-17）

本轮保持 NC、GLX wire、route40、BFD、出口设备和 mihomo 规则语义不变，只优化客户端从出站 gVisor 到 GLX UDP、以及 GLX UDP 回到出站 gVisor 的内存路径。

```mermaid
flowchart LR
    A["mihomo 双向 Relay"] --> B["outbound gVisor net.Conn"]
    B --> C["gVisor PacketBuffer"]
    C --> D["PacketView: IncRef 后入有界队列"]
    D --> E["只复制最多 80 字节做 tuple lookup"]
    E --> F["GLX 池化最终帧: payload 仅合并一次"]
    F --> G["现有 GLX UDP / NC raw-IP"]
    G --> H["GLX read buffer 中原地取 inner IP"]
    H --> I["Flow ownership lookup"]
    I --> J["gVisor InjectInbound: owned View 直接转交；兼容路径才复制"]
    J --> A
```

已落地的所有权合同：

1. gVisor 在 `WritePackets` 返回后会释放原发送引用；异步队列必须先 `IncRef`，不能保存裸指针。
2. 队列拥有新增引用；route miss、queue full、正常写完和关闭排空四条路径都必须且只能 `DecRef` 一次。
3. `PacketViewWriter` 只能在同步调用期间读取 packet，不能保存 view；旧 `PacketWriter([]byte)` 自动走兼容 copy fallback。
4. GLX 数据帧使用 2048 字节池化 buffer，常规 MTU 1400 的帧预热后不再产生逐包 heap allocation；超大帧绕过池，防止池长期保留大对象。
5. GLX read loop 在 Flow 模式优先直接读入 `component/flowl3` 提供的 owned View。tuple 命中后把 payload offset 与 View 所有权交给 gVisor；control、probe、错包、关闭和 panic 路径释放 lease；池耗尽或 route miss 才回退同步 `RawIPInjectFunc` borrowed contract。

新增 runtime 指标包括 `packetViewWrites`、`copyFallbacks`、`queuedBytes`、`peakQueuedBytes`、`txPacketViewWrites`、`txPacketViewFallbacks`、`txFramePoolHits/Misses/Bypass`，以及 `inboundOwnedWrites`、`inboundCopyFallbacks`、`inboundBufferPoolHits/Misses/Bypass`、`inboundBufferReadWaiters`、`inboundBufferOutstanding`。逐包 GLX/raw-IP 成功日志改为首包加每 10000 包采样，错误和周期汇总仍完整保留。

帧组装微基准使用 1380 字节 payload、Windows amd64、Go 1.25.5，连续运行 5 次：

| 路径 | 时间范围 | 分配 |
|---|---:|---:|
| 旧路径：PacketBuffer 展平后再次复制到 GLX frame | `1867-2221 ns/op` | `2944 B/op, 2 allocs/op` |
| 新路径：PacketView 直接复制到池化最终帧 | `64-95 ns/op` | `0 B/op, 0 allocs/op` |

该数据只证明帧组装热点被消除，不代表端到端吞吐提升相同比例。完整收益仍必须通过真实 NC 下的 CPU profile、吞吐、P95/P99、GC、queue drop 和长稳测试确认。

本轮自动验证包括：`go test -race -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel`、对应包 tagged/untagged 单测、`go vet -tags with_gvisor`，以及上述 `-benchmem -count=5` 微基准。

本轮没有启用 vectored UDP、并发 packet workers、无锁 transport snapshot 或自定义 `net.Conn` Relay。现有 GLX `pktSeq` 与单 worker 保证发送顺序；没有真实 profile 和重排序测试前，不能为了并发写 socket 破坏 wire 顺序。TCP 双向 Relay 和第二个本地 TCP 栈仍是“不改 NC”架构的必要成本。

#### 1.4.1 `net.Conn`、`net.PacketConn` 与拷贝优化验收结论（2026-07-17）

结论：在“客户端实现 Flow-over-L3、NC 和 GLX wire 不变”的当前发布范围内，TCP `net.Conn`、UDP `net.PacketConn` 和 gVisor -> GLX 帧组装优化均已实现并通过实机验证。这里的“支持”是指 GLX adapter 可以消费 mihomo 标准 Flow 接口，再由客户端出站 gVisor 生成完整 IP 包；不是让 NC 原生理解 `net.Conn`、`net.PacketConn` 或新增远端 Flow wire 协议。

代码路径如下：

| 能力 | 已落地路径 | 结论 |
|---|---|---|
| TCP `net.Conn` | `GLX.DialContext` -> `FlowL3Engine.DialTCP` -> gVisor `gonet.TCPConn` -> `NewConn` -> mihomo `Relay` | 已完成；应用侧连接与互联网侧连接仍由 mihomo 做 backpressure-aware 双向复制 |
| UDP `net.PacketConn` | `GLX.ListenPacketContext` -> `FlowL3Engine.OpenUDP` -> gVisor `gonet.DialUDP` -> `newPacketConn` -> `WriteTo/WaitReadFrom` | 已完成；association 在打开 endpoint 时登记 ownership，关闭时先移除 ownership 再释放 endpoint |
| gVisor 出包 | `PacketBuffer` 持有引用 -> 有界单 worker 队列 -> `PacketViewWriter` | 已完成；不再提前展平完整 IP 包，legacy writer 仍有可观测 copy fallback |
| GLX 发包 | `PacketView.CopyTo` 直接写入 2048 字节池化最终 GLX frame -> 单次 UDP datagram | 已完成；常规 MTU 预热后帧组装为 `0 B/op, 0 allocs/op` |
| GLX 回包 | UDP 直接读入 owned View -> ownership lookup -> `buffer.MakeWithView` -> gVisor inject | 已完成；正常 Flow tuple 不再经过 `buffer.MakeWithData`，兼容 fallback 仍保留一次受控复制 |

针对性自动验证在 Windows amd64、Go 1.25.5、`with_gvisor` 下通过：

- `go test -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel` 全部通过。
- TCP 测试覆盖 SYN 前登记 ownership、完整握手、数据收发、MTU 和 tombstone 回收。
- UDP 测试覆盖 `net.PacketConn` 的 `WriteTo/ReadFrom`、回包注入、关闭后 ownership 释放和晚到包拒绝。
- PacketView 测试确认优先调用 view writer，legacy writer 调用数和 `copyFallbacks` 均为零。
- GLX frame 测试确认分段 PacketView、route40、payload 和 wire format 不变，超大帧按设计绕过池。
- 2026-07-17 复测 `BenchmarkGLXFrameAssembly` 三轮：旧双复制为 `1716-1963 ns/op`、`2944 B/op`、`2 allocs/op`；池化 PacketView 为 `84.62-93.86 ns/op`、`0 B/op`、`0 allocs/op`。

安装版 `UgreenConnectCore.exe` 与本轮优化产物 SHA-256 均为 `EE25D7AA090CA6A9FEB93E36E8B9B43D89ECE08261B1C9176E5F1AE0B9BCC317`。实机在 `flow_over_l3` 下的 `/runtime/glx` 快照给出：

| 指标 | 实测值 | 判断 |
|---|---:|---|
| `outboundPackets` | 23285 | FlowL3 持续发送业务 IP 包 |
| `packetViewWrites` / `txPacketViewWrites` | 23285 / 23285 | 每个已统计出包均进入 PacketView 路径 |
| `copyFallbacks` / `txPacketViewFallbacks` | 0 / 0 | 未退回 legacy 完整包复制路径 |
| `txFramePoolHits` / `txFramePoolMisses` | 24289 / 29 | 帧池命中率约 99.88%，miss 主要是池预热 |
| `txFramePoolBypass` | 0 | 常规业务包没有超大帧绕池 |
| `queueDrops` / `writeErrors` | 0 / 0 | 本轮测试没有队列丢包或写失败 |
| `oooRx` / `dropRx` | 0 / 0 | 未观察到 GLX 重排或接收丢弃 |
| `queuedBytes` / `peakQueuedBytes` | 0 / 89277 | 测试结束后队列排空，峰值保持有界 |

实机功能证据同时覆盖两类接口：Google 和 `www.gov.hk` 的 HTTPS 分别经 `PROXY_US`、`PROXY_HK` 成功，证明 TCP `net.Conn` 路径可用；发往 `47.251.184.18:53` 和 `8.218.222.173:53` 的 whiteDns 查询分别命中 `PROXY_US`、`PROXY_HK`，证明 UDP `net.PacketConn` 路径及按出口 ownership 可用。知乎、DeepSeek、元宝和百度仍按规则走 native DIRECT，没有被本次 GLX 优化误导入隧道。

必须保留以下边界，不能把本结论写成“端到端零拷贝”：

1. mihomo 入站 `net.Conn` 与出站 gVisor `net.Conn` 之间的双向 Relay 仍存在，这是两个独立 TCP 终点之间的必要字节搬运。
2. `PacketView` 最终仍需把 IP payload 合并一次到连续 GLX UDP datagram；本轮消除的是提前展平、二次复制和逐包 heap allocation。
3. GLX 回包正常 Flow tuple 已使用 owned View 转移，不再复制到 `buffer.MakeWithData`；route miss、资源上限和 legacy raw-IP 仍保留可观测 copy fallback。
4. 没有实现 NC 原生 stream/packet session、vectored UDP、多 packet worker 或自定义 Relay；这些均不是当前“不改 NC”发布门槛。
5. 实测期间发生过一次 `link-bfd timeout` 并自动重建 session；业务恢复后 BFD runtime 状态仍显示 `down`。这是 GLX recovery/BFD 状态重建缺陷，应单独修复，现有证据不指向 PacketView、frame pool 或 `net.Conn/net.PacketConn` 适配回退。

### 1.5 Windows Release 日志与 Flow-L3 热路径收口（2026-07-17）

本轮对应 OpenSpec `optimize-windows-flow-l3-performance-and-logging`，不改变 NC、GLX wire、route40、BFD、whiteDns、规则和出口语义。

Windows 日志级别统一从 64 位注册表读取：

```text
HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect
  LogLevel    REG_SZ    debug|info|warning|error|silent
```

- Host、embedded MQTT 和 Host 生成的全部 Core YAML 使用同一个 effective level。
- 缺失、读取失败或非法值回退 `debug` 并记录来源；`warn` 兼容归一为 `warning`。
- Release 首次安装默认写 `info`，升级/修复不覆盖已有人工值。
- Windows 不再创建或读取 `ugreenconnect-logging.json`；Android/Linux 保留原平台配置。
- Core 和 embedded MQTT 均在 `fmt.Sprintf` 前检查 level，info 模式不再支付 disabled debug 格式化成本。

性能和诊断收口如下：

1. `lastRxAt/lastTxAt` 改为 atomic Unix nano；GLX epoch/base/diff 使用 immutable `atomic.Pointer` snapshot，逐包路径不再抢 `session.mu`。
2. Flow-L3 inbound lease 并发上限为 256。lease 内部使用 gVisor 官方 `View.ReadFrom` 直接执行一次 UDP read callback，不直接写 `View.AsSlice()`；默认 MTU 1400 使用 2048 字节 View 桶，不会为了省小包复制而每包清零 64 KB；更大 MTU 按 `MTU + GLX headers` 自动放大并封顶 64 KB。
3. lease 元数据和未提交 View 均复用；`inboundBufferReadWaiters` 单独表示合法阻塞读，`inboundBufferOutstanding` 只统计已读未交付帧。`BenchmarkOwnedInboundPacketAcquireRelease` 独占运行五轮为 `102.1-147.0 ns/op`、`0 B/op`、`0 allocs/op`。
4. `BenchmarkGLXFrameAssembly` 独占运行五轮中，旧双复制为 `1566-2009 ns/op`、`2944 B/op`、`2 allocs/op`；PacketView 池化路径为 `53.70-69.40 ns/op`、`0 B/op`、`0 allocs/op`。
5. pprof 只挂载到 Windows named-pipe controller，TCP/TLS/LAN controller 不挂载 `/debug/pprof`；配置 Core secret 时 pipe 同样校验 Bearer。
6. `capture-flow-l3-profile.ps1`、`invoke-flow-l3-workload.ps1` 和 `measure-flow-l3-logs.ps1` 分别固化 profile、六类 workload 和日志量采集。

本轮 Release 产物：

| 文件 | 构建 | SHA-256 |
|---|---|---|
| `output/release/windows/UgreenConnectCore.exe` | Go 1.25.5、Windows amd64 v3、`with_gvisor` | `61AB014E76417D984DD235A3DE98272E054CA9A8A8074622C5FAFAE73493B068` |
| `output/release/windows/UgreenConnectHost.exe` | Go 1.25.5、Windows amd64 v3 | `5BABE86A687CD659B069B5474BC8BC69A222B523EB8F3B64F40B203E79CC7250` |

自动验证已通过 Host 全量测试、Core `with_gvisor` 关键包、定向 race、定向 vet、全仓 `-vet=off` 功能测试和 OpenSpec strict validation。默认全仓 `go test` 仍会被仓库既有的非常量 format-string vet 警告拦截，该问题与本轮路径无关。

`connMu` ordered writer 与 TCP Relay adapter 仍未改。当前机器没有活动 Core/NC 会话，无法取得同 workload 的 CPU/mutex/block before/after profile；按规格门槛，在真实 profile 证明热点前必须保留现有单 UDP writer、`pktSeq` 顺序和 pooled Relay。24 小时长稳、Wi-Fi 切换、Google/HK/CN DIRECT/whiteDns 实机矩阵也仍是发布验收项。

## 2. 当前实现与目标架构的差距

下表保留本轮实施前的基线，用于解释为什么需要这次改造；当前落地结果以 1.1 节和第 14 节任务状态为准：

| 当前能力 | 当前实现 | 与目标的差距 |
|---|---|---|
| TUN TCP/UDP Flow | `listener/sing` 和 `tunnel` 中的标准 TCP/UDP 处理仍存在 | GLX 规则会在 Flow 前被提前分流到 raw-IP，域名和嗅探信息来不及参与 |
| DIRECT | 已恢复 mihomo native TCP/UDP 路径 | 可以保留，但必须从统一 Flow 规则链进入 |
| GLX raw-IP | 已可承载完整 IP 包，并支持单 NC 多逻辑出口 | 只提供 `WriteIPPacket`，不能消费 mihomo 的 `net.Conn` / `PacketConn` |
| GLX Flow 接口 | `DialContext`、`ListenPacketContext` 直接返回 `glx flow path removed` | 必须改为本地 Flow-to-L3 adapter，而不是实现 NC stream 协议 |
| TUN L3 预分流 | `ShouldHandleIPPacket` 根据 IP 规则决定是否提前交给 GLX | TCP/UDP 在域名恢复和 SNI 嗅探前已被截走，必须从 Flow 模式中移除 |
| GLX 回包 | 默认回注 OS TUN；受保护 DNS 有单独 UDP tuple 回写 | 需要新增统一回包所有权分发，先尝试出站 netstack，再决定是否回注 OS TUN |
| whiteDns | Host 仍会预解析、持久化 TTL 动态池并触发配置 apply | Flow 模式删除 Host 池，改为 Core/mihomo 按需解析和 TTL cache；legacy `raw_ip` 才保留旧池 |
| 网络切换 | 已有 physical egress snapshot、generation、GLX rebind 和 drain | Flow-over-L3 必须复用这套 underlay 恢复，并保持出站 netstack 不重建 |

当前最关键的问题是：系统在 L3 包阶段先猜最终出口。此时只有 IP 和端口，无法完整使用 fake-ip 映射、域名规则、SNI 或 HTTP Host。目标架构必须把顺序改成“先形成 Flow 和 metadata，再选择 DIRECT、FLOW_OVER_L3 或 RAW_IP”。

## 3. 目标与非目标

### 3.1 目标

1. 业务 TCP/UDP 统一进入 mihomo 标准 Flow 规则链。
2. 支持 fake-ip、DNS mapping、TLS SNI、HTTP Host、QUIC sniff、IP/CIDR、GEOIP 和端口规则。
3. 加速 Flow 继续使用现有 NC raw-IP，不要求 NC 和出口设备增加 Flow 状态机。
4. 保留单 NC session 承载 HK、US 等多个逻辑出口。
5. 保留 whiteDns 分组可信解析和标准 DNS TTL cache；Flow 模式不再保留 Host 动态真实 IP 池。
6. 保留 ICMP 和其他非 TCP/UDP L3 能力。
7. 保留当前 Windows 物理出口硬旁路、Route Plan、网络切换恢复和断开排空机制。
8. 模式切换和规则更新不重建 TUN、不重装稳定路由、不破坏已有 Flow。

### 3.2 非目标

1. 不实现 NC 原生 TCP/UDP Flow 协议。
2. 不修改现有 GLX wire format，也不把现有 `flowID` 当作新协议。
3. 不为 DIRECT 引入自定义 NAT、回灌或第二条直连路径。
4. 不要求保留应用原始 TCP 源端口；Flow-over-L3 本身会建立第二条 TCP 连接。
5. 不把 Host/Core 进程合并与本次数据面改造绑定。
6. 不允许 fake-ip 地址进入 GLX 或 NC。
7. 不在 Windows 路由表中按业务黑白名单或 whiteDns 动态 IP 做分流。

## 4. 最终总体架构

```mermaid
flowchart LR
    App["Windows 应用"] --> Win["Windows TCP/IP"]
    Win --> Tun["Wintun"]

    subgraph Core["UgreenConnectCore"]
        InStack["入站 TUN Stack<br/>system / mixed / gVisor"]
        Meta["Metadata Pipeline<br/>DNS mapping / fake-ip / sniff / process"]
        Rules["mihomo Rule Engine"]
        Direct["native DIRECT"]
        Adapter["GLXFlowAdapter"]
        OutStack["FlowL3Engine<br/>共享出站 gVisor netstack"]
        Mux["FlowPacketMux<br/>五元组所有权与回包分发"]
        Raw["GLXRawTransport<br/>现有 GLX session / BFD / route40"]
        RawFallback["RAW_IP fallback"]

        InStack --> Meta --> Rules
        Rules -->|"DIRECT"| Direct
        Rules -->|"PROXY_HK / PROXY_US"| Adapter
        Adapter --> OutStack
        OutStack --> Mux --> Raw
        InStack -->|"ICMP / other L3"| RawFallback --> Raw
        Raw -->|"返回 IP 包"| Mux
        Mux -->|"Flow tuple 命中"| OutStack
        Mux -->|"raw ownership 命中"| InStack
    end

    Tun --> InStack
    Direct --> Physical["物理网卡"]
    Raw --> NC["现有 NC raw-IP"]
    NC --> Exit["现有出口设备"]
    Physical --> Internet["互联网"]
    Exit --> Internet
```

### 4.1 职责边界

| 模块 | 唯一职责 |
|---|---|
| 入站 TUN Stack | 把 Windows 的 TCP/UDP IP 报文还原为 Flow；不决定国家出口 |
| Metadata Pipeline | 恢复可信域名、目标 IP、端口、进程和协议 metadata |
| mihomo Rule Engine | 选择 DIRECT、具体逻辑 GLX 出口或 RAW_IP fallback |
| `GLXFlowAdapter` | 把 mihomo Flow 交给 `FlowL3Engine`，不直接实现远端 stream 协议 |
| `FlowL3Engine` | 创建第二条 TCP/UDP 会话并生成完整 IP 报文 |
| `FlowPacketMux` | 保存本地五元组所有权和不可变 ExitTarget，完成双向 packet dispatch |
| `PacketView/PacketViewWriter` | 在 gVisor 与 GLX 间传递同步只读 packet view，管理引用并避免提前展平 |
| `GLXRawTransport` | 维护现有 NC session、BFD、重绑和 GLX raw-IP 封装 |
| Host | 生成原子 DataplaneSpec、出口路由、策略和生命周期状态，不处理业务包 |

## 5. 必须长期保持的架构不变量

1. **TCP/UDP 先 Flow 后规则**：`flow_over_l3` 模式下，TCP/UDP 不得在 TUN packet 阶段提前交给 `RawIPWriter`。
2. **fake-ip 不离开客户端**：任何送入 `GLXRawTransport` 的目标 IP 都必须是真实可路由地址。
3. **DIRECT 不进出站 netstack**：DIRECT 只使用 mihomo native adapter 和物理接口。
4. **一个共享出站栈**：同一个 VNet 地址族只创建一个 `FlowL3Engine`，所有 HK/US Flow 共用，保证本地端口全局唯一。
5. **不做包地址改写**：出站 netstack 直接使用当前 VNet IP；`FlowPacketMux` 是所有权表，不是 NAT 表。
6. **ExitTarget 在 Flow 建立前固定**：活动 Flow 不因规则、默认出口或 generation 更新而静默改出口。
7. **五元组先登记再发 SYN**：TCP route ownership 必须在第一份 SYN 离开出站 netstack 前可见。
8. **未知回包 fail closed**：未命中 Flow、受保护 DNS或明确 RAW_IP 所有权的 TCP/UDP 回包不得盲目写入 OS TUN。
9. **underlay 与 inner Flow 分层**：Wi-Fi 切换只重绑 GLX UDP underlay，不重建 TUN 或 `FlowL3Engine`。
10. **配置发布原子化**：Host pending generation 未完成 Core、出口、DNS 和 readiness 验证前，不能替换 active generation；其中出口 readiness 必须先通过 `RequiredExitSet` 屏障。

### 5.1 必需出口依赖屏障（硬约束）

`flow_over_l3` 不能因为某一个出口先准备好就开始后续 Flow 流程。配置必须先根据**最终渲染出来的规则**计算本 generation 的 `RequiredExitSet`，再等待集合中的每一个逻辑出口完成路由预热。缺少任意一个出口时，整个 pending generation 都不能提交。

#### RequiredExitSet 的定义

`RequiredExitSet` 不是当前服务器列表，也不是“能拿到的出口列表”，而是最终策略实际会引用的逻辑出口集合：

- Mode 0：唯一默认 GLX 出口。
- Mode 1/2：最终规则中被白名单、默认尾规则或其他显式规则引用的 HK/US 等 group。
- 只出现在远端设备列表、但没有被当前 generation 规则引用的出口，不加入集合，也不阻塞启动。
- 集合必须在解析黑白名单、Mode/Direction、默认出口和 group ownership 后冻结；冻结后本次提交过程中不能动态变更。

例如当前 Mode 1 的最终规则同时引用 HK 和 US，则 `RequiredExitSet = {HK, US}`。US 先准备好不能让 Core 先提交；必须等 HK 也准备好。

#### ExitTargetReady 的判定

对出口 `e` 和 generation `g`，只有同时满足以下条件才算 `ExitTargetReady(e, g)`：

```text
snapshot.generation == g
SN/NEL/route40/routeLabel 均存在且来自同一份快照
route40/routeLabel 已注册到当前 GLX/NC session
route resolver 返回的出口与注册表中的 SN/NEL/route40 完全一致
当前 network generation 与 underlay/transport 状态匹配
```

以下情况都不能算 ready：只有 US ready、使用旧 generation 的 HK 路由、只存在 runtime cache 但尚未注册到 GLX session、MQTT TCP 已 connected 但还没有新鲜的 remote-exit snapshot，或缺路由时回退默认出口。

提交前必须满足：

```text
ALL_REQUIRED_EXIT_TARGETS_READY(g)
  := forall e in RequiredExitSet(g), ExitTargetReady(e, g)
```

该条件是 Core 配置提交、FlowL3 激活、业务 TUN 捕获和 `CONNECTED` 的共同前置条件。Host 和 Core 都必须校验它，不能只依赖 Host 自己“认为已经预热”。

#### 屏障未满足时的行为

- 已有 active generation：继续使用旧 active generation；pending generation 保持 `EXIT_TARGETS_PENDING`，不得部分替换 YAML、Core 规则或出口注册表。
- 冷启动没有 active generation：只保留控制面和保护性旁路，业务 TUN 不得开启，状态保持 `ROUTE_PLAN_APPLYING`/`EXIT_TARGETS_PENDING`，不能显示 `CONNECTED`。
- 路由或 remote-exit snapshot 晚到时，事件必须唤醒同一个 pending generation 自动重试；不需要用户先断开再重新连接。
- 超时必须指出具体缺失出口和阶段，例如 `HK: route40 missing` 或 `US: stale snapshot`，不能只报告笼统的 `CORE_CONFIG`。
- 任何部分 ready 的出口都不能被当作默认 US/HK 使用，不能通过 fallback 绕过屏障。

## 6. TCP、UDP 与 L3 完整数据流

### 6.1 加速 TCP Flow

```mermaid
sequenceDiagram
    participant A as Windows 应用
    participant I as 入站 TUN Stack
    participant R as mihomo 规则链
    participant G as GLXFlowAdapter
    participant F as FlowL3Engine
    participant X as GLXRawTransport
    participant N as 现有 NC/Exit
    participant S as 目标服务器

    A->>I: 应用 TCP SYN / 字节流
    I->>R: net.Conn + metadata
    R->>R: fake-ip 反查、DNS mapping、SNI/Host、规则匹配
    R->>G: DialContext(real target, ExitTarget)
    G->>F: 创建出站 TCP endpoint
    F->>F: 分配本地端口并登记五元组 + ExitTarget
    F->>X: 生成 SYN 对应完整 IP 包
    X->>N: GLX raw-IP + 固定 route40
    N->>S: 原始 IP 出网
    S-->>N: SYN-ACK / 返回 IP 包
    N-->>X: GLX raw-IP 返回
    X-->>F: FlowPacketMux 命中并注入出站 netstack
    F-->>G: 第二条 TCP net.Conn ready
    G-->>I: mihomo 双向 copy
    I-->>A: 应用连接继续
```

应用侧 TCP 与互联网侧 TCP 是两条独立连接：

- 入站 TUN Stack 终止应用侧 TCP。
- 出站 `FlowL3Engine` 维护互联网侧 TCP。
- mihomo 在两个 `net.Conn` 之间做 backpressure-aware 双向复制。
- NC 仍只转发出站 netstack 生成的完整互联网侧 IP 报文。

### 6.2 DIRECT TCP Flow

```text
应用 -> Wintun -> 入站 Flow -> metadata/sniff/rules -> DIRECT
     -> mihomo Direct adapter
     -> 显式物理接口 socket
     -> Internet
```

DIRECT 不调用 `RawIPWriter`，不调用 `FlowL3Engine`，也不进入 GLX。Windows 网络切换后，已有 DIRECT TCP socket 通常无法无损迁移；新 Flow 必须使用新的物理接口。这是普通 TCP socket 的正常约束，不应通过自定义 NAT 掩盖。

### 6.3 加速 UDP Flow

UDP 使用同一架构，但以 association 为生命周期：

1. 入站 TUN Stack 创建 UDP Flow/PacketConn。
2. DNS mapping、QUIC sniff、IP/端口规则选择逻辑出口。
3. `GLXFlowAdapter.ListenPacketContext` 在共享出站 netstack 创建 UDP endpoint。
4. 第一次写包前登记本地/远端 tuple 与 ExitTarget。
5. 出站 netstack 生成 UDP IP 包并经 GLX raw-IP 发送。
6. 回包按反向 tuple 注入同一 endpoint。
7. association 关闭后保留短暂 tombstone，防止迟到包误投给新 Flow。

UDP 不承诺网络切换期间无丢包；切换后新数据报必须自动使用恢复后的 GLX underlay。

### 6.4 RAW_IP fallback

以下流量不进入 TCP/UDP Flow-over-L3：

- ICMPv4/ICMPv6。
- GRE、ESP 和其他非 TCP/UDP IP 协议。
- 明确声明保持原始三层语义的企业私网流量。
- 诊断阶段显式选择的 legacy raw-IP 模式。

RAW_IP fallback 继续使用当前 `HandleIPPacket -> RawIPWriter.WriteIPPacket`。TCP/UDP 默认不得回退到这条路径，否则域名规则和 Flow 生命周期会再次被绕开。显式 raw TCP/UDP compatibility 必须先登记 ownership；若与 FlowL3 tuple 冲突，只能拒绝新 Flow，不能把回包同时投递给两个栈。

### 6.5 GLX 回包分发顺序

当前“GLX 回包全部写回 OS TUN”的逻辑必须升级为统一 dispatcher：

```text
GLX returned IP packet
  1. 命中 protected-DNS 临时 tuple（迁移期） -> 对应 DNS PacketConn
  2. 命中 FlowL3 reverse tuple              -> 出站 gVisor netstack
  3. 命中明确 RAW_IP ownership              -> OS TUN writeback
  4. 其他 TCP/UDP                            -> drop + metric
  5. 其他允许的 L3                           -> OS TUN writeback
```

分发顺序必须确定，不能让同一个回包同时进入出站 netstack 和 Windows TUN。

## 7. FlowL3Engine 设计

### 7.1 一个 VNet 地址只创建一个共享栈

`FlowL3Engine` 使用项目已经依赖的 gVisor，并参考 `sing-wireguard.NewStackDevice` 的实现方式，但不能直接把其公开 `DialContext` 当作最终实现，因为本项目必须在 TCP SYN 发出前登记 ExitTarget。

Windows Flow-over-L3 发布包必须使用 `with_gvisor` 构建标签。入站 TUN stack 仍可独立选择 `system|mixed|gvisor`，但出站 FlowL3Engine 固定依赖 gVisor；不带该标签的 Core 遇到 `flow_over_l3` 配置时必须在校验阶段 fail closed，不能静默回退 raw-IP。

推荐新建深模块：

```text
UgreenConnectCore/component/flowl3/
  engine.go          # 小接口和生命周期
  stack_gvisor.go    # gVisor endpoint、TCP/UDP 创建
  route_table.go     # 五元组 -> FlowRouteEntry
  packet_pump.go     # netstack packet <-> GLXRawTransport
  parser.go          # IPv4/IPv6 tuple 解析
  metrics.go         # snapshot 与计数器
```

模块对外只暴露：

```go
type Engine interface {
    DialTCP(ctx context.Context, metadata *Metadata, target ExitTarget) (net.Conn, error)
    DialUDP(ctx context.Context, metadata *Metadata, target ExitTarget) (net.PacketConn, error)
    InjectInbound(packet []byte) bool
    Drain(ctx context.Context) error
    Snapshot() Snapshot
}
```

调用方不应直接操作 gVisor stack、endpoint 或内部 packet channel。

### 7.2 地址模型：使用当前 VNet IP，不新增 NAT

出站 netstack 配置与当前 TUN 相同的 VNet IP，例如 `100.63.1.46/32`。两个地址位于不同的用户态网络命名空间中，不会在 Windows 中重复创建网卡地址。

```text
OS/TUN namespace:       100.63.1.46/32
FlowL3 gVisor namespace: 100.63.1.46/32
```

设计结果：

- NC 继续看到现有受控 VNet 源 IP。
- 不改写 IP 地址或 TCP/UDP 端口。
- 不新增 DIRECT NAT。
- 出站第二条 TCP 会使用新的 ephemeral port，这是透明代理的连接分段，不是 NAT 映射。
- 所有逻辑出口必须共用一个 stack，避免每个出口独立分配出相同本地端口。
- FlowL3 ephemeral port、迁移期 protected-DNS port 和显式 raw TCP/UDP ownership 必须进入同一个全局端口/五元组注册表。建议 FlowL3 使用与当前 Windows dynamic port range 不重叠的受控范围，并在启动时验证；实际 tuple 冲突仍必须 fail closed。

IPv4 是第一阶段和默认发布能力。只有控制面明确下发 VNet IPv6、NC/出口确认支持该源地址并完成返回路径验收后，才创建 IPv6 出站 stack 地址；否则加速 resolver 必须过滤或延迟使用 AAAA，不能用未分配的 IPv6 源地址发送。

### 7.3 FlowRouteEntry

每个互联网侧 Flow 都必须有不可变 ownership：

```go
type FlowRouteEntry struct {
    Protocol        uint8
    Local           netip.AddrPort
    Remote          netip.AddrPort
    Exit            ExitTarget
    PolicyRule      string
    Domain          string
    DomainEvidence  string // fake-ip, dns-mapping, sni, http-host, ip-rule
    CreatedAt       time.Time
    LastActivityAt  time.Time
    State           FlowState
}

type ExitTarget struct {
    Code        string
    SN          string
    NEL         string
    RouteExt    uint8
    RouteLabel  uint32
    Generation  uint64
}
```

`RouteExt/RouteLabel` 必须在 Flow 建立前解析完成并固定。业务包发送过程中禁止再按目的 IP调用 Host 猜 SN，也禁止失败后回退默认出口。

### 7.4 TCP endpoint 创建顺序

标准 `DialContext` 往往在返回前已经发送 SYN。本项目需要对 gVisor endpoint 创建过程做一层受控封装：

1. 创建 endpoint。
2. bind 当前 VNet IP，分配 ephemeral port。
3. 读取实际 local address。
4. 写入 `FlowRouteTable`。
5. 执行 connect，让 SYN 离开 stack。
6. connect 失败时撤销或转为短期 tombstone。

这样 SYN-ACK 到达时，回包 dispatcher 已经知道应注入哪个 stack 和使用哪个 ExitTarget。

### 7.5 Packet pump

出站方向：

1. 从 gVisor link endpoint 读取完整 IP 包。
2. 解析协议和五元组。
3. 查询 `FlowRouteEntry`。
4. 使用 entry 中固定的 ExitTarget 调用 `GLXRawTransport.WritePacket`。
5. ownership 缺失时 fail closed，不允许按默认出口发送。

入站方向：

1. 从 GLX 解封装完整 IP 包。
2. 解析反向五元组。
3. 命中 `FlowRouteTable` 后注入 gVisor link endpoint。
4. 更新活动时间和计数器。

TCP entry 必须覆盖 FIN、RST 和 TIME_WAIT 尾包。`net.Conn.Close()` 后不能立刻删除 entry；应由 endpoint 生命周期或有界 drain/tombstone 机制回收。UDP 使用配置化 idle timeout。

### 7.6 MTU、校验和与队列

- FlowL3 MTU 必须小于等于当前 GLX 可承载的 inner packet MTU，并为 GLX/underlay 头预留空间。
- IPv4/TCP/UDP 校验和由 gVisor 生成；packet pump 只校验，不做地址或端口改写。
- IPv4 分片和 IPv6 PMTU 在单独验收前不得依赖；TCP 首期通过 MSS 控制避免 inner fragmentation。
- packet pump 使用有界队列，按 ExitTarget 统计 backlog/drop，不能让一个异常出口无限占用内存。
- 队列满时允许丢弃 IP 包并交给 inner TCP 重传；UDP 记录明确 drop。不得阻塞 GLX 控制握手、BFD 或网络恢复 worker。
- 配置 reload 不得替换仍被活动 endpoint 使用的 queue/transport；旧 generation 以引用计数进入 draining。

## 8. GLX 模块的最终形态

### 8.1 配置外观保持兼容，内部职责拆分

外部仍可使用 `type: glx`，通过 payload mode 决定能力：

```yaml
glx-data-payload-mode: flow_over_l3
```

内部拆成：

| 模块 | 职责 |
|---|---|
| `GLXFlowAdapter` | 实现 `DialContext` / `ListenPacketContext`，委托给 `FlowL3Engine` |
| `GLXRawTransport` | 当前共享 GLX session、控制握手、BFD、rebind、raw packet send/receive |
| `GLXRawIPAdapter` | legacy raw-IP 和非 TCP/UDP fallback |

`GLX.DialContext` 的新含义是“本地 Flow 进入出站 netstack”，不是“向 NC 发送 CONNECT/stream”。因此它不会改变 NC 协议，也不会恢复已废弃的远端 GLX Flow wire path。

### 8.2 单 NC 多逻辑出口

HK、US adapter 继续复用同一 `(server, port, tunnelID, linkID)` session：

```text
PROXY_HK -> GLXFlowAdapter(target=HK/SN_HK/route40_HK) --+
                                                          +-> shared GLXRawTransport -> one NC session
PROXY_US -> GLXFlowAdapter(target=US/SN_US/route40_US) --+
```

每个 FlowRouteEntry 固定自己的 ExitTarget；packet pump 按 entry 写对应 route header。不能因为 socket 共用就把所有 Flow 回退到默认 US/HK。

### 8.3 不使用 GLX flowID

方案 A 的 Flow 状态完全存在客户端 `FlowL3Engine` 内。NC 仍按 raw-IP 处理，因此：

- GLX data frame 继续使用当前 no-flow 语义。
- 不新增 OPEN/ACK/DATA/FIN wire message。
- 不依赖 NC 保存客户端 Flow 表。
- route40 继续位于当前 GLX route header。

## 9. DNS、whiteDns、fake-ip 与嗅探

### 9.1 fake-ip 为什么在新架构中可用

当前 raw-IP 架构不能使用 fake-ip 作为 GLX 目标，因为 `198.18.x.x` 会被当成真实 IP 发到 NC。Flow-over-L3 中，fake-ip 只用于把应用连接稳定关联回域名：

```text
应用收到 fake-ip
  -> 连接进入入站 TUN Stack
  -> mihomo 根据 fake-ip mapping 恢复域名
  -> 规则选择 PROXY_US / PROXY_HK / DIRECT
  -> GLXFlowAdapter 使用分组 resolver 得到真实目标 IP
  -> 出站 netstack 只生成真实目标 IP 包
```

必须增加硬防线：metadata 的目标仍属于 fake-ip range 且没有可恢复 Host 时，返回 `FLOW_L3_FAKEIP_WITHOUT_HOST`，禁止发送。

### 9.2 whiteDns 的最终职责

Flow-over-L3 不再维护 Host 动态真实 IP 池。whiteDns 只是 Core DNS resolver 的分组上游：

1. Host 把有效白名单域名渲染为 `nameserver-policy`，上游形如 `udp://<whiteDns>:53#PROXY_US`。
2. 应用 DNS 请求或 `GLXFlowAdapter` 恢复 fake-IP 目标时，Core 调用 mihomo resolver。
3. mihomo DNS cache 按响应 TTL 保存答案；TTL 到期后的下一次查询重新走同一 group whiteDns。
4. Core 得到真实 A/AAAA 后，只把选中的地址固定到当前 TCP Flow 或 UDP association；活动 Flow 中途不因 DNS 刷新漂移目标。
5. 查询必须经规则指定的 GLX ExitTarget，诊断记录 domain、upstream、exit、generation、route40 和结果。

Flow 模式明确删除以下对象：

- `WhiteDomainRefreshCoordinator` 的周期预解析任务。
- `acc-white-domain-ip-pool.json` 持久化池。
- 由池生成的 `hosts`、动态 `IP-CIDR` provider 和 `white-dns-dynamic/bootstrap` Route Plan group。
- whiteDns 刷新触发的 Core reload、Windows 路由更新或全局连接状态变化。

legacy `raw_ip` 因为没有 Flow 域名上下文，仍可保留旧动态池作为兼容入口；该兼容逻辑不得在 `flow_over_l3` 中启动。

### 9.2.1 whiteDns 与连接状态完全解耦

```text
全局 CONNECTED 门槛：Core/GLX transport、RequiredExitSet、FlowL3Engine、TUN
单次域名解析结果：成功 -> 建立该 Flow；失败 -> 仅该 Flow 返回解析错误/重试
```

Flow 模式没有 `WHITE_DNS_READY` 全局门槛，也没有后台 pool generation。DNS timeout、SERVFAIL 或 TTL 过期不能把 Host 状态改成 `APPLYING_CORE_CONFIG`、`WHITE_DNS_REFRESHING` 或 `DEGRADED`，不能重载 YAML、关闭 TUN、重建 NC，也不能让 DIRECT 和其他出口断网。

网络切换后，Host 只等待 GLX underlay 和 RequiredExitSet 恢复，再回到 `CONNECTED`。Core 的已有 DNS cache 按 TTL 自然失效；新查询通过已恢复的 GLX 出口重试，不再由 Host 全量强刷所有白名单域名。

### 9.3 whiteDns 最终查询路径

```text
应用 DNS / fake-IP outbound resolve(domain)
  -> mihomo nameserver-policy 命中该 domain
  -> 选择 whiteDns#PROXY_xx
  -> Core FlowL3 UDP endpoint 固定 ExitTarget
  -> GLX raw-IP -> NC -> 对应出口 -> whiteDns
  -> 回包注入 FlowL3Engine
  -> mihomo TTL cache 保存答案
  -> GLXFlowAdapter 仅把真实 IP 交给出站 gVisor
```

whiteDns upstream 已经是 IP，不需要先解析 upstream 域名。查询失败禁止回退 Host 物理 UDP；失败范围只限当前 DNS 请求或当前待建立 Flow。

### 9.4 域名证据与规则判定优先级

本节定义一条新 TCP Flow 或 UDP association 在 outbound dial 之前如何得到唯一路由结果。原列表不是七类并列的 mihomo 规则，而是两个不同问题：

- **证据采集顺序**：当 TUN 只看到目标 IP 时，如何恢复应用原本访问的域名。
- **策略胜出顺序**：拥有域名、IP、端口等 metadata 后，哪条规则最终选择 `DIRECT`、具体 `GLXFlowAdapter` 或 `REJECT`。

域名黑名单在策略上可以是高优先级，但执行上必须先恢复域名才能匹配。因此不能把“黑名单优先”误解为“不做 DNS mapping 就先匹配域名黑名单”。

#### 9.4.1 一次路由判定的固定阶段

```text
冻结 active generation 和入站 metadata
  -> 检查可在 L3/进程维度立即识别的硬保护目标
  -> 收集可信域名证据
  -> 按策略优先级寻找第一个决定性规则
  -> 必要时使用静态 IP/CIDR、GEOIP 或端口规则回退
  -> 使用 Mode/Direction 尾规则兜底
  -> 冻结 PolicyRule + DomainEvidence + ExitTarget
  -> 建立 Flow
```

“第一个决定性规则”指第一个产生 `DIRECT`、`GLX:<group>` 或 `REJECT` 动作的规则。fake-ip 反查、DNS mapping 和 sniff 只产生证据，本身不是出口动作，因此不会让规则链提前停止。

#### 9.4.2 阶段 A：不可被 Mode 覆盖的硬保护

先使用当前已有的目标 IP、端口、进程、接口和 socket ownership 识别：

- NC/GLX underlay endpoint、CC、MQTT、NEL 和 Host/Core 控制连接。
- whiteDns upstream 及其 bootstrap 路径。
- 物理 DNS、当前网关、DHCP、局域网和明确的 protective exclude。
- 必须拒绝的 fake-ip 泄漏、自环或无效目标。

这些项是数据面安全不变量，对 Mode 0/1/2 都生效。它们与“业务全局黑名单”不是一回事：Mode 0 可以忽略业务黑白名单，但绝不能忽略保护性路由。硬保护命中后立即 `DIRECT` 或 `REJECT`，不再进入业务 group 判定。

#### 9.4.3 阶段 B：收集原始域名证据

只有硬保护未命中时才处理业务 Flow。域名证据按以下信任顺序收集：

1. **fake-ip 精确反查**：例如 `198.18.0.12 -> www.google.com`。该 mapping 与本次应用连接直接绑定，是首选证据。
2. **Core 可信 DNS mapping**：使用 Core 已观测的 DNS 请求与返回地址关系，恢复 original domain。网卡系统 DNS 的未受保护解析结果不得标记为 trusted mapping。
3. **pre-dial sniff**：前两项没有可用域名时，在 outbound dial 之前从 TLS SNI、HTTP Host 或 QUIC Initial 尝试恢复域名。SNI/Host 只能转化为域名 metadata，不能由报文直接指定 SN、NEL 或 route40。

已有 fake-ip 精确反查时，sniff 只用于一致性校验，不得静默覆盖 original domain。DNS mapping 与 sniff 冲突时，保留高信任证据并记录 `DOMAIN_EVIDENCE_CONFLICT`；不允许因为后出现一个 SNI 就把已选 US 的 Flow 切到 HK。

ECH、无法解析的 QUIC、纯 IP 访问或 sniff timeout 都可能导致本阶段没有域名。这不是全局错误，后续只能使用静态 IP/CIDR、GEOIP、端口和 Mode 尾规则；Flow 模式不再用一个长期 Host IP 池猜域名归属。

#### 9.4.4 阶段 C：使用域名做业务策略判定

只要阶段 B 得到 original domain，就使用同一 active generation 中已编译的 provider 按以下顺序判定：

1. **业务全局黑名单**：Mode 1/2 中命中后 `DIRECT` 或按策略明确 `REJECT`；它覆盖所有 group 白名单。Mode 0 按“唯一出口全转”语义跳过业务黑白名单。
2. **明确 domain/group ownership**：域名命中某个白名单 group 时，选择该 group 已提交的 `GLXFlowAdapter` 和不可变 `ExitTarget`。例如 `www.google.com -> US_GROUP`、`www.gov.hk -> HK_GROUP`。
3. **group exit-deny**：域名属于 group，但该 group 当前禁止使用某出口时，按显式策略拒绝或回退；禁止默认改用另一个国家出口。

同一 domain 在同一 generation 内同时归属多个互斥 group，或同时命中 allow/deny 且没有显式冲突策略时，应在 pending config 校验阶段拒绝发布。运行期仍遇到歧义时记录 `DOMAIN_GROUP_CONFLICT` 并 fail closed，不能猜默认 HK 或 US。

#### 9.4.5 阶段 D：无明确域名 group 时的回退证据

阶段 C 没有产生决定性动作时，继续按以下顺序：

1. **静态 IP/CIDR**：匹配显式 IP 白名单、IP 黑名单、企业网段或特殊目标。
2. **GEOIP 和端口规则**：用于 CN/非 CN、特定协议或端口的通用回退，不得覆盖前面已确认的 domain/group ownership。

应用若绕过本地 DNS、没有 fake-IP/DNS mapping、SNI 又不可见，单靠一个共享 CDN IP 无法可靠恢复原始域名。此时按静态 IP/GEOIP/Mode 规则处理或 fail closed，禁止恢复 Host 动态池并猜测国家出口。

#### 9.4.6 阶段 E：Mode/Direction 尾规则

只有前面没有任何决定性命中时才进入尾规则：

| 模式 | 未命中流量的最终动作 |
|---|---|
| Mode 0 全转 | 使用唯一默认 `GLXFlowAdapter`；域名证据仍用于将 fake-ip 解析为真实 IP，但不参与业务 group 分流 |
| Mode 1, Direction=0 | CN `DIRECT`，其余使用默认 GLX 出口 |
| Mode 1, Direction=1 | CN 使用默认 GLX 出口，其余 `DIRECT` |
| Mode 2 定向加速 | 未命中白名单的业务流量 `DIRECT` |

#### 9.4.7 Flow 冻结、sniff 时序与冲突规则

- domain sniff 必须在 outbound dial 和 `FlowRouteEntry` 登记之前完成，才能影响本 Flow 的规则选择。
- 一旦决定 `DIRECT` 或某个 `ExitTarget` 并开始建立 Flow，后续 SNI/Host、DNS 刷新、whiteDns TTL 变化和新 generation 都不得改变该 Flow 的出口。
- 后到证据只用于诊断和更新新 Flow 可用的 mapping，不触发活动 TCP 跨国家迁移。
- 规则命中时必须同时记录 `matchedRule`、`domain`、`domainEvidence`、`ownershipSource`、`action`、`ExitTarget` 和 `generation`，不能只记录“走了 PROXY_US”。

#### 9.4.8 典型判定示例

| 场景 | 判定过程 | 结果 |
|---|---|---|
| Core 访问 NC endpoint | L3 目标命中硬保护 | 物理接口 `DIRECT`，不进入 GLX 业务规则 |
| Google fake-ip | `198.18.0.12 -> www.google.com` -> `US_GROUP` -> group resolver 取得真实 IP | 固定 US `ExitTarget`，GLX 只发送真实 Google IP |
| Google 真实 IP，无 DNS mapping | pre-dial TLS SNI 得到 `www.google.com` -> `US_GROUP` | 固定 US `ExitTarget` |
| Google 真实 IP，ECH 且无 DNS mapping | 无域名 -> 只能检查静态 IP/GEOIP/Mode 尾规则 | 无明确静态规则时不能保证识别为 Google；禁止靠旧动态池猜 US |
| 知乎，Mode 1 Direction=0 | 无业务白名单 -> `GEOIP,CN` | mihomo native `DIRECT` -> 物理网卡 |
| DeepSeek，Mode 2 | 无白名单和特殊 IP 规则 -> Mode 2 tail | mihomo native `DIRECT` |
| Google，Mode 0 | 恢复域名并解出真实 IP -> 跳过业务 group 规则 -> Mode 0 tail | 唯一默认 GLX 出口 |

### 9.5 控制面 DNS

Host 登录、CC、MQTT、NEL、下载和 GLX endpoint 继续使用物理接口硬旁路与物理 DNS。它们不得进入业务 fake-ip、FlowL3Engine 或业务规则。

## 10. 三种 Mode 的最终语义

Windows Route Plan 对三种 Mode 都只负责全量业务 TUN 和保护性排除。业务出口完全由 Flow 规则决定。

| Mode | TCP/UDP 规则语义 | 非 TCP/UDP |
|---|---|---|
| `0` 全转 | 忽略业务黑白名单，全部使用唯一默认 `GLXFlowAdapter` | 默认 GLX raw-IP，保护目标除外 |
| `1` 全加速，Direction=0 | 全局黑名单 DIRECT；白名单走指定 group；CN DIRECT；其余默认 GLXFlowAdapter | 按明确 L3/IP 策略处理 |
| `1` 全加速，Direction=1 | 全局黑名单 DIRECT；白名单走指定 group；CN 默认 GLXFlowAdapter；其余 DIRECT | 按明确 L3/IP 策略处理 |
| `2` 定向加速 | 全局黑名单 DIRECT；白名单走指定 group；未命中 DIRECT | 默认 DIRECT 或明确 RAW_IP 策略 |

固定规则顺序如下。该列表只表示“策略胜出顺序”；域名恢复、证据信任级别、冲突处理和 Mode 0 例外必须按 9.4 节执行，不得仅根据下列简表实现：

```text
保护性 DIRECT/REJECT
-> 全局黑名单 DIRECT
-> 明确 group 白名单 domain/IP/port
-> group exit-deny 冲突处理
-> GEOIP / IP / port
-> Mode/Direction tail
```

Mode 0 只有一个逻辑出口，不编译业务黑白名单。Mode 1/2 的 HK/US 等 group 使用各自不可变 ExitTarget。

## 11. Host 与配置合同

### 11.1 DataplaneSpec 成为唯一权威

Host 应先生成结构化 `DataplaneSpec`，再渲染 YAML；不能让 Core、route resolver、whiteDns 和 YAML 分别猜 generation。

概念结构如下：

```yaml
ugreenconnect-dataplane:
  schema-version: 1
  mode: flow_over_l3
  generation: 17438593841407742836
  required-exit-set: [HK, US]
  vnet-ipv4: 100.63.1.46/32
  flow-l3:
    stack: gvisor
    mtu: 1400
    tcp: true
    udp: true
    raw-ip-fallback: true
  transport:
    server: 61.145.124.80
    port: 2288
    tunnel-id: 275
    link-id: 276
  exits:
    - code: HK
      sn: 0080ab0e7608e4c2cc1a759ed0569fa7
      nel: 19.13.0
      route-ext: 0
      route-label: 19923152
    - code: US
      sn: 6c5a54051bff0ac5b4a39d7388d9e7a0
      nel: 19.17.0
      route-ext: 0
      route-label: 19923216
      default: true
```

以上是目标内部合同，不代表当前 Core 已支持该 YAML 字段。实施时应加入正式解析结构，并以 schema version 做兼容校验。

### 11.2 GLX proxy 渲染

每个逻辑出口仍生成一个 proxy，但 payload mode 改为：

```yaml
- name: PROXY_US
  type: glx
  glx-data-payload-mode: flow_over_l3
  target-exit-code: US
  target-exit-sn: 6c5a54051bff0ac5b4a39d7388d9e7a0
  target-generation: 17438593841407742836
  target-nel: 19.17.0
  target-route-ext: 0
  target-route-label: 19923216
```

同一 generation 内，`required-exit-set` 中所有被规则引用的 ExitTarget 必须在配置提交前同时具备完整 route evidence。缺失 HK route 时，不能提交只包含 US 的部分配置；HK Flow 也不能回退 US。

### 11.3 active/pending 原子事务与出口屏障

配置切换固定为：

```text
收到新策略
  -> 构建 pending DataplaneSpec
  -> 编译规则/provider
  -> 根据最终规则冻结 RequiredExitSet
  -> 等待 MQTT subscription 和 fresh remote-exit snapshot
  -> 并行预热 RequiredExitSet 中的全部 ExitTarget
  -> ALL_REQUIRED_EXIT_TARGETS_READY?
   否 -> 保持 EXIT_TARGETS_PENDING，等待路由事件/重试
       是 -> Core 校验完整 pending config
            -> 激活必要 GLX/FlowL3 能力
            -> 原子提交 active generation
            -> 开启业务 TUN 捕获和新 Flow
            -> 新域名请求由 Core 按 TTL 通过 protected whiteDns 解析
            -> 新 Flow 使用新 generation
            -> 旧 Flow 按旧 ExitTarget drain
```

`MQTT connected` 本身不是出口 ready；必须确认订阅完成并拿到属于当前 network generation 的新鲜 remote-exit snapshot。route record 写入 runtime cache 也不是 ready；还必须完成 GLX/NC session 注册和 resolver 一致性校验。

失败时丢弃 pending，active Core、TUN、FlowL3Engine、route resolver 和运行时缓存保持不变。若只是某个出口晚到，不应把 pending 标记为永久失败；收到对应 route event 后继续同一 generation 的预热和提交流程。只有超时或快照明确失效时才 abort，并输出具体 `ExitTarget`、generation、阶段和等待时长。Flow-over-L3 的 whiteDns 在具体域名请求中按需执行；legacy `raw_ip` 只有在 L3 规则依赖动态 IP 时才把对应 pool 纳入 pending。

### 11.4 热更新边界

以下变化不得重建 TUN 或共享 FlowL3Engine：

- 黑白名单内容或 provider digest。
- Core DNS cache 中的 whiteDns TTL 答案变化。
- Mode/Direction 规则更新。
- 默认出口变化但 VNet 地址和 GLX transport identity 不变。
- Wi-Fi/有线/热点切换。

只有以下变化允许重建 FlowL3Engine：

- VNet IP/地址族变化。
- `flow_over_l3` 与 legacy `raw_ip` 模式切换。
- gVisor stack 的不可热更新核心参数变化。
- Core 进程退出或显式全量重置。

### 11.5 安全与隔离合同

- ExitTarget 只能来自已提交的 DataplaneSpec 和规则选中的逻辑 adapter，应用输入、域名、SNI 或目标 IP不能直接指定 route40。
- FlowRouteEntry 中的 SN、NEL、route label 和 generation 必须作为整体校验，禁止字段混用不同快照。
- 出站 packet 的源地址必须等于当前 FlowL3 VNet 地址；发现其他源地址时立即拒绝并进入 degraded。
- GLX 回包必须先通过当前 link/local route 校验，再进入 tuple dispatcher。
- fake-ip、TUN DNS、loopback、multicast 和 unspecified 地址不得作为 GLX 真实目标。
- runtime 日志不得输出 Host API secret、MQTT token 或 DNS 认证信息。

## 12. 生命周期与故障恢复

### 12.1 两阶段启动

为了避免 TUN 已全量接管但 Flow 数据面尚未可用，启动分为：

```text
BOOTSTRAP_READY
  -> PROTECTIVE_ROUTE_READY
  -> CONTROL_PLANE_READY
  -> REQUIRED_EXIT_SET_FROZEN
  -> EXIT_TARGETS_PENDING
  -> GLX_TRANSPORT_READY
  -> ALL_REQUIRED_EXIT_TARGETS_READY
  -> FLOW_L3_STACK_READY
  -> CORE_RULES_READY
  -> TUN_CAPTURE_READY
  -> DATA_PLANE_READY / CONNECTED
```

`EXIT_TARGETS_PENDING` 是正常的等待态，不是可以绕过的错误态。业务全量 TUN
路由应最后提交；任一必需出口的 SN/NEL/route40/routeLabel 尚未完成时，不得提交
Flow 业务配置、开启 TUN 捕获或宣称 `CONNECTED`。Flow 模式没有
`WHITE_DNS_READY` 阶段；路由晚到后必须自动从 pending 继续，域名 DNS 在具体请求
发生时由 Core 解析。legacy `raw_ip` 只有在 L3 规则确实依赖动态池时才把对应 group
标记为 pending。

### 12.1.1 whiteDns 按需解析合同

```text
Core/RequiredExitSet ready
  -> commit Flow/TUN active generation
  -> CONNECTED
  -> new domain flow
       -> Core resolver cache hit: 使用 TTL 内答案
       -> cache miss/expired: whiteDns#PROXY_xx 查询
       -> 成功: 固定真实 IP 到该 Flow
       -> 失败: 只终止/重试该 Flow
```

Flow 模式禁止创建 Host coordinator、禁止读写 pool JSON、禁止从 DNS 回调调用
`tryApplyDataPlaneAfterRuntimeUpdate`。legacy `raw_ip` 的 coordinator/readiness 合同保留
在兼容分支中，不能影响 Flow 状态机。

### 12.1.2 MQTT 运行时身份与启动时序

MQTT 的 broker 认证、协议会话身份和业务设备身份必须分开：

| 层级 | 来源 | 用途 |
|---|---|---|
| broker 认证 | 配置中的 username/password | MQTT broker 登录 |
| 协议会话身份 | `<registeredSerial>_jsEc_js` | MQTT CONNECT ClientID |
| 业务设备身份 | 当前账号 registered serial | payload `id`、device topic、NEL/route ownership |

固定 `edge-gateway-001` 和配置 `deviceId` 不再参与运行时身份。Host/Core 空闲启动时，embedded gateway 只加载 broker 参数并进入 `WAITING_IDENTITY`，不创建 Paho client、不建立 broker TCP。登录预热拿到真实 registered serial 后，唯一的 identity builder 同时生成：

```text
ClientID:                <SN>_jsEc_js
本机 EC topic:           devices/<SN>_jsEc_js/message
远端出口 topic:          devices/<SN>_jsExit_js/message
```

随后只创建一个 MQTT client，同时承载 jsEc 本机 NEL 上报和 jsExit 远端出口查询。HK/US 是业务出口角色，不是独立 MQTT session。

```text
Host 启动
  -> gateway WAITING_IDENTITY
  -> 登录/恢复有效 session
  -> UgreenConnect register 得到 registered serial
  -> BuildMQTTIdentity(SN)
  -> 创建 Paho + physical bypass TCP/TLS
  -> CONNECT(SN_jsEc_js)
  -> 订阅 jsEc/jsExit
  -> 获取 fresh remote-exit snapshot
  -> RequiredExitSet 预热
```

同一 SN 的 MQTT EOF 自动重连、Wi-Fi 切换和 Core reload 继续使用同一个 ClientID，不重建身份。logout、账号替换或 SN 改变时，gateway 必须先摘除旧 client，使旧回调立即失效；再递增 session generation，清空旧订阅、device map、pending NEL、return-path 和 retry event，最后为新 SN 创建 Paho client。该要求取代旧方案中“账号切换只清状态但保留同一个 broker client”的决定。

`mqtt-gateway.json` 只保留 broker、认证、TLS 和定时参数。升级遗留的 `clientId/deviceId` 允许解析但必须忽略；Windows 新产物必须删除这两个字段。health 至少输出 `protocolClientID` 和 `sessionGeneration`。动态身份消除固定 ClientID 碰撞风险，但若仍出现 `mqtt connection lost: EOF`，仍需通过 broker/LB 日志或管理员抓包判断远端关闭原因，不能把所有 EOF 都归因于 ClientID。

`mqttReady` 必须跟随真实 broker 生命周期实时更新，不能停留在 Host 启动时的第一次 health 快照。embedded gateway 在 `WAITING_IDENTITY`、client 创建、Paho `OnConnect`、`ConnectionLost`、Stop 和 Reset 时产生 health 事件；Host 通过容量为 1 的 latest-wins 队列异步写入 `host-runtime.json`。Paho 回调不得直接执行磁盘 I/O。该值只表示 MQTT 控制面当前是否连上：EOF 可以把 `mqttReady` 置为 `false`，自动重连后再恢复为 `true`，但两次转换都不得修改 `CONNECTED`、重启 Core、重建 TUN 或回滚 Flow 数据面。

### 12.2 配置 reload

- 同一 VNet/transport 下复用 FlowL3Engine 和 GLX session。
- 新规则只影响新 Flow。
- 旧 FlowRouteEntry 保留原 ExitTarget 和 generation，直到 Flow 结束。
- Host route resolver 必须保留 draining generation，或者由 Core 直接使用已固定 route label，避免每包回查 Host。
- 普通 provider 更新不允许关闭活动 TCP Flow。

### 12.3 Wi-Fi/物理网络切换

复用当前 network generation 修复，但恢复顺序扩展为：

```text
检测新物理网络
  -> Route Plan 更新 NC/控制面保护路由
  -> 发布 READY physical egress snapshot
  -> GLX UDP underlay 绑定新物理源地址
  -> GLX handshake ready
  -> 恢复 FlowL3 packet pump
  -> DATA_PLANE_READY
```

FlowL3Engine、VNet IP 和五元组表保持不变。underlay 短暂中断时，互联网侧 gVisor TCP 会按标准 TCP 重传，因此已有加速 TCP Flow 有机会跨 Wi-Fi 切换继续存活。UDP 允许丢包但必须恢复后继续工作。

物理 GLX socket 仍必须显式绑定经 Route Plan 验证的物理地址，禁止绑定 VNet/TUN/fake-ip 地址。

### 12.4 断开顺序

```text
DISCONNECTING
  -> Flow ingress 停止接受新 Flow
  -> FlowL3Engine 标记 DRAINING
  -> 关闭/排空 TCP、UDP endpoint 和 packet pump
  -> drain GLX session/read loop
  -> 应用 idle Core config，关闭 TUN
  -> DISCONNECTED
```

FlowL3 drain 或 GLX drain 超时都必须停止 Core 作为 fallback，不能先关 TUN 后继续回注。

## 13. 当前代码库的具体修改面

### 13.1 UgreenConnectCore

| 文件/模块 | 目标修改 |
|---|---|
| `listener/sing/sing.go` | flow mode 下 TCP/UDP 全部进入标准 handler；删除“命中 GLX 就重组 UDP raw 包”的主路径 |
| `third_party/sing-tun/tun.go` | 把 boolean `ShouldHandleIPPacket` 收敛为明确 disposition；flow mode 的 TCP/UDP 固定走 Flow |
| `third_party/sing-tun/stack_system.go` | flow mode 禁止 TCP packet 早期 raw dispatch；只保留非 TCP/UDP fallback |
| `tunnel/tunnel.go` | 移除 GLX 到达 native path 就一律 `RAW-POLICY-MISS` 的判断；改为按 adapter flow capability 判断 |
| `adapter/outbound/glx.go` | 将 session/transport 与 adapter 逻辑拆分；接受 `flow_over_l3` payload mode |
| `adapter/outbound/glx_frame_writer.go` | 使用池化最终帧消费 PacketView；保持原 GLX data frame wire format |
| `adapter/outbound/glx_flow_l3.go` | 新增 `DialContext`、`ListenPacketContext`，委托 `FlowL3Engine` |
| `component/flowl3/*` | 共享 gVisor stack、route table、PacketView packet pump、引用释放、drain 和 snapshot |
| `tunnel/rawip.go` | 将全局回包注入升级为 FlowPacketMux + RAW_IP ownership dispatcher |
| `tunnel/dns_rawip_udp.go` | 迁移期保留；最终 whiteDns UDP 归并 FlowL3Engine |
| `dns/protected.go` | 使用明确 ExitTarget 的 FlowL3 UDP resolver，输出 route evidence |
| `config/config.go` | 增加版本化 DataplaneSpec/FlowL3 配置解析与一致性校验 |
| `hub/route/runtime.go` | 增加 FlowL3 runtime、flow count、tuple miss、queue、drain 和 target generation 状态 |
| `listener/sing_tun/server.go` | 网络切换时保留 FlowL3Engine，仅协调 GLX underlay pause/resume |

现有 `glx.go` 已经很大。Flow-over-L3 不应继续把所有实现堆进该文件；应让 `GLXFlowAdapter` 成为薄 adapter，复杂性集中在 `component/flowl3` 深模块中。

### 13.2 UgreenConnectHost

| 文件/模块 | 目标修改 |
|---|---|
| `main.go` | `glx-data-payload-mode` 接受 `raw_ip|flow_over_l3`；增加 feature flag、readiness 和 drain 编排 |
| `ctrl_plane.go` | 渲染 FlowL3 DataplaneSpec、完整 ExitTarget 和标准 Flow 规则 |
| `route_resolver.go` | active/pending/draining generation；返回固定 NEL/route40，不按目标 IP猜出口 |
| `white_domain_ip_pool.go` | 只服务 legacy `raw_ip`；Flow 模式直接跳过并清理旧快照 |
| `white_domain_refresh.go` | 只服务 legacy `raw_ip`，不得从 Flow 模式启动 |
| `windows_route_plan.go` | 保持全量 TUN + protective excludes，不增加业务 `/32` 路由 |
| `network_recovery.go` | GLX ready 后直接恢复 Flow 状态；不强刷 Host whiteDns、不切全局状态 |
| `runtime_cache.go` | 持久化 active DataplaneSpec digest，不把 pending 提前发布为 active |
| `UgreenConnectRuntimeContract` | 增加跨 Host/Core 的 schema、状态和错误码 |

### 13.3 不需要修改的远端模块

- NC GLX raw-IP listener。
- NC 当前 route40 转发。
- 出口设备当前 L3 出口能力。
- GLX data frame 的 wire format。

需要通过兼容测试证明：出站 netstack 生成的源 VNet IP、校验和、MTU、分片和返回路径与现有 NC 完全兼容。

## 14. 分批实施计划

### 批次 0：冻结合同和建立基线

- [x] 定义版本化 `DataplaneSpec`、`ExitTarget`、FlowRouteEntry 和 runtime snapshot。
- [x] 增加 `raw_ip|flow_over_l3` feature flag，默认仍为 `raw_ip`。
- [ ] 建立当前 raw-IP 的吞吐、首包、CPU、内存、连接数和网络切换基线。
- [ ] 建立 Mode 0/1/2 当前流量矩阵和可自动判断的回归脚本。
- [x] 固定 NC 不改协议和“不做 DIRECT NAT”的架构测试。

**完成门槛**：合同可以独立评审，旧模式行为和性能有可重复基线。

### 批次 1：恢复纯 Flow + DIRECT 闭环

- [x] flow mode 下禁用 TCP/UDP L3 早期截流。
- [x] 删除 UDP 命中 GLX 后重新拼 raw UDP 包的正式路径。
- [x] 保留标准 fake-ip、DNS mapping、sniffer、规则和 native DIRECT。
- [x] 加入 adapter capability 判断，避免用“是否实现 RawIPWriter”推断是否可走 Flow。
- [ ] 只配置 DIRECT，验证 TCP、UDP、DNS 和所有 Mode 的未加速流量。

**完成门槛**：百度、知乎、DeepSeek、元宝等 DIRECT 网站从 TUN Flow 进入物理 socket，Core 不出现 raw packet invariant drop。

### 批次 2：单出口 IPv4 TCP 垂直切片

- [x] 新建 `component/flowl3` 和共享 gVisor stack。
- [x] 实现 TCP endpoint 在 SYN 前登记五元组。
- [x] 实现 outbound packet pump 和 inbound FlowPacketMux。
- [x] `GLXFlowAdapter.DialContext` 接入一个默认出口。
- [x] 复用现有 GLX session、route label 和网络重绑。
- [ ] 加入 MTU/MSS、checksum、FIN/RST/TIME_WAIT 测试。

**完成门槛**：无需修改 NC，单出口 IPv4 TCP 可访问 Google；GLX 收到真实目标 IP，fake-ip 不离开客户端。

### 批次 3：多逻辑出口和域名规则

- [x] FlowRouteEntry 固定完整 ExitTarget。
- [x] HK/US 复用单 NC session，按 Flow 使用不同 route40。
- [x] 接入 fake-ip mapping、SNI/HTTP Host 和 Core whiteDns TTL resolver。
- [x] Host 根据最终规则冻结 `RequiredExitSet`，并在所有出口的 route evidence 注册完成后才允许提交 Flow 配置。
- [x] 路由晚到时唤醒同一 pending generation 自动继续；缺失出口不得回退默认 US/HK。
- [ ] 实现 active/pending/draining generation。
- [x] Mode 0/1/2 规则全部切到 Flow 语义。

**完成门槛**：Google 走 US、港府走 HK、普通网站 DIRECT；缺少 HK route 时只让 HK Flow fail closed。

### 批次 4：UDP、QUIC 和 protected whiteDns 归并

- [x] 实现 FlowL3 UDP endpoint、association 和 idle cleanup。
- [x] 实现 QUIC sniff 可用时的域名规则；ECH/无法嗅探时回退静态 IP/GEOIP/Mode 规则。
- [x] protected whiteDns 改用 FlowL3 UDP。
- [x] 删除或降级现有独立 raw UDP tuple 主路径。
- [x] Flow 模式删除 Host pool/coordinator；验证 DNS TTL cache 和按 Flow 失败隔离。

**完成门槛**：UDP DNS、HTTP/3/QUIC 和普通 UDP 可按 HK/US/DIRECT 分流，切网后无永久失效和 tuple 泄漏。

### 批次 5：RAW_IP fallback 与完整生命周期

- [x] ICMP、GRE/ESP 和企业 L3 流量继续进入 RawIPWriter。
- [x] 明确 Flow、protected DNS、RAW_IP 回包分发优先级。
- [x] 配置 reload 不关闭活动 Flow。
- [x] Wi-Fi/热点/有线切换保留 FlowL3Engine。
- [x] 实现 FlowL3 -> GLX -> TUN 的完整 drain 顺序。
- [ ] 增加进程退出、Core crash 和 route generation 回收测试。

**完成门槛**：TCP/UDP Flow 与非 TCP/UDP raw-IP 可以同时工作；20 次连续网络切换无 goroutine、endpoint、tuple、socket 或 TUN 泄漏。

### 批次 6：性能、灰度和默认切换

- [ ] 对比 raw-IP 与 Flow-over-L3 的 P50/P95/P99、吞吐、CPU、内存和 GC。
- [x] 删除 gVisor PacketBuffer 提前展平，使用有明确生命周期的 PacketView。
- [x] GLX 常规数据帧改为池化单次合并，并增加 legacy writer fallback。
- [x] GLX 返回方向删除 read buffer 到临时 payload 的中间复制。
- [x] 逐包成功日志改成采样，增加 queue/copy/pool runtime 指标。
- [x] 增加帧组装 benchmark、PacketBuffer release 测试和 tagged race 回归。
- [ ] 在真实 NC 测量 `connMu` 竞争和 GLX `pktSeq` 重排序风险，再决定是否引入 transport snapshot/多 worker。
- [ ] Windows vectored UDP 只作为 feature-flag 实验，必须证明一个 iovec 集合严格对应一个 datagram 并提供池化回退。
- [ ] 为 packet queue、Flow 数量、UDP association 和 DNS cache 设置硬上限（除统一 DNS cache 审计外，其余本地队列与 ownership 上限已完成）。
- [x] 提供账号、设备或环境级 feature flag。
- [ ] 支持一键回退 legacy raw-IP，回退必须清理 FlowL3 状态。
- [ ] 完成 Windows release、安装升级和长稳测试。
- [ ] 达到门槛后把 `flow_over_l3` 设为默认。

**完成门槛**：生产灰度指标稳定，回滚可在一次配置提交内完成，旧 NC 全部兼容。

## 15. 测试与验收矩阵

### 15.1 功能矩阵

| 场景 | 预期 |
|---|---|
| Mode 0 | 所有业务 TCP/UDP 经默认 GLXFlowAdapter；业务黑白名单不参与 |
| Mode 1 Direction 0 | CN DIRECT，非 CN 默认 GLX；显式 HK/US 白名单覆盖尾规则 |
| Mode 1 Direction 1 | CN 默认 GLX，非 CN DIRECT；显式白名单覆盖尾规则 |
| Mode 2 | 仅白名单进入对应 GLX；其他业务 DIRECT |
| Google | whiteDns 获取真实 IP，规则选 US，GLX 包目标为真实 Google IP |
| `www.gov.hk` | 规则选 HK，route label 为 HK target |
| 百度/知乎/DeepSeek/元宝 | 按当前 Mode 命中 DIRECT 或默认出口，不出现 raw capability drop |
| fake-ip | 仅出现在应用到入站 Flow；GLX 日志中不得出现 `198.18.0.0/15` 目标 |
| SNI/HTTP Host | 无 DNS mapping 时可在 outbound dial 前影响规则 |
| whiteDns | query evidence 包含 domain、upstream、exitSN、generation、route40 |
| ICMP | 不经过 FlowL3 TCP/UDP，按 RAW_IP 策略工作 |

### 15.2 Flow 生命周期

- TCP connect success/refused/timeout。
- TCP half-close、FIN、RST、TIME_WAIT 和迟到包。
- UDP request/response、多目标、idle timeout 和迟到包。
- 同一目标并发连接的本地端口唯一性。
- 同一目标同时经 HK/US 规则建立 Flow 时，route40 不串。
- config reload 后旧 Flow 保持旧 target，新 Flow 使用新 target。
- fake-ip mapping 清理后已有 Flow 不被错误改写。

### 15.3 故障注入

- GLX underlay 写失败、BFD timeout、网络 generation 抢占。
- Route Plan 未 READY 时禁止新 GLX dial。
- Wi-Fi A -> Wi-Fi B、Wi-Fi -> 有线、断网恢复、睡眠唤醒。
- whiteDns timeout、SERVFAIL 和 TTL 到期；验证只影响当前 DNS/Flow，不改变全局连接状态。
- Host pending config 渲染失败、Core apply 失败和 route target 缺失。
- US route 先 ready、HK route 延迟到达：验证不会部分提交，HK 到达后同一 pending generation 自动完成连接。
- MQTT EOF/reconnect 或 subscription 尚未完成：验证不会把“TCP connected”误判为 remote-exit ready。
- packet pump queue 满、tuple miss、未知回包和 gVisor endpoint 异常。
- disconnect drain timeout 和 stop-Core fallback。

### 15.4 性能门槛

发布门槛以同一环境 raw-IP 基线为参照：

- TCP 首字节 P95 增量必须有明确预算并通过评审。
- 单连接吞吐不得低于 raw-IP 基线的 80%。
- 典型并发下 CPU 不得超过 raw-IP 基线的 1.5 倍。
- 内存必须随活动 Flow 有界增长，Flow 结束后回落。
- packet queue 不允许无界增长。
- 常规 MTU 的 gVisor -> GLX frame 组装预热后应为 `0 B/op, 0 allocs/op`；copy fallback 和 pool bypass 必须可观测。
- route miss、queue full、正常发送和关闭排空不得泄漏或重复释放 PacketBuffer。
- 同一 Flow 的 IP 包顺序和 GLX `pktSeq` wire 顺序不得因并发优化改变。
- Core reload 和规则更新不重建 TUN/FlowL3Engine。
- 连续 24 小时无 tuple、endpoint、goroutine 或 buffer 泄漏。

具体绝对数值应由批次 0 在目标 Windows 设备上建立，不能凭开发机结果直接决定。

## 16. 可观测性

### 16.1 每个 Flow 的必要字段

- `flowId`：客户端本地 ID，不写入 GLX wire。
- protocol、local/remote tuple。
- original domain、domain evidence、resolved real IP。
- matched rule/provider。
- ExitTarget code/SN/NEL/route40/generation。
- GLX session key 和 network generation。
- 创建、connect、首字节、关闭时间和关闭原因。

### 16.2 Runtime snapshot

`/runtime/glx` 或新的 `/runtime/flow-l3` 至少输出：

- `mode=flow_over_l3`。
- stack ready/draining 状态和 VNet IP。
- active TCP/UDP Flow 数。
- 每个 ExitTarget 的 Flow 数。
- outbound/inbound packet 和 byte 计数。
- tuple miss、fake-ip reject、unknown return、queue drop。
- packet-view write、legacy copy fallback、当前/峰值 queue bytes 和 GLX frame pool hit/miss/bypass。
- GLX transport generation、physical egress 和 recovery phase。
- `RequiredExitSet`、每个 ExitTarget 的 `SN/NEL/route40/routeLabel` ready 状态、等待阶段、首次 ready 时间和超时原因。
- oldest Flow age、tombstone 数和 drain remaining。

### 16.3 建议错误码

| 错误码 | 含义 |
|---|---|
| `FLOW_L3_NOT_READY` | 出站 netstack 尚未 ready |
| `FLOW_L3_FAKEIP_WITHOUT_HOST` | fake-ip 无法恢复原始域名 |
| `FLOW_L3_TARGET_UNRESOLVED` | 分组 resolver 没有真实目标 IP |
| `FLOW_L3_EXIT_ROUTE_UNAVAILABLE` | 指定 ExitTarget 无 route40 |
| `FLOW_L3_REQUIRED_EXIT_NOT_READY` | 当前 generation 的 RequiredExitSet 尚未全部 ready |
| `FLOW_L3_EXIT_TARGET_TIMEOUT` | 指定 ExitTarget 在 deadline 内未完成 snapshot/route 注册 |
| `FLOW_L3_TUPLE_COLLISION` | 五元组所有权冲突 |
| `FLOW_L3_TUPLE_MISS` | 出站或回包无法找到 ownership |
| `FLOW_L3_QUEUE_FULL` | packet pump 有界队列满 |
| `FLOW_L3_DRAIN_TIMEOUT` | endpoint/packet pump 未按时排空 |
| `GLX_TRANSPORT_NOT_READY` | GLX underlay/session 未 ready |
| `STALE_EXIT_GENERATION` | Flow 请求引用过期且不再保留的 generation |

错误必须关联 Flow ID、ExitTarget 和 network generation，禁止只输出 `dial failed`。

## 17. 发布、兼容与回滚

### 17.1 能力标识

本地能力集：

```text
RAW_IP_V1
FLOW_OVER_L3_TCP_V1
FLOW_OVER_L3_UDP_V1
FLOW_DOMAIN_METADATA_V1
```

这些是客户端能力，不要求 NC 协商新的 Flow 协议。NC 仍只需要现有 `RAW_IP_V1`。

### 17.2 灰度键

- 环境级：开发、测试、生产。
- 账号级或设备 SN。
- Mode 级。
- TCP/UDP 分开启用。
- 单出口/多出口分开启用。

### 17.3 回滚

回滚到 legacy raw-IP 时必须：

1. 停止接受新 FlowL3 Flow。
2. drain 或明确中止现有 Flow。
3. 清空 FlowRouteTable/tombstone。
4. 关闭共享出站 netstack。
5. 应用 legacy raw-IP Core 配置。
6. 保持 GLX transport、Host 控制面和保护 Route Plan 可复用。

不得在同一个活动 TCP Flow 中从 Flow-over-L3 静默切换为原始应用 TCP raw-IP。

## 18. 明确拒绝的替代方案

| 方案 | 拒绝原因 |
|---|---|
| 继续在 L3 packet 阶段按 IP 猜 GLX/DIRECT | 看不到完整域名和 SNI，无法形成标准 mihomo 规则闭环 |
| 直接恢复旧 `GLX.DialContext` stream wire path | NC 没有对应 Flow 协议，仍会失败 |
| 给 DIRECT 增加自定义 NAT/回灌 | 重复 mihomo native stack，增加自环、网络切换和生命周期风险 |
| 每个 HK/US 出口创建独立出站 netstack | 相同 VNet IP 下 ephemeral port 可冲突，回包 ownership 复杂 |
| 把 fake-ip 当真实 IP 发给 GLX | fake-ip 仅本机有效，NC 无法路由 |
| 继续靠 Windows `/32` 动态路由接白名单 | 域名/CDN IP变化频繁，职责放错层，且无法利用 Flow metadata |
| 立即建设 NC 原生 Flow | 跨客户端、NC 和出口设备改造过大，不符合“兼容现有 NC”的目标 |

## 19. 完成定义

只有同时满足以下条件，才能宣称方案 A 在当前项目完成：

1. TUN TCP/UDP 全部先形成 Flow，GLX 不再依赖 L3 packet 早期规则选择。
2. `GLXFlowAdapter.DialContext/ListenPacketContext` 通过本地出站 netstack工作，不调用不存在的 NC stream 协议。
3. DIRECT、HK、US、默认出口和 RAW_IP fallback 可同时工作。
4. fake-ip、DNS mapping、SNI/Host 和 IP/GEOIP 规则都有端到端证据。
5. GLX 发出的目的地址永远不是 fake-ip。
6. whiteDns 使用指定 group 的受保护路径并输出真实 IP、TTL 和出口证据。
7. 单 NC 多逻辑出口不串 SN、NEL、route40 或 generation。
8. FlowL3Engine 使用 VNet IP且不做自定义地址/端口 NAT。
9. 配置 reload 不重建 TUN/FlowL3Engine，不中断无关活动 Flow。
10. Wi-Fi 多次切换后 GLX underlay 自动恢复，现有 inner TCP 可重传继续。
11. disconnect 按 FlowL3 -> GLX -> TUN 顺序排空，无关闭后回注。
12. Mode 0、Mode 1 两个 Direction、Mode 2 的网站、DNS、UDP、ICMP 和故障矩阵全部通过。
13. 性能、内存和长稳指标达到批次 0 确定的发布门槛。
14. feature flag 可以在一次原子配置提交内回退 legacy raw-IP。

## 20. 当前代码事实依据

| 事实 | 当前代码位置 |
|---|---|
| GLX Flow 接口委托共享出站 gVisor | `UgreenConnectCore/adapter/outbound/glx.go` 的 `DialContext`、`ListenPacketContext` |
| GLX 对 NC 仍只发送完整 IP 包 | `UgreenConnectCore/adapter/outbound/glx.go` 的 `WriteIPPacket`、`WriteFlowIPPacketView` |
| gVisor 到 GLX 使用引用化 PacketView | `UgreenConnectCore/component/flowl3/engine_gvisor.go`、`types.go` |
| GLX 最终帧使用池化单次合并 | `UgreenConnectCore/adapter/outbound/glx_frame_writer.go` |
| TCP/UDP native Flow 主链仍存在 | `UgreenConnectCore/listener/sing/sing.go`、`UgreenConnectCore/tunnel/tunnel.go` |
| Flow 模式 TCP/UDP 禁止在 system stack 前 raw dispatch | `UgreenConnectCore/third_party/sing-tun/stack_system.go` 的 Flow disposition |
| Flow 模式 UDP 使用标准 PacketConn | `UgreenConnectCore/listener/sing/sing.go`、`component/flowl3/engine_gvisor.go` |
| native path 按 Flow capability 选择 adapter | `UgreenConnectCore/tunnel/tunnel.go` |
| GLX Flow 回包优先转交 owned View；route miss/legacy 回退全局 raw injector | `UgreenConnectCore/component/flowl3/engine_gvisor.go`、`UgreenConnectCore/adapter/outbound/glx.go`、`UgreenConnectCore/constant/rawip.go` |
| 已有受保护 raw-IP DNS tuple 机制 | `UgreenConnectCore/tunnel/dns_rawip_udp.go` |
| 已有 gVisor 出站 stack 参考 | `UgreenConnectCore/adapter/outbound/wireguard.go`、`masque.go` 和 `sing-wireguard.NewStackDevice` |
| Host 支持 `raw_ip|flow_over_l3` | `UgreenConnectHost/main.go` 的 `glx-data-payload-mode` 校验 |
| Host 当前生成逻辑 HK/US GLX adapter | `UgreenConnectHost/ctrl_plane.go` |
| whiteDns 已有 Core 受保护查询；Flow 出站复用 mihomo resolver | `UgreenConnectCore/dns/protected.go`、`UgreenConnectCore/component/resolver`、`adapter/outbound/glx.go` |
| Windows GLX 已有物理出口 generation/rebind | `UgreenConnectCore/listener/sing_tun/server.go`、`adapter/outbound/glx.go` |

## 21. 一句话总结

最终方案不是把现有 raw-IP 包“伪装成 Flow”，也不是让 NC 突然支持 stream；而是在客户端先恢复完整的 mihomo Flow 规则能力，再用一个共享出站 gVisor stack 把选中的加速 Flow 重新生成标准 IP 包，继续走已经成熟的 GLX/NC raw-IP 网络。
