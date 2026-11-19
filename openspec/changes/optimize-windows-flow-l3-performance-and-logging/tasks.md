## 1. Baseline and Contract Review

- [x] 1.1 记录 2026-07-17 实机 PacketView/frame pool/queue 指标和 TCP/UDP 路由结果
- [x] 1.2 确认当前 Windows logging source 是自动生成的 `ugreenconnect-logging.json`，默认 debug
- [x] 1.3 确认剩余代码热点：disabled log formatting、逐包 telemetry lock、`connMu`、inbound `MakeWithData` copy 和 TCP Relay
- [x] 1.4 用户确认 proposal 中五条 assumptions，尤其是升级保留人工 debug 与服务重启生效

## 2. Windows Registry Log-Level Contract

- [x] 2.1 将 logging profile 从 bool 改为 canonical level/source/warning 模型
- [x] 2.2 新增 Windows registry reader，从 64 位视图读取 `HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect\LogLevel`
- [x] 2.3 支持 debug/info/warning/error/silent 和 warn alias，非法或缺失时回退 debug
- [x] 2.4 Host slog、embedded MQTT 和所有 Core YAML 渲染统一使用 effective level
- [x] 2.5 runtime/startup 诊断输出 effective level 和 source
- [x] 2.6 增加 Windows/non-Windows build-tag、解析和一致性单元测试

## 3. Installer and Legacy JSON Migration

- [x] 3.1 Inno 增加 `DefaultLogLevel`，Release 默认 `info`
- [x] 3.2 仅在注册表值不存在时写 `LogLevel`，升级/修复保留人工值
- [x] 3.3 打包脚本显式传递 `/DDefaultLogLevel=info`
- [x] 3.4 Windows 停止创建/读取 `ugreenconnect-logging.json`
- [x] 3.5 从安装包 whitelist 删除 logging JSON，并安全清理旧自动生成文件
- [x] 3.6 验证 Android/Linux 仍使用现有 platform logging profile

## 4. Logging Hot-Path Optimization

- [x] 4.1 Host/Core 在字符串格式化、payload stringify 和 dump 前检查 level enabled
- [x] 4.2 Core 高频 GLX/BFD/control 成功日志降为 debug、采样或周期 summary
- [x] 4.3 保留 session/recovery/BFD transition 与全部 WARN/ERROR/FATAL
- [x] 4.4 增加日志量回归工具，统计 bytes、lines 和 level distribution
- [ ] 4.5 固定 workload 下验证 info 日志量不超过 debug baseline 的 20%

## 5. Reproducible Profiling Gate

- [x] 5.1 增加通过本机 named-pipe controller 捕获 CPU/heap/allocs/mutex/block profile 的脚本
- [x] 5.2 固化 idle、单 TCP、32 TCP、UDP/QUIC 和混合路由 workload
- [ ] 5.3 记录 raw_ip、当前 flow_over_l3 和每阶段优化后的 baseline
- [x] 5.4 profile 输出关联 `/runtime/glx` snapshot、binary hash、配置 digest 和 network generation
- [x] 5.5 profiler 仅挂载到 named pipe；TCP/TLS/LAN 不挂载，配置 secret 时 pipe 同样校验 Bearer

## 6. Low-Risk Per-Packet Lock Reduction

- [x] 6.1 将 lastRxAt/lastTxAt 改为 atomic timestamp，并保持 runtime 格式不变
- [x] 6.2 将 GLX time epoch/base/diff 改为 immutable atomic snapshot
- [x] 6.3 增加并发、race 和 time-sync 更新测试；session 重建由新对象初始化原子状态
- [ ] 6.4 对比修改前后 mutex profile；未改善时记录结果，不扩大无锁范围

## 7. Owned Inbound Buffer

- [x] 7.1 在 `component/flowl3` 定义 owned writable inbound buffer 合同
- [x] 7.2 GLX read loop 直接读入 owned buffer，并按 payload offset 提交 FlowL3
- [x] 7.3 route miss、control、probe、invalid、close 和 panic 路径严格释放一次
- [x] 7.4 保留 `InjectInbound([]byte)` copy fallback 与最多 256 个并发 lease 的资源上限
- [x] 7.5 增加 pool hit/miss/bypass、copy fallback 和 outstanding runtime 指标
- [ ] 7.6 增加 race、fuzz、queue/drain、late packet 和 24 小时泄漏验证

## 8. Profile-Gated Transport Writer

- [ ] 8.1 测量 `connMu` wait、UDP write duration 和 control/data contention
- [ ] 8.2 若热点低于门槛，记录证据并保留当前实现
- [ ] 8.3 若达到门槛，实现单 ordered writer ownership 和 control/BFD 有界优先级
- [ ] 8.4 确认 `pktSeq` wire 顺序、generation preemption、rebind 和 pool release
- [ ] 8.5 压力测试不得新增 queue drop、BFD timeout 或 session reset

## 9. Profile-Gated TCP Relay Adapter

- [ ] 9.1 测量 Relay/gonet 的 CPU、allocation、copy size 和 goroutine blocking
- [ ] 9.2 若热点低于门槛，记录证据并继续使用 pooled `bufio.Copy`
- [ ] 9.3 若达到门槛，为 gonet TCP 增加可回退的 ReadWaiter/ExtendedConn adapter
- [ ] 9.4 覆盖 half-close、FIN、RST、deadline、cancel、large transfer 和 slow reader
- [ ] 9.5 验证 CPU 至少降低 5% 或目标热点至少降低 10%，且吞吐/P95 不越界

## 10. Release and Acceptance

- [x] 10.1 运行 Host 全量单测
- [x] 10.2 运行 Core with_gvisor tagged、race、benchmark 和 vet
- [ ] 10.3 编译 Release 安装包并验证 fresh install `LogLevel=info`
- [ ] 10.4 验证 registry debug、info、warning、error、silent 与非法值
- [ ] 10.5 验证升级保留人工 debug，卸载删除 UgreenConnect 自有键
- [ ] 10.6 实机验证 Google US、gov.hk HK、CN DIRECT 和 whiteDns UDP
- [ ] 10.7 执行 Wi-Fi 切换、BFD recovery 和 manual disconnect 回归
- [ ] 10.8 完成 24 小时长稳和 before/after 性能报告
- [x] 10.9 将当前实现、基准、产物和剩余实机门槛同步到 `docs/ugreenconnect-flow-over-l3-final-architecture.md`

## Completion Rules

- profile-gated task 可以以“门槛未满足，因此不修改代码”完成，但必须附 profile 证据。
- 不能为了勾选任务启用多 worker、并发 UDP write 或 vectored UDP。
- 任一性能优化未达到收益门槛或导致功能/稳定性回归时必须回滚该阶段。

## Implementation Evidence (2026-07-17)

- `go test -race -tags with_gvisor` 已覆盖 atomic telemetry、owned commit、route miss、池耗尽和 GLX 早退/panic 释放。
- `go vet -tags with_gvisor ./component/flowl3 ./adapter/outbound ./tunnel` 通过。
- `capture-flow-l3-profile.ps1` 负责 profile 与 runtime/hash 元数据；`invoke-flow-l3-workload.ps1` 固化六类 workload；`measure-flow-l3-logs.ps1` 统计日志量。
- owned lease 独占微基准五轮为 `102.1-147.0 ns/op`、`0 B/op`、`0 allocs/op`；默认 MTU 使用 2048 字节 View，而非每包 64 KB。
- Inno 已使用 `/DDefaultLogLevel=info` 独立编译成功，验证安装包 SHA-256 为 `2F55C81C05B83CC887FD4BE65E7B203368E38DEE73E834562F300D652E76F4D7`；本机注册表当前缺失 `LogLevel`，未修改系统状态，因此 fresh-install/upgrade/uninstall 仍保留为实机验收。
- 当前机器 Core 未连接，因此 4.5、5.3、6.4、8、9 和实机/长稳验收保持未完成，不能用代码检查替代 profile 数据。
