## 1. Baseline and Reproduction

- [x] 1.1 固化 2026-07-15 14:46 日志时序，记录两次 `physical -> Meta -> physical` recovery 和 disconnect 尾包失败
- [x] 1.2 新增可自动运行的 recovery harness，能够复现“write failure 早于 interface generation”的竞态
- [x] 1.3 明确 Windows Meta/TUN interface 与 VNet 地址的判定来源，禁止依赖字符串猜测作为唯一判断

## 2. Physical Egress Snapshot Contract

- [x] 2.1 在 Core 定义 immutable physical egress snapshot，包含 generation、interface identity、local address 和 route-plan version/state
- [x] 2.2 在 default-interface callback 捕获 interface identity，并在 route-plan barrier READY 后发布有效快照
- [x] 2.3 对 `default-interface-lost` 发布无效快照并推进 generation，使旧 attempt 立即失效
- [ ] 2.4 实现拨号前 revalidation：adapter up、地址仍分配、endpoint protective route 指向同一物理 interface
- [ ] 2.5 补 snapshot validation 单元测试，覆盖 Meta、unspecified、stale address、route-plan pending 和有效 WLAN

## 3. Unified Recovery Coordinator

- [x] 3.1 将 write/read/keepalive/BFD/interface 触发统一转换为 recovery intent
- [x] 3.2 将当前 CAS-only singleflight 改为单 worker、latest-request storage、wake channel 和 attempt cancellation
- [x] 3.3 recovery 没有有效 egress 时进入 `WAITING_EGRESS`，不得调用 dialer
- [x] 3.4 定义 recovery reason 优先级，网络 generation 原因不得被同代旧 BFD reason 覆盖
- [x] 3.5 补并发测试，确认大量重复 intent 只运行一个 worker，但最新 generation 一定被消费

## 4. Explicit Physical Binding

- [x] 4.1 Windows recovery dial 使用 snapshot local IP 显式构造 UDP local address
- [x] 4.2 删除 Windows recovery 的 wildcard/nil local bind 和 bind 失败后的 wildcard fallback
- [x] 4.3 socket 创建后校验实际 LocalAddr 与 snapshot 一致，不一致时关闭并计入 invalid egress reject
- [x] 4.4 补测试确认 recovery 永远不会提交 Meta/TUN/VNet local address
- [x] 4.5 保持非 Windows 平台现有行为，并补 build-tag 编译检查

## 5. Generation Preemption

- [x] 5.1 为 dial/handshake/backoff attempt 捕获 context 和 attempt generation
- [x] 5.2 让控制握手等待支持 context/wake 取消，禁止旧代完整超时后才切换
- [x] 5.3 在 dial 前、socket swap 前、handshake 后和 ACTIVE commit 前校验 desired generation
- [x] 5.4 关闭并丢弃所有 stale generation candidate sockets/results
- [x] 5.5 补测试：generation 1 handshake 阻塞时发布 generation 2，generation 2 必须抢占并成功提交

## 6. BFD Recovery Isolation

- [x] 6.1 将 BFD timeout 状态与当前 connSerial/socket generation 绑定
- [x] 6.2 socket reset 时清理旧 BFD timestamp/state 并设置新连接 grace/arming 条件
- [x] 6.3 丢弃同 generation recovery 成功后到达的旧 BFD timeout
- [x] 6.4 补回归测试，确认 session ready 后不会立即发生重复 `link_bfd_timeout` recovery

## 7. Drain-First Disconnect

- [x] 7.1 Host 开始断开时先停止 recovery monitor、whiteDns refresh 和新业务写入
- [x] 7.2 将 `closeCoreGLXSessions("manual_disconnect")` 移到 idle Core config/TUN disable 之前
- [x] 7.3 让 `/runtime/glx/close` 返回可验证的 drain 结果，并确认 session/read loop/recovery worker 均已停止
- [x] 7.4 drain 超时或失败时执行 stop-Core fallback，并输出 `GLX_DRAIN_TIMEOUT`
- [x] 7.5 补 Host 调用顺序测试：GLX drain 必须先于 idle apply
- [x] 7.6 补 Core 测试：drain 后不得启动 recovery 或 lazy-create 新 session

## 8. State and Observability

- [x] 8.1 扩展 `/runtime/glx`，输出 recovery phase、desired/attempt generation、egress identity、blocked reason 和 preemption/reject counters
- [x] 8.2 Host 保持 `NETWORK_REBINDING -> WHITE_DNS_REFRESHING -> CONNECTED`，并只接受最新 generation ready
- [x] 8.3 每个最终 generation 最多触发一次 whiteDns force refresh
- [ ] 8.4 日志明确区分 intent received、waiting egress、attempt preempted、physical bind、session ready 和 drain complete
- [x] 8.5 修正 recovery reason 覆盖问题，运行态必须保留最终有效 generation 的权威原因

## 9. Regression and Release Validation

- [x] 9.1 运行 Core 定向测试：`go test ./adapter/outbound ./listener/sing_tun`
- [x] 9.2 运行 Host 测试：`go test ./...`
- [x] 9.3 运行 Windows release 构建，生成 `UgreenConnectCore.exe` 和 `UgreenConnectHost.exe`
- [ ] 9.4 实机执行 `Wi-Fi A -> Wi-Fi B -> Wi-Fi A`，确认无 `newLocal=100.63.1.46`
- [ ] 9.5 确认两次恢复均使用最新物理地址，且每代只刷新一次 whiteDns
- [ ] 9.6 确认切网期间 Core PID、TUN instance、StableInstallKey 和 GeoIP stable group 不变化
- [ ] 9.7 手动断开并确认没有 `raw-ip tun writeback FAILED: file already closed`
- [ ] 9.8 将实机时间线、恢复耗时和最终结论回填到本 change

## Automated Validation Record (2026-07-15)

- `go test ./adapter/outbound ./listener/sing_tun -count=1`: passed
- `go test -race ./adapter/outbound ./listener/sing_tun -count=1`: passed
- `go test ./...` in `UgreenConnectHost`: passed
- `go test -race . -run 'TestRunCoreDisconnectSequence|TestHandleCoreGLXRecoveryReady|TestCoreGLXRecoveryTracker' -count=1`: passed
- `go test -vet=off ./...` in `UgreenConnectCore`: passed; default vet remains blocked by pre-existing non-constant format warnings outside this change
- `UgreenConnectCore.exe`: built with `GOAMD64=v3` and `with_gvisor`
- `UgreenConnectHost.exe`: built with `GOAMD64=v3`
- Linux amd64 compile check for the affected Core packages: passed
- Release output: `D:\workspace\20260630\UgreenConnect\src\output\release\windows`
- Real Windows Wi-Fi switching and disconnect log acceptance remains pending in tasks 9.4-9.8
