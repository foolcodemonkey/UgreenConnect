## Context

### Current control-plane gap

Windows Host 已能收到 `LICENSE_ACCELERATION`，但当前处理函数只调用 `extractMessageBodyObject` 验证 body，随后返回成功，没有保存或应用带宽字段。旧项目显示服务端模型至少包含：

```go
type LicenseExport struct {
    Code      string `json:"code"`
    Bandwidth int    `json:"bandwidth"`
}

type License struct {
    Direction  byte             `json:"direction"`
    Bandwidth  int              `json:"bandwidth"`
    ExportList []*LicenseExport `json:"exportList"`
}
```

真实安装目录的 `runtime-cache.json` 目前能看到 links tunnel 的 `BandwidthLimit=10485760`，但生成 YAML 没有按出口限速策略。该 tunnel 字段不能表达“US 5 Mbps、HK 共享 10 Mbps”这种多逻辑出口语义。

### Current data-plane shape

Flow-over-L3 当前链路是：

```text
Windows TUN
  -> gVisor Flow ownership / mihomo routing
  -> ExitTarget(code, SN, NEL, route40, generation)
  -> GLX business frame
  -> one shared NC session / UDP transport
```

发送侧 gVisor 当前由一个 packet worker 同步调用 GLX writer。接收侧一个 GLX UDP read loop 同时处理 BFD/control 和业务帧。直接在这两个循环里调用 `WaitN` 会造成跨出口队头阻塞，甚至让 BFD 超时。

HK、US 以及未来出口可以复用同一 NC socket。若每出口 pacing worker 直接并发写 UDP，会破坏当前 `pktSeq` wire 顺序和 generation 约束。限速架构必须在“独立出口调度”与“单一最终 transport writer”之间分层。

### Confirmed license semantics

服务端 UI 示例：

```text
带宽(Mbps): 10
出口区域列表: 美国(5Mbps)、中国香港(共享)
```

本 change 对应的规范解释是：

- US 上限 5 Mbps。
- HK 上限 10 Mbps。
- US 使用多少都不会改变 HK 的 10 Mbps。
- 若再增加 JP(共享) 和 SG(3Mbps)，则 JP=10、SG=3。
- 客户端配置值并不要求所有出口并发总和小于顶层 10 Mbps。

## Goals / Non-Goals

**Goals**

- 不丢弃 `LICENSE_ACCELERATION`，建立类型化、可诊断、账号隔离的授权快照。
- 对任意数量的活动出口生成唯一、明确的有效 bps。
- 在一个 NC session 上按逻辑出口独立限制全部 Flow-L3 业务流量。
- 上下行分别限速，不让一个方向消耗另一个方向的额度。
- license/ACC 更新原子热应用，不 reload Core，不重建 TUN，不重连 NC。
- 保持 GLX `pktSeq`、route40、generation、BFD、recovery 和 owned-buffer 正确性。
- 保持队列和内存有界，避免旧项目的大队列与额外逐包复制。
- 用 runtime 指标和固定 workload 证明限速准确且性能回归在门槛内。

**Non-Goals**

- 不把顶层值实现成所有出口共享的总额度。
- 不做按账号多设备聚合限速；本 change 只执行本机收到的策略。
- 不改 NC 线协议，也不要求 NC 新增 Flow-aware limiter。
- 不按域名、规则组、单连接或单五元组分别分配带宽。
- 不为 DIRECT 流量限速。
- 不改变现有加速模式、black/white policy、whiteDns 或出口选择语义。
- 不处理 Android 客户端。

## Terms

| Term | Meaning |
|---|---|
| `rawSharedBandwidthMbps` | 服务端 license 顶层原始 `bandwidth`，仅表示共享出口默认值 |
| `rawExportBandwidthMbps` | `exportList` 中某出口的原始带宽 |
| `sharedDefaultBps` | Host 将顶层 Mbps 规范化后的默认 bps |
| `explicitExitBps` | 某出口明确配置且大于 0 的 bps |
| `effectiveLimitBps` | Core 最终必须执行的、无歧义的出口上限 |
| `limitSource` | `explicit` 或 `shared-default` |
| `exit aggregate` | 同一出口全部 Flow 在同一方向共享一个 limiter |
| `bandwidthGeneration` | 仅描述限速策略版本，与网络/ACC generation 分开递增 |
| `business frame` | 携带真实 inner IP payload 的 GLX 数据帧 |
| `control frame` | BFD、握手、探测、恢复及其他不承载业务 payload 的帧 |

## Decisions

### 1. Host is the authority for license semantics

Host 负责理解服务端字段和“共享”含义，Core 只执行有效 bps。这样可以避免 Core 同时依赖服务端 UI 语义、ACC policy 和消息 envelope。

Host 内部规范模型建议为：

```go
type accelerationLicenseBandwidthSnapshot struct {
    AccountKey              string
    MessageUUID             string
    Source                  string
    ReceivedAt              time.Time
    ValidUntil              time.Time
    ContentHash             string
    LicenseGeneration       uint64
    RawSharedBandwidthMbps  uint64
    SharedDefaultBps        uint64
    Exports                 map[string]licenseExportBandwidth
}

type licenseExportBandwidth struct {
    Code                    string
    RawBandwidthMbps        uint64
    Explicit                bool
}
```

字段名可按项目风格调整，但必须保留账号、消息身份、有效期、原始值、规范值、hash 和 generation。顶层规范字段不得命名为 `totalBandwidth`，避免误导为总桶。

输入兼容策略：

1. 使用现有 message body/envelope 提取函数找到真实 payload。
2. 对数字 JSON 值、规范十进制字符串做严格解析；负数、NaN、小数歧义和溢出必须拒绝。
3. 出口 code 去首尾空格并转为大写；重复 code 只有内容完全相同才可折叠，否则整条消息无效。
4. Mbps 按十进制网络单位转换：`1 Mbps = 1_000_000 bit/s`。
5. 保留服务端 raw 值用于诊断，不把密钥或完整消息 payload 写日志。

### 2. Effective limits use one formula and no parent bucket

对每个当前 ACC `required exit`：

```text
if export exists and rawExportBandwidthMbps > 0:
    effectiveLimitBps = rawExportBandwidthMbps * 1_000_000
    limitSource = explicit
else:
    effectiveLimitBps = sharedDefaultBps
    limitSource = shared-default
```

规范示例：

| License input | Effective result |
|---|---:|
| top=10, US=5 | US=5 Mbps (`explicit`) |
| top=10, HK=0/shared | HK=10 Mbps (`shared-default`) |
| top=10, JP missing bandwidth | JP=10 Mbps (`shared-default`) |
| top=10, SG=3 | SG=3 Mbps (`explicit`) |

以下模型被明确禁止：

- `HK = top - US usage`
- `US limiter -> shared parent limiter`
- 所有出口共同消耗 `top=10` 的 token bucket
- 每个 Flow 各获得 US=5 或 HK=10 的完整桶

活动出口没有对应 export 时，可以继承有效的 `sharedDefaultBps`。若活动出口既没有显式值，顶层默认值也为 0/缺失，则该出口的策略解析失败，必须显示 `missing-effective-limit`，不得静默变成 unlimited。

### 3. License snapshot is cached in runtime-cache and scoped to the account

规范化快照写入现有 `runtime-cache.json` 的独立 section，例如：

```json
{
  "accelerationLicenseBandwidth": {
    "accountKey": "sha256:...",
    "messageUuid": "...",
    "source": "LICENSE_ACCELERATION",
    "receivedAt": "2026-07-20T10:00:00+08:00",
    "validUntil": "2026-07-20T11:00:00+08:00",
    "contentHash": "sha256:...",
    "licenseGeneration": 7,
    "rawSharedBandwidthMbps": 10,
    "sharedDefaultBps": 10000000,
    "exports": [
      {"code": "US", "rawBandwidthMbps": 5, "explicit": true},
      {"code": "HK", "rawBandwidthMbps": 0, "explicit": false}
    ]
  }
}
```

缓存规则：

- 相同账号、未过期且 hash 相同的消息幂等，不增加 generation。
- 内容变化时先完整校验，再原子替换并增加 license generation。
- 登录账号变化、logout 或 session replacement 时清除旧账号快照。
- startup 可使用同账号且未过期的快照生成首份策略，降低首联等待。
- 过期快照不再授权新业务流量；Host 保持 Core/TUN/NC 存活并报告 degraded，不把过期解释为 unlimited。
- 服务端 TTL 字段的确切来源必须用真实消息样本确认；若服务端没有 TTL，需使用既有授权有效期字段。禁止凭空给永久有效期。

### 4. Bandwidth policy is versioned separately from network configuration

初次配置使用 `ugreenconnect-dataplane` schema v2：

```yaml
ugreenconnect-dataplane:
  schema-version: 2
  mode: flow_over_l3
  generation: 31
  bandwidth-policy:
    generation: 7
    content-hash: "sha256:..."
    accounting: inner-ip-bytes
    unit: bps
    exits:
      - code: US
        sn: "us-device-sn"
        route-ext: 0
        route-label: 19923216
        limit-bps: 5000000
        source: explicit
      - code: HK
        sn: "hk-device-sn"
        route-ext: 0
        route-label: 19923152
        limit-bps: 10000000
        source: shared-default
```

约束：

- `bandwidth-policy.generation` 独立于 dataplane/network generation。
- `limit-bps` 必须大于 0，Core 不解释 `0` 为共享或 unlimited。
- code、SN、route40 和 ACC exit declaration 必须一致。
- 同一策略不得有重复 code、SN 或 route40。
- `accounting` 在 v2 固定为 `inner-ip-bytes`。
- schema v1 不含该 section 时只作为旧 Host/Core 升级期间的显式兼容模式，继续现有未整形行为并报告 `bandwidthPolicy=absent-legacy-unenforced`，绝不伪装成已限速。
- schema v2 的 `flow_over_l3` 配置必须声明 bandwidth policy；一旦进入 v2 enforcement，策略缺失、无效或过期均按出口 fail closed，不允许自动降回 v1/unlimited。

### 5. Connected updates use an authenticated replace-all PATCH

Host 新增本地调用：

```http
PATCH /runtime/glx/bandwidth
Authorization: Bearer <local-controller-secret>
Content-Type: application/json
```

请求体：

```json
{
  "baseGeneration": 7,
  "generation": 8,
  "contentHash": "sha256:...",
  "accounting": "inner-ip-bytes",
  "exits": [
    {
      "code": "US",
      "sn": "us-device-sn",
      "routeExt": 0,
      "routeLabel": 19923216,
      "limitBps": 8000000,
      "source": "explicit"
    }
  ]
}
```

PATCH 是完整快照替换，不是无上下文的逐项增删：

- `generation == current` 且 hash 相同返回幂等成功。
- `generation <= current` 且内容不同返回 stale/conflict。
- `baseGeneration` 不匹配返回 conflict，Host 重新读取 snapshot 后 reconcile。
- 所有出口和 route 映射校验通过后一次原子发布，不允许半应用。
- 成功不触发 Core reload、TUN 重建、NC reconnect 或 CONNECTING/DISCONNECTING。
- PATCH 失败保留最后一份仍有效策略，后台重试并记录 degraded。

### 6. Core uses route40 as the hot-path shaper key

`glxSession.businessRoutes` 当前只记录 route40 是否存在。它需要升级为不可变 route ownership snapshot：

```go
type glxBusinessRoute struct {
    Route40             uint64
    ExitCode            string
    ExitSN              string
    DataplaneGeneration uint64
    BandwidthGeneration uint64
}
```

限速 manager 对外只接收已验证的 effective policy，不解析 license。热路径以 route40 查找 immutable shaper reference，避免逐包按字符串或扫描列表匹配。

同一出口 code 在一个活动 generation 内只有一个 route40。generation 切换期间，旧 route alias 可以保留到对应 Flow/队列 drain；新业务不得回落到旧策略或默认出口。

### 7. Each exit has two independent token buckets

每个活动出口建立：

```text
exit US
  uplink limiter   = 5 Mbps
  downlink limiter = 5 Mbps

exit HK
  uplink limiter   = 10 Mbps
  downlink limiter = 10 Mbps
```

上行与下行使用同一配置值，但 token、队列和统计独立。US/HK 也没有共同 parent limiter。

实现使用 Core 已依赖的 `golang.org/x/time/rate` token bucket，并提升为直接依赖：

```text
tokens per second = limitBps / 8
packet cost       = inner IP packet length in bytes
```

默认 burst window 为 100 ms：

```text
burstBytes = clamp(
  ceil(bytesPerSecond * 100ms),
  max(4 * effectiveMTU, maxAcceptedInnerPacketBytes),
  256 KiB)
```

若允许的单个 inner packet 大于 burst，配置必须调大 burst 或拒绝启动该 shaper，不能让 `ReserveN/WaitN` 永久失败。

### 8. Uplink uses per-exit pacing and one ordered final writer

上行结构：

```text
gVisor single packet worker
  -> GLX classify + copy into existing pooled business frame
  -> per-exit bounded uplink queue
  -> per-exit pacer computes eligible time
  -> ready-business queue
  -> one ordered transport writer
       1. control/BFD priority
       2. assign pktSeq at final commit
       3. generation check
       4. UDP write
       5. release pooled frame
```

关键约束：

- gVisor packet worker 只完成有界 enqueue，不等待 token。
- 业务 frame 在 queue 期间由 queue 独占，发送/丢弃/关闭后释放一次。
- `pktSeq` 只能在最终 writer 确认发送时分配，不能在 pacing 前预分配。
- 不同出口可独立到达 ready 状态，但 socket 始终由一个 writer 串行提交。
- control/BFD 进入独立有界优先队列，不消耗 token，也不得被 bulk data 饿死。
- writer 必须检查 transport/network generation，禁止旧 generation frame 写入新 socket。
- queue full 时快速返回并增加该出口 drop 指标；不得退化成阻塞全局 packet worker。

### 9. Downlink transfers owned packet leases to per-exit workers

下行结构：

```text
single GLX UDP read loop
  -> decode header / validate generation
  -> control/BFD: handle immediately
  -> business route40 -> exit shaper
  -> transfer OwnedInboundPacket lease to bounded downlink queue
  -> per-exit pacer
  -> CommitFrame to FlowL3/gVisor
  -> Release exactly once
```

GLX read loop 不得等待 token。入队成功后，原调用栈不得再 defer release；所有权已经移交给 queue item。入队失败、route miss、generation stale、policy invalid、shutdown 和 panic 路径必须释放一次。

若当前收包无法取得 owned lease，可以使用已有的有界 pooled copy fallback；绝不允许 queue 持有下一次 read 会覆盖的临时 buffer，也不得新增无界 allocation fallback。

在注入 gVisor 前限速可以让 TCP ACK/backpressure 自然反映下行上限。UDP 超过队列预算时按包丢弃，这是有界数据面的预期行为。

### 10. Queues are bounded by bytes, delay and global memory

每出口、每方向采用 lazy worker：只有该出口出现业务流量时才创建队列/worker，空闲后回收。配置很多出口不会预先创建大量 goroutine 和 buffer。

默认限制：

```text
per-exit per-direction queue delay budget: 250 ms
per-exit queue byte budget:
  clamp(ceil(bytesPerSecond * 250ms), 64 KiB, 2 MiB)
global bandwidth queue memory cap: 32 MiB
```

三个限制取最先命中的一个。实现可以通过配置常量调优，但不得移除任何一类边界。队列按 FIFO 保持同一出口/方向的包顺序。

调度器优先使用 `ReserveN` 和可复用 timer/update channel，不为每个包创建独立 timer。策略更新必须唤醒相关 worker，并重新计算尚未提交的等待；禁止 rate 降低后继续按旧高速率发送整段积压。

### 11. Hot updates atomically replace shapers without disconnecting

热更新步骤：

```text
Host receives valid license/ACC update
  -> normalize + resolve complete effective policy
  -> persist runtime-cache atomically
  -> PATCH complete policy to Core
  -> Core validate against active routes
  -> build immutable next snapshot
  -> atomically publish bandwidth generation
  -> wake affected workers
  -> retire stale shapers after drain/idle
```

行为规则：

- 提高速率立即影响后续 reservation。
- 降低速率不得清空队列后突发发送；积压按新速率继续 pacing。
- 删除出口时停止接收新业务；已有 queue 按 route lifecycle 选择 drain 或 drop，但必须有明确 reason 和 release。
- ACC route generation 与 bandwidth generation 任一不匹配时，不得把包错误计入另一个出口。
- license update 不参与 CONNECTED readiness；它有独立的 policy state：`ABSENT`、`VALID`、`DEGRADED_LAST_GOOD`、`EXPIRED_BLOCKED`。

### 12. Invalid or missing authorization fails closed per accelerated exit

授权策略是安全边界：

- 初次没有有效策略时，Core 可以完成基础数据面准备，但对应 GLX business exit 必须处于 `bandwidth-policy-not-ready`，不得静默 unlimited。
- 已连接时收到坏消息，继续使用未过期 last-good，不断开连接。
- last-good 到期仍无替代时，只拒绝受影响出口的新 GLX business enqueue；TUN、NC、BFD、控制面和 DIRECT 保持运行。
- 恢复有效策略后通过 PATCH 解除阻塞，不执行 Core reload。

Host 的消息 confirm 必须区分：消息已接收、解析失败、策略已持久化、Core 已应用。不能在 Core PATCH 失败时谎报最终 applied，也不能因为 confirm/retry 改变 UI 连接状态。

### 13. Diagnostics expose policy and shaping evidence

Host runtime 至少输出：

- license message UUID/source/hash/generation
- account scope 是否匹配
- receivedAt/validUntil/age/state
- raw shared Mbps、normalized sharedDefaultBps
- 每出口 raw value、effective bps、source、render reason
- Core applied bandwidth generation/hash 与 last PATCH error

Core `/runtime/glx` 每出口、每方向至少输出：

- code、SN、route40、dataplane generation、bandwidth generation
- configured bps、source、state
- packets/bytes accepted、sent/injected、dropped
- token wait count 和 accumulated wait nanoseconds
- queue bytes/packets/current/peak、oldest age
- queue-full、delay-budget、global-memory、stale-generation、policy-missing drops
- active/idle worker 和 owned/copy-fallback release counters

info 日志只记录策略状态转换、generation 变更、持续异常和汇总；逐包 enqueue/wait/send/drop 细节只能在受采样的 debug 中出现。

### 14. Tunnel bandwidth metadata is not a client root limiter

`links.payload.Tunnels[].BandwidthLimit` 继续作为 transport 能力/服务端契约诊断信息，但本 change 不把它串到所有逻辑出口的 parent limiter。

必须增加一致性诊断：若 tunnel limit 小于某个 `effectiveLimitBps`，Host 输出 warning 和 runtime mismatch，但仍以 license effective policy 为客户端配置来源，直到服务端契约明确规定覆盖关系。

这不保证物理 NC 能提供所有逻辑出口限额之和。例如 NC 若在服务端独立把整个 session 限制为 10 Mbps，则 US=5 和 HK=10 并发时客户端无法突破远端 10 Mbps。实施前必须与服务端/NC 确认它是否存在 aggregate cap，并用并发出口测试记录实际行为；不得通过客户端错误的共享 root bucket 掩盖该问题。

### 15. Use a byte token bucket, not a stream wrapper or protocol pacer

选择 `golang.org/x/time/rate` 作为基础 primitive，原因是它是 Go 官方扩展模块中的并发安全 token bucket，支持按字节使用 `ReserveN`，也支持运行中调整 limit/burst。Core 当前已经间接依赖 v0.10.0，实施时提升为直接依赖并锁定仓库版本。

以下替代方案不适合当前边界：

- `juju/ratelimit` 的 `Reader/Writer` 包装适合单个字节流，无法自然表达 raw-IP packet、UDP、owned buffer、多出口聚合和 route40 generation。
- `uber-go/ratelimit` 以 operation 次数为主要模型，不是 inner IP byte accounting。
- Hysteria/TUIC pacer 属于各自协议的拥塞控制，不能直接套到现有 GLX/NC wire。
- Windows QoS 位于错误的 ownership 边界，无法可靠区分同一 NC socket 内复用的 HK/US 逻辑出口。

选择 token bucket 只解决“何时可发送/注入”；队列 ownership、最终有序 writer、generation 和 buffer release 仍由本 change 的 GLX manager 明确负责。

## Failure Handling

| Failure | Required behavior |
|---|---|
| `LICENSE_ACCELERATION` payload invalid | 拒绝新快照，保留未过期 last-good，记录字段级 reason |
| 消息重复且 hash 相同 | 幂等成功，不增加 generation，不重复 PATCH |
| 账号或 session 不匹配 | 丢弃为 stale，不污染当前 runtime-cache |
| Host 持久化失败 | 不发布内存新 generation，不向 Core PATCH 半成品 |
| Core PATCH timeout | 保留 last-good，后台有界重试，不修改连接状态 |
| Core 拒绝 stale generation | GET snapshot 后 reconcile，不 reload Core |
| 活动出口无有效 rate | 仅该 GLX 出口 fail closed，控制面/DIRECT 保持活性 |
| 上行 queue 满 | 丢弃该业务帧并释放 pool，计数，不阻塞 gVisor worker |
| 下行 queue 满 | 丢弃并释放 owned lease，计数，不阻塞 UDP read loop |
| global memory cap reached | 按明确策略拒绝新业务 enqueue，控制帧永远不受影响 |
| network generation changes | 旧 frame 不写新 socket，按 lifecycle drain/drop 并释放 |
| shutdown/reload | 停止 admission，唤醒 worker，清空有界队列并释放所有 ownership |

## Compatibility and Rollout

1. **Observe-only**：Host 解析/缓存/渲染策略，Core 接收但不延迟业务；对比服务端 UI 和 runtime effective map。
2. **Single-exit canary**：仅一个测试出口启用双向 shaping，验证 TCP/UDP、BFD 和 owned release。
3. **Multi-exit canary**：US 显式、HK/JP 共享、SG 显式并发，确认不存在 parent/root bucket。
4. **Default-on for schema v2**：有效 v2 policy 必须执行；v1 明确显示 `absent-legacy-unenforced` compatibility，不声称限速。正式 v2 不允许自动降级为 v1。
5. **Remove observe-only fallback**：完成服务端消息字段/TTL/NC aggregate contract 验收后，Windows Release 使用 fail-closed 规则。

灰度开关只允许在诊断构建或 rollout 阶段使用；正式启用后不得因局部错误自动切为 unlimited。

## Testing Strategy

### Host unit and integration tests

- envelope/direct/string number 输入解析、单位转换、溢出和负数。
- 多出口、重复 code、大小写、共享/缺失/0、顶层缺失。
- 已确认规则表：US=5、HK=10、JP=10、SG=3。
- 同账号幂等 hash、generation 递增、跨账号清理、TTL/过期。
- runtime-cache 原子持久化与 session restore。
- YAML v2 render、PATCH retry/conflict/reconcile、连接状态不变化。

### Core unit and race tests

- config v2 校验、route40 identity、重复/缺失/stale generation。
- token accounting 使用 inner IP bytes，速率和 burst 精度。
- 同出口多 Flow 聚合，不同出口独立，上下行独立。
- queue byte/delay/global cap 与每类 drop reason。
- policy update 提速/降速/删除/幂等/冲突。
- final writer `pktSeq` 顺序、control priority、network generation preemption。
- owned inbound enqueue/commit/drop/shutdown/panic 恰好释放一次。
- `go test -race -tags with_gvisor` 覆盖 traffic + patch + rebind + shutdown 并发。

### Windows end-to-end tests

固定 license：top=10、US=5、HK=shared、JP=shared、SG=3。分别和并发测试：

- US 单出口 TCP/UDP：稳态 5 Mbps，误差不超过 5%。
- HK/JP 单出口：各自稳态 10 Mbps，误差不超过 5%。
- SG 单出口：稳态 3 Mbps，误差不超过 5%。
- US 5 + HK 10 并发：客户端 limiter 不把 HK 降到 5，也不构造 10 Mbps 总桶。
- HK 10 + JP 10 并发：两个 shared 出口互不争用客户端 token。
- 同一出口 32 TCP + UDP：总和受出口上限约束，不是每 Flow 各一份额度。
- 下载与上传并发：两个方向分别接近配置值，互不扣减。
- BFD、MQTT、Core controller、whiteDns control query 不计入业务 token 且保持活性。
- DIRECT 网站不进入 GLX bandwidth counters。
- license 热更新 5 -> 8 -> 3 Mbps 不改变 UI CONNECTED，不重建 TUN/NC。
- Wi-Fi 切换、mode 切换、manual disconnect 和 shutdown 无 buffer/goroutine 泄漏。

### Performance acceptance

- 无策略/observe-only 相对当前 Flow-L3 吞吐回归不超过 3%。
- 配置限速后，30 秒 warmup 后的 60 秒平均速率误差不超过 5%。
- 未达到限额的小流量 P95 延迟回归不超过 5%。
- 固定 workload 下不得出现 BFD timeout、session reset、`pktSeq` out-of-order 或 DIRECT 路由回归。
- 队列内存始终低于配置的 per-exit 和 global cap；drain 后回到零。
- info 日志不出现逐包 flood；24 小时长稳无 queue item、owned buffer、timer、worker 或 route alias 泄漏。

## Commands

实现阶段至少执行：

```powershell
openspec validate enforce-per-exit-flow-l3-bandwidth --strict --no-interactive

Set-Location D:\workspace\20260630\UgreenConnect\src\UgreenConnectHost
go test ./...
go test -race ./...

Set-Location D:\workspace\20260630\UgreenConnect\src\UgreenConnectCore
go test -tags with_gvisor ./config ./component/flowl3 ./adapter/outbound ./tunnel
go test -race -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel
go vet -tags with_gvisor ./config ./component/flowl3 ./adapter/outbound ./tunnel
```

Windows 端到端测试必须记录 Host/Core binary SHA-256、license hash/generation、ACC/dataplane generation、出口 route40、NC endpoint、网络 generation 和 workload 原始结果。

## Open Contract Checks

编码前必须用服务端真实消息样本关闭以下问题；它们不改变已确认的限速算法：

1. `LICENSE_ACCELERATION` 的 body 是否始终内联，还是可能通过 package URL 下发。
2. 顶层和出口 `bandwidth` 的真实 JSON 类型、单位以及“共享”的精确编码方式。
3. license TTL/授权结束时间字段及其时区。
4. export code 与 ACC group code 的规范映射是否还有别名。
5. NC/出口设备是否另外执行 session aggregate cap，及 `Tunnels[].BandwidthLimit` 的服务端语义。
