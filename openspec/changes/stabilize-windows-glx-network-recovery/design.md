## Context

当前实现存在两条互相独立的恢复入口：

1. `listener/sing_tun` 的 default-interface callback 等待 route-plan barrier 后调用 `NotifyGLXNetworkChange()`
2. `glxSession.writeDatagram()`、BFD 和 keepalive 直接调用 `requestRecovery()`

`requestRecovery()` 只用 `recoveryInFlight` 做 singleflight。它没有物理出口 readiness gate，也没有可抢占的 attempt context。`redial()` 使用 `net.DialUDP("udp", nil, remote)`，因此在旧 Wi-Fi 已失效、新 Wi-Fi 尚未稳定的窗口，Windows 会依据当时路由选择 Meta/TUN 地址。

新的 default-interface generation 到来时，`requestRecovery()` 只更新 generation/reason；因为 worker 已在运行，它返回 false。现有 worker 不读取 wake signal，也不取消正在等待的控制握手，最终导致错误 socket 占用完整超时窗口。

断开路径则在 `parkCoreForDisconnect()` 中先 `applyIdleCoreConfig()`，再调用 `closeCoreGLXSessions()`。idle config 会先关闭 TUN，而 GLX read loop 仍可能接收远端尾包。

## Goals / Non-Goals

**Goals**

- 所有 Windows GLX recovery 共用一个门控状态机
- GLX transport 永远不绑定 Meta/TUN/VNet 地址
- 新 generation 能立即抢占旧 dial/handshake/backoff
- 网络切换恢复成功后不被旧 BFD 状态二次打断
- 手动断开期间不再向已关闭 TUN 回写
- 保持 Core 进程、TUN device、稳定 route plan 和 GeoIP routes 不重建

**Non-Goals**

- 不修改业务规则、whiteDns 域名池或多出口 route resolve 语义
- 不引入 DIRECT NAT 或新的透明代理入口
- 不保证 Wi-Fi 本身未联网时 GLX 可以连接成功
- 不用无限重试掩盖真实物理网络不可用；超过现有恢复 deadline 仍应进入可诊断的 degraded 状态

## Terms

- **Recovery intent**：write/BFD/interface 等触发源提交的“需要恢复”信号
- **Physical egress snapshot**：某一 network generation 下，经验证的物理网卡、源 IP 和 route-plan 状态
- **Desired generation**：coordinator 当前要求使用的最新 generation
- **Attempt generation**：当前 dial/handshake 尝试捕获的 generation
- **Drain**：禁止新工作并等待 GLX socket/read loop 关闭完成

## Decisions

### 1. Recovery uses one coordinator and one preemptible worker

保留 singleflight 的基本目标，但将其从“忽略重复请求”改成“单 worker + 最新状态覆盖 + wake/cancel”。

建议引入等价于以下结构的内部模型：

```go
type glxRecoveryRequest struct {
    Trigger    string
    Generation uint64
    Egress     glxPhysicalEgress
}

type glxPhysicalEgress struct {
    InterfaceName  string
    InterfaceIndex int
    LocalIPv4      netip.Addr
    LocalIPv6      netip.Addr
    RoutePlanState string
    RoutePlanVersion string
    ObservedAt     time.Time
}
```

字段名可以按现有代码风格调整，但必须表达相同语义。

每次 recovery intent 必须：

1. 更新 desired request，而不是直接拨号
2. 向 worker 发送非阻塞 wake
3. 如果 generation 更新，取消当前 attempt context
4. 保留优先级最高的根因，避免 `default-interface-changed` 被后到的旧 BFD reason 覆盖

状态机为：

```text
ACTIVE
  -> RECOVERY_REQUESTED
  -> WAITING_EGRESS
  -> DIALING
  -> HANDSHAKING
  -> ACTIVE

WAITING_EGRESS / DIALING / HANDSHAKING
  -- newer generation --> RECOVERY_REQUESTED

any state
  -- manual disconnect --> DRAINING --> CLOSED
```

### 2. Interface callback publishes an immutable generation snapshot

default-interface callback 不能只传递 reason。它必须捕获接口 identity，并在 route-plan barrier 返回 READY 后解析当前物理地址，形成不可变快照再发布给 outbound coordinator。

`default-interface-lost` 必须发布“无可用 egress”的新 generation，用来取消旧 attempt；它不能沿用上一代物理地址，也不能触发 wildcard dial。

快照有效条件至少包括：

- interface 不为空且 adapter 为 up
- interface name/index 不属于 Meta/TUN
- local IP 当前仍分配在该 interface
- local IP 不是 loopback、unspecified、multicast 或 VNet/TUN 地址
- route-plan state 为 `READY`
- NC endpoint protective route 已指向同一物理 interface

为了防止 callback 捕获后接口再次变化，`redial()` 前必须做一次轻量 revalidation。

### 3. Windows recovery dial is explicitly source-bound

Windows recovery socket使用 `net.DialUDP` 时，`localAddr` 必须由有效 egress snapshot 构造：

```go
local := &net.UDPAddr{IP: snapshot.LocalIPv4.AsSlice()}
conn, err := dialUDP("udp4", local, remote)
```

具体实现可使用项目已有 dialer/control API，但验收语义不变：

- local address 必须等于 snapshot 的物理 IP
- 禁止 `nil` local address
- 禁止在 bind 失败后回退 `nil`
- 禁止接受 socket 实际 `LocalAddr()` 为 Meta/TUN/VNet 地址

如果当前快照失效，worker 回到 `WAITING_EGRESS`，等待新 generation 或同 generation 的有效快照更新。

### 4. Transport failures may reuse only a still-valid physical snapshot

write/read/keepalive/BFD 失败不一定代表网卡切换，因此无需强制等待 generation 增加。它们可以复用 coordinator 最新快照，但必须在拨号前确认该物理地址仍然存在且 route plan READY。

如果快照已失效：

- 不拨号
- 不选择 Meta
- 进入 `WAITING_EGRESS`
- 等待 interface monitor 发布新快照

这同时覆盖普通 UDP 瞬时错误和真实切网窗口。

### 5. A newer generation cancels old dial and handshake work

每个 attempt 捕获 generation 和 context。以下任一时刻发现 desired generation 更高，都必须立即放弃旧结果：

- dial 前
- dial 返回后、替换 active socket 前
- 每次控制握手发送/等待期间
- handshake 成功、提交 ACTIVE 前
- backoff 等待期间

`runControlHandshakeOnce()` 或其内部 waiter 必须支持 context/wake 取消，不能等旧 generation 的完整重试序列结束。

旧 attempt 创建的 socket 必须关闭，且不得写入 session 的 `udpConn`、`lastReadyAt` 或 BFD 状态。

### 6. BFD state is connection-generation scoped

BFD timeout 判断必须与当前 `connSerial` 或等价 socket generation 绑定。

每次成功替换 socket 时：

- 清理上一 socket 的 receive timestamps 与 pending timeout
- 将 BFD 状态重新置为初始化状态
- 在当前 socket 收到有效 BFD 或经过明确 grace period前，不允许触发 timeout recovery
- 同一 network generation 已成功恢复后，旧 BFD event 必须被丢弃

这用于消除日志中 session ready 后约 350ms 又触发 `link_bfd_timeout` 的重复 recovery。

### 7. Disconnect is a drain-first protocol

Host 断开编排调整为：

1. 增加 connection generation 或设置 disconnect/draining guard，停止 recovery monitor 和 whiteDns refresh
2. 停止接受新的业务写入
3. 调用 `/runtime/glx/close`，Core 同步关闭所有 session socket/read loop/recovery worker
4. 确认 `sessionCount=0` 且 `recoveryInFlight=false`
5. 再关闭 Host link manager/data-plane
6. 最后应用 idle Core config，使 TUN disable

`/runtime/glx/close` 的成功响应必须表示 drain 已完成，而不仅是“已经发出 close 请求”。如果 drain 超时，Host 记录错误并执行现有 stop-Core fallback，不能直接关闭 TUN 后假装 clean disconnect。

Core 收到 drain 后必须拒绝新的 `requestRecovery()` 和 session lazy recreation，直到活动配置重新启用数据面。

### 8. Host state reflects waiting, recovery and refresh in order

正常网络切换时状态顺序保持：

```text
CONNECTED
-> NETWORK_REBINDING
-> WHITE_DNS_REFRESHING
-> CONNECTED
```

但 `NETWORK_REBINDING` 的诊断字段必须区分：

- `WAITING_EGRESS`
- `DIALING`
- `HANDSHAKING`
- `RECOVERY_FAILED`

Host 只在最新 network generation 的 GLX session ready 后触发一次 whiteDns force refresh。旧 generation 的 ready 事件或同 generation 的重复 BFD recovery不得再次刷新。

### 9. Runtime observability is part of correctness

`/runtime/glx` 至少新增或稳定以下字段：

- `desiredNetworkGeneration`
- `attemptNetworkGeneration`
- `recoveryPhase`
- `recoveryBlockedReason`
- `egressInterfaceName`
- `egressInterfaceIndex`
- `egressLocalAddress`
- `egressRoutePlanVersion`
- `generationPreemptions`
- `invalidEgressRejects`
- `draining`

日志必须能使用单条 session reset/success 记录证明：attempt generation、物理 interface 和 local address 一致。

### 10. Stable route plan and TUN lifecycle remain untouched

网络切换 recovery 只允许：

- 更新 endpoint protective route
- 发布新的物理 egress snapshot
- 替换 GLX UDP socket
- 刷新 whiteDns 动态 IP

不得触发：

- 普通 Core config reload
- TUN device rebuild
- 稳定 GeoIP route group 重装
- 业务规则全量重新生成

## Failure Handling

### No physical interface

保持 `NETWORK_REBINDING/WAITING_EGRESS`，不进行 GLX dial。超过现有 15 秒 deadline 后可进入 `DEGRADED/GLX_NETWORK_RECOVERY_FAILED`，但仍不得绑定 Meta。

### Route plan not ready

保持等待并输出 route-plan state/version/error。不得因 timeout 自动绕过 barrier。

### Explicit physical bind fails

记录 interface、local IP、generation 和系统错误，重新验证快照。快照已失效则等待新 generation；快照仍有效则按有界 backoff 重试。

### Disconnect drain timeout

记录 `GLX_DRAIN_TIMEOUT`，停止 Core 作为 fallback，再进入 `DISCONNECTED`。不得先关闭 TUN后继续保留 GLX read loop。

## Test Strategy

### Core unit tests

```powershell
cd D:\workspace\20260630\UgreenConnect\src\UgreenConnectCore
go test ./adapter/outbound ./listener/sing_tun
```

必须覆盖：

- write failure 发生但物理快照无效时，dialer 调用次数为 0
- recovery dial 的 local address 是物理 IP，且 Meta 地址被拒绝
- generation 更新会取消旧 handshake 并立即使用最新快照
- 旧 generation 成功结果不能提交
- recovery ready 后旧 BFD timestamp 不会触发二次 recovery
- drain 后 recovery 和 lazy session creation 被拒绝

### Host unit tests

```powershell
cd D:\workspace\20260630\UgreenConnect\src\UgreenConnectHost
go test ./...
```

必须覆盖：

- manual disconnect 调用顺序为 GLX drain 在 idle config/TUN disable 之前
- drain 失败进入 stop-Core fallback
- 最新 generation ready 只触发一次 whiteDns refresh
- stale generation ready 不得把 Host 推回 `CONNECTED`

### Windows integration acceptance

按 `Wi-Fi A -> Wi-Fi B -> Wi-Fi A -> manual disconnect` 执行：

- 两次切换都自动回到 `CONNECTED`
- 日志中不得出现 GLX `newLocal=100.63.1.46`
- route-plan READY 后 500ms 内开始最新 generation 的物理 bind
- NC 可达时，物理出口快照发布后 5 秒内 session ready
- 每个最终 generation 只执行一次成功的 whiteDns force refresh
- Core PID、TUN instance 和稳定 route-plan key 不变化
- disconnect 后不得出现 `raw-ip tun writeback FAILED: file already closed`

## Risks

### 1. Over-gating could block recovery on a valid unchanged interface

通过允许 transport failure 复用“仍然有效”的当前物理快照解决；不能要求所有失败都等待 generation 增加。

### 2. Interface address may change without interface name changing

快照必须包含 address 和 interface index，generation 判断不能只比较名称。拨号前必须 revalidate address assignment。

### 3. Cancellation may race with socket replacement

候选 socket 必须在 generation 校验通过后才能原子替换 active socket。旧 generation 的任何结果都只能关闭，不能提交。

### 4. Drain may increase disconnect latency

正常 close 应在毫秒级完成。设置短而明确的 drain deadline，并以停止 Core 作为 fallback，比产生 TUN 关闭后的持续回写更可控。
