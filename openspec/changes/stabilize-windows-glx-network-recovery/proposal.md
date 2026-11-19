## Why

Windows 在 Wi-Fi 切换期间仍存在一个确定的 GLX 恢复竞态。2026-07-15 14:46 的实机日志连续复现了两次相同路径：

- 旧物理网卡 UDP socket 先报 `WSAEINVAL`
- `write-*` recovery 立即执行 `net.DialUDP(..., nil, ...)`
- Windows 此时尚未发布新的物理网卡和 endpoint bypass 路由，GLX 临时绑定到 Meta/TUN 地址 `100.63.1.46`
- 随后的 default-interface 事件虽然经过 route-plan barrier，但现有 singleflight recovery 已在运行，日志显示 `recoveryRequested=0`
- 当前错误尝试必须等待控制握手超时，下一轮才绑定正确的新 Wi-Fi 地址

两次实机证据分别为：

- `192.168.55.186 -> 100.63.1.46 -> 192.168.130.66`
- `192.168.130.66 -> 100.63.1.46 -> 192.168.55.186`

这说明当前 route-plan barrier 只保护 default-interface 回调触发的 recovery，没有保护 UDP 写失败、keepalive 和 BFD 等更早触发的 recovery。功能最终能够恢复，但会产生 5-7 秒额外中断，并且在更慢的网络切换中可能形成 TUN 自捕获或恢复失败。

同一轮日志还暴露了手动断开的关停顺序问题：Host 先应用 idle Core 配置并关闭 TUN，之后才关闭 Core GLX session。远端尾包在该窗口继续进入，产生 `raw-ip tun writeback FAILED: file already closed`，本次累计 44 个失败回写。

## What Changes

### 1. Introduce one authoritative GLX recovery gate

所有 GLX 恢复触发源必须进入同一个 coordinator：

- default-interface changed/lost
- UDP read/write failure
- keepalive failure
- link/tunnel BFD timeout

触发源只提交 recovery intent，不能绕过物理出口与 route-plan readiness 检查直接拨号。

### 2. Publish and validate a physical egress snapshot

Windows TUN listener 必须在 route-plan barrier 完成后，向 GLX recovery coordinator 发布带 generation 的物理出口快照，至少包含：

- interface name/index
- 当前可用的物理网卡本地 IP
- route-plan version/state
- 观测时间与 network generation

GLX recovery 只能使用通过校验的快照。Meta/TUN 地址、未配置地址、down adapter、缺失 endpoint bypass 路由都必须被拒绝。

### 3. Bind recovery sockets to the selected physical address

Windows GLX recovery 不得继续用 `net.DialUDP(..., nil, ...)` 让系统自由选择源地址。恢复 socket 必须显式绑定已验证的物理网卡本地地址。

系统不得把 `100.63.1.46`、Meta interface 或其他 TUN/VNet 地址作为 GLX transport 的本地出口，也不得在校验失败时回退 wildcard bind。

### 4. Make newer network generations preempt in-flight recovery

当 recovery 正在 dial/handshake/backoff 时收到更新 generation：

- 立即取消旧 generation 的拨号或握手
- 丢弃旧 generation 的候选 socket 和结果
- 使用最新物理出口快照重新开始

不得继续等待旧尝试的四次控制握手超时。

### 5. Suppress stale BFD recovery after a successful rebind

socket generation 变化后必须重置或重新武装 BFD 状态。旧 socket 的 BFD 时间戳和超时事件不得在新 session ready 后立刻触发第二次 recovery。

### 6. Drain GLX before disabling TUN on manual disconnect

手动断开必须按以下顺序执行：

1. 禁止新的 recovery、whiteDns refresh 和业务写入
2. 关闭 Core GLX sessions，并确认 session/read loop 已停止
3. 关闭 Host data-plane/link manager
4. 应用 idle Core 配置并关闭 TUN
5. 清理运行态并进入 `DISCONNECTED`

### 7. Add deterministic observability and regression coverage

Core runtime 必须暴露 recovery phase、desired/attempt generation、选定物理出口、阻塞原因和 generation 抢占次数。自动化测试与实机验收必须能直接判定是否出现 Meta bind、旧 generation 提交或 TUN 关闭后的尾包回写。

## Capabilities

### New Capabilities

- `windows-glx-network-recovery`: 规范 Windows 网络切换期间 GLX 的物理出口门控、generation 抢占、BFD 去重和安全断开顺序

## Impact

- `UgreenConnectCore/adapter/outbound/glx.go`
- `UgreenConnectCore/adapter/outbound/glx_test.go`
- `UgreenConnectCore/listener/sing_tun/server.go`
- `UgreenConnectCore/listener/sing_tun/network_recovery_test.go`
- `UgreenConnectHost/main.go`
- `UgreenConnectHost/network_recovery.go`
- `UgreenConnectHost/network_recovery_test.go`
- Core `/runtime/glx` 与 `/runtime/glx/close` 运行时契约

## Boundaries

- 本 change 不引入 NAT 或 system-stack DIRECT 旁路
- 本 change 不改变 all-traffic TUN 与 mihomo rules 的业务分流模型
- 本 change 不通过 Core reload、TUN rebuild 或 GeoIP 路由重装解决切网问题
- 本 change 不允许以 wildcard bind 或 Host 物理 UDP fallback 掩盖物理出口未就绪
- 非 Windows 平台保持现有拨号行为，除非后续单独采用同一契约
