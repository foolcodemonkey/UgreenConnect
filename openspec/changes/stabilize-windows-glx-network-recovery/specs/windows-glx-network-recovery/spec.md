## Capability: windows-glx-network-recovery

### Summary

Windows 网络切换期间，UgreenConnect 必须等待经过验证的物理出口和 route-plan readiness，再恢复 GLX transport；恢复过程必须支持新 generation 抢占，并在手动断开时先 drain GLX、后关闭 TUN。

## ADDED Requirements

### Requirement: Unified GLX recovery gate

default-interface、UDP read/write、keepalive 和 BFD 触发的恢复 MUST 进入同一个 recovery coordinator。

任何触发源 MUST NOT 绕过 coordinator 直接创建或替换 GLX UDP socket。

#### Scenario: Multiple triggers arrive for one network failure

- **GIVEN** 同一次 Wi-Fi 切换先后产生 write failure、default-interface changed 和 BFD timeout
- **WHEN** 这些 recovery intent 到达 Core
- **THEN** Core MUST 使用一个 recovery worker 处理最新状态
- **AND** 任一触发源 MUST NOT 直接执行未门控的 GLX dial

### Requirement: Valid physical egress snapshot

Windows GLX recovery 开始拨号前 MUST 持有与当前 desired network generation 对应的有效物理出口快照。

快照 MUST 证明物理 interface 为 up、local address 当前属于该 interface、interface/address 不属于 Meta/TUN/VNet、route plan 已 READY，且 NC endpoint protective route 指向该 interface。

#### Scenario: Write failure happens before new Wi-Fi is ready

- **GIVEN** GLX 使用 Wi-Fi A，且该 interface/address 已失效
- **AND** UDP write failure 早于 default-interface callback
- **WHEN** recovery intent 被提交
- **THEN** Core MUST enter `WAITING_EGRESS`
- **AND** Core MUST NOT dial until a valid physical egress snapshot is published

### Requirement: Explicit physical source binding

Windows GLX recovery socket MUST 显式绑定快照中的物理 local address。

实现 MUST 拒绝 `nil`/wildcard local bind、当前 VNet 地址、Meta/TUN interface address，以及与快照 interface 不一致的实际 socket LocalAddr。显式 bind 失败时 MUST NOT 回退 wildcard bind。

#### Scenario: New Wi-Fi snapshot becomes ready

- **GIVEN** recovery 正在等待有效出口
- **WHEN** route-plan barrier 为 Wi-Fi B 发布最新 generation 的有效物理出口快照
- **THEN** Core MUST bind the recovery socket to Wi-Fi B's local address
- **AND** Core MUST NOT bind `100.63.1.46` or another Meta/TUN/VNet address

### Requirement: Network generation preemption

当 recovery 的 dial、handshake 或 backoff 尚未完成时，如果收到更高 network generation，旧 attempt MUST 被取消，旧候选 socket MUST 被关闭，旧结果 MUST NOT 提交到 active session，并且 recovery MUST 使用最新快照重新开始。

#### Scenario: New generation arrives during handshake

- **GIVEN** generation 1 正在等待 GLX control handshake
- **WHEN** generation 2 的物理出口快照到达
- **THEN** generation 1 attempt MUST be canceled immediately
- **AND** generation 2 MUST start without waiting for generation 1's full timeout sequence

### Requirement: Revalidation of a reusable physical snapshot

UDP write/read、keepalive 或 BFD 失败 MAY 复用当前 generation 的物理出口快照，但拨号前 MUST 重新验证该快照。

如果原物理地址已从 interface 移除，系统 MUST 进入 `WAITING_EGRESS`，并且 MUST NOT 让 Windows 自动选择 TUN 地址。

#### Scenario: Transient transport failure occurs without an interface change

- **GIVEN** 当前物理 interface、local address 和 endpoint route 仍然有效
- **WHEN** GLX transport 出现瞬时 write failure
- **THEN** recovery MAY reuse the current snapshot
- **AND** the replacement socket MUST still bind that verified physical address

### Requirement: BFD state scoped to socket generation

每次 GLX socket 被替换后，上一 socket 的 BFD timestamp、状态和 pending timeout MUST 失效。

新 socket 未完成 BFD 初始化或 recovery grace 前，旧 BFD 状态 MUST NOT 触发第二次 recovery。

#### Scenario: Old BFD timeout arrives after recovery

- **GIVEN** a new socket generation has completed recovery and is ready
- **WHEN** an old socket's BFD timeout event arrives
- **THEN** Core MUST discard the stale timeout
- **AND** Core MUST NOT start another recovery for that event

### Requirement: Latest-generation whiteDns refresh

Host MUST 只在最新 network generation 的 GLX session ready 后执行 whiteDns force refresh。

旧 generation 的 ready、失败或 BFD 事件 MUST NOT 触发额外刷新、覆盖最新 recovery reason，或将 Host 错误推进到 `CONNECTED`。

#### Scenario: Latest generation recovery completes

- **GIVEN** Host is in `NETWORK_REBINDING`
- **WHEN** the latest generation GLX session becomes ready
- **THEN** Host MUST enter `WHITE_DNS_REFRESHING`
- **AND** Host MUST perform one force refresh for that generation
- **AND** Host MUST enter `CONNECTED` only after required whiteDns readiness succeeds

### Requirement: Drain GLX before disabling TUN

手动断开时，Host MUST 先禁止新 recovery 和业务写入，再关闭并确认 Core GLX sessions/read loops 已退出，最后才应用 idle Core config 并关闭 TUN。

如果 drain 失败或超时，Host MUST 停止 Core 作为 fallback，并输出明确错误。

#### Scenario: User disconnects while GLX has inbound traffic

- **GIVEN** GLX session and TUN are active
- **WHEN** the user requests disconnect
- **THEN** Host MUST drain and close GLX before disabling TUN
- **AND** Core MUST NOT attempt raw-IP writeback after the TUN is closed
- **AND** the final state MUST be `DISCONNECTED`

### Requirement: Preserve stable data-plane infrastructure

普通 Wi-Fi 切换 recovery MUST NOT 重启 Core、重建 TUN、重装稳定 GeoIP route group 或执行无关的完整 Core config reload。

允许的变化只包括 endpoint protective route、GLX transport socket、network generation 和 whiteDns 动态结果。

#### Scenario: Wi-Fi changes while the route plan is stable

- **GIVEN** the active route plan and StableInstallKey are unchanged
- **WHEN** Windows switches from Wi-Fi A to Wi-Fi B
- **THEN** Core PID and TUN instance MUST remain unchanged
- **AND** the stable GeoIP route group MUST NOT be reinstalled

### Requirement: Observable recovery state

Core runtime MUST 报告 desired/attempt network generation、recovery phase、blocked reason、物理 interface/local address、route-plan version、generation preemption、invalid egress reject 和 draining 状态。

这些字段 MUST 足以在不抓包的情况下判断是否发生 Meta bind、stale generation commit 或 drain 顺序错误。

#### Scenario: No physical network is available

- **GIVEN** the default physical interface is lost
- **WHEN** no valid replacement interface is available
- **THEN** Core MUST remain blocked without dialing Meta/TUN
- **AND** runtime diagnostics MUST report `WAITING_EGRESS` and the blocking reason
