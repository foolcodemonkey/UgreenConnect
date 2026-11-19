## 1. OpenSpec Baseline

- [x] 1.1 记录 Android 二次连接失败的现场证据和根因判断
- [x] 1.2 明确第一阶段只修 Host async lifecycle，不动 UI 样式和用户可见业务流程
- [x] 1.3 明确 Windows 第一阶段不改进程模型、不改编译产物、不改 UI/服务边界
- [x] 1.4 明确 Android 长期目标是 VpnService-owned runtime，而不是 UI/Host 分裂所有权

## 2. Immediate Bug Fix: Host Async Generation

- [x] 2.1 在 Host supervisor 中新增连接或数据面 generation 字段
- [x] 2.2 增加 `advance/current/isCurrent` helper，语义独立于 `sessionGeneration`
- [x] 2.3 在 connect orchestration 开始时推进 generation，使旧 disconnected worker 不能污染新连接
- [x] 2.4 在 disconnect orchestration 开始时推进 generation，使旧 connect/finalize worker 立即失效
- [x] 2.5 在 logout/session replacement/runtime shutdown 路径推进 generation
- [x] 2.6 给 `startDeferredRouteTableFinalize()` 加 connection generation guard
- [x] 2.7 给 foreground data-plane pending apply 加 connection generation guard
- [x] 2.8 审查所有异步 `setConnectState()` 写入点，确保 stale worker 写状态前会检查 generation
- [x] 2.9 旧 worker 失效时只记录 info/debug 日志，不覆盖当前状态

## 3. Regression Tests

- [x] 3.1 为 deferred route finalize 补单元测试：断开后旧 finalize 不得写回 `ROUTE_TABLE_SYNCING`
- [x] 3.2 为断开后快速重连补单元测试：旧 connection generation worker 不得污染新 generation
- [x] 3.3 为 logout/session replacement 补测试：旧数据面 worker 不得越过 session/runtime 清理
- [x] 3.4 为 Windows 共享语义补测试或扩展现有 Host 测试，确认 generation guard 不依赖 Android-only 行为

## 4. Build and Local Verification

- [x] 4.1 运行 `go test .` in `UgreenConnectHost`
- [x] 4.2 运行 Android Kotlin 编译：`.\gradlew.bat :app:compileDebugKotlin`
- [x] 4.3 运行 Android 单元测试：`.\gradlew.bat :app:testDebugUnitTest`
- [x] 4.4 运行 Android debug 打包：`.\gradlew.bat :app:assembleDebug`
- [x] 4.5 检查 git diff，确认没有 UI 样式和可见流程改动

## 5. Android Device Validation

- [x] 5.1 安装 debug APK 到手机
- [x] 5.2 冷启动后首连成功，确认能走代理
- [x] 5.3 点击断开，确认 Host 状态稳定为 `DISCONNECTED` 或等价可重连状态
- [x] 5.4 断开后等待超过 route finalize 最大/下一轮 backoff 的观测窗口，确认旧 worker 没有写回 `ROUTE_TABLE_SYNCING`
- [x] 5.5 再次点击连接，确认能重新走到 dataplane attached/healthy
- [x] 5.6 点击退出 App，确认无 orphan `linker64`
- [x] 5.7 抓取 `host.log`、`core.log`、`host-runtime.json`、`dataplane-spec.json` 作为验收证据

## 6. Windows Compatibility Validation

- [x] 6.1 运行 Host 共享测试，确认 Windows 不受 generation guard 破坏
- [ ] 6.2 如有 Windows 本地服务/Host 测试，验证连接、断开、重连语义不变
- [x] 6.3 确认本 change 不要求 Windows 合并 Host/Core exe
- [x] 6.4 确认 Android `.so` 目标架构仅是后续路线，不改变当前 Windows build 输出

## 7. Android Orchestration Follow-up

- [x] 7.1 继续收敛 `AndroidConnectionManager` / `AndroidRuntimeBackend` / `ProcessRuntimeBackend` 边界
- [x] 7.2 确认 manager public surface 不出现 `HostConnectApi`、`HostConnectStatusData`、`UgreenConnectHostService` 等 Host 专属类型
- [x] 7.3 为 `restore()` 保留轻量恢复语义，并补 App 进程重建、VPN revoke、Host 存活但 dataplane 断开的矩阵测试
- [x] 7.4 将 `afterLogin()` 标记为阶段性折中，后续从 connection manager 中移出认证编排

## 8. Target Architecture Follow-up

- [x] 8.1 设计 `UgreenConnectVpnService` 作为 runtime owner 的接口
- [x] 8.2 定义 VpnService-owned snapshot，包括 control ready、attach ready、dataplane ready、error、cleanup state
- [x] 8.3 设计 `NativeRuntimeBackend` 与 `ProcessRuntimeBackend` 可切换接口
- [x] 8.4 设计 JNI runtime 最小 surface 和 capability 注册方式
- [x] 8.5 规划 Android `.so` 构建，同时保留 Windows exe/service 构建
- [x] 8.6a 将 manager 对 VPN prepare/start/attach/detach/stop/shutdown 的调用入口迁到 runtime owner 过渡层
- [x] 8.6b1 将 TUN attach/detach 的实际执行迁到 `UgreenConnectVpnService` runtime facade，`ProcessRuntimeBackend` 不再直接持有 core bridge
- [x] 8.6b2 将 runtime start/stop 的实际执行入口迁到 `UgreenConnectVpnService` runtime facade，保持现有 HostService 进程模型不变
- [x] 8.7 降级 HostService 强启动和旁路 cleanup 逻辑：App/session/MQTT 只走 runtime facade，保留现有进程模型与冷启动预热行为
- [x] 8.8 新增 `VpnServiceRuntimeController`，将 connect/disconnect/shutdown 串行化并引入 Android owner operation generation
- [x] 8.9 将 `ProcessVpnServiceRuntimeOwner` 改为 controller 薄壳，fd attach/detach/close 顺序由 VpnService-owned controller 决定
- [x] 8.10 将 `UgreenConnectVpnService.teardownVpn()` 作为 fd cleanup 最后防线：关闭 TUN 前 best-effort detach core bridge
- [ ] 8.11 引入 Android native runtime `.so` 构建入口，并用 `NativeRuntimeBackend` 替换当前 process backend
- [x] 8.11a 新增 `UgreenConnectAndroidRuntime` Go module，提供最小 C ABI/JNI runtime surface
- [x] 8.11b 新增独立 Android runtime `.so` 构建脚本，不接入默认 Gradle preBuild
- [x] 8.11c 新增 Kotlin `JniNativeRuntimeBackend` / `NativeAndroidRuntimeBackend` 骨架，默认不启用
- [x] 8.11d 新增默认关闭的 backend factory 切换点，默认仍选择 `ProcessRuntimeBackend`
- [x] 8.11e 新增 `UgreenConnectRuntimeContract`，让 Host 与 Android `.so` 共享 bootstrap/status/dataplane/native response schema
- [x] 8.11f 将 backend attach contract 改为显式接收 VpnService 当前 TUN fd，`ProcessRuntimeBackend` 兼容忽略，`NativeAndroidRuntimeBackend` 使用该 fd
- [x] 8.11g 新增 `ugreenconnect.includeNativeRuntime` Gradle 实验开关：默认不打包/不启用，显式开启时打包 `libugreenconnect_runtime.so` 并选择 native backend
- [x] 8.11h 将真实 Host supervisor 编排入口迁入 Android native runtime `.so`，替代纯 stub status；旧 HTTP handler 与 JNI surface 共享同一 runtime API 层
- [x] 8.11i 将真实 Core 数据面/TUN attach 逻辑迁入 native runtime，由 VpnService 传入 fd
- [ ] 8.11j 真机验证 native runtime 后再替换默认 process backend
- [ ] 8.11k 删除 Android 对 Host/Core 双进程强依赖，Windows 仍保持现有 exe/service 输出
- [x] 8.12a 真机确认 per-session capability cleanup 不能作为快速重连依赖：`LocalServerSocket.close()` 后 accept thread 仍可能短时间存活
- [x] 8.12b 将 Android `protect` / owner uid capability socket 改为 VpnService/app process 长生命周期，普通 disconnect/reconnect 不再 stop/rebind
- [x] 8.12c 将普通 disconnect 固定为 `detach native dataplane -> close TUN fd -> publish disconnected`，capability server 只在 `onDestroy()` / `onRevoke()` / 进程退出时释放
- [x] 8.12d 真机验证断开后重连不再出现 `Address already in use`
- [ ] 8.12e 验证 `ACTION_STOP` / foreground service / notification 生命周期，确认长生命周期 capability server 后无 ANR 和通知残留

## 9. Documentation and Handoff

- [x] 9.1 将当前 bug 修复结论同步到本 OpenSpec
- [x] 9.2 修复完成后更新 tasks 勾选状态
- [x] 9.3 若实现中发现 generation 需要拆成 connection/dataPlane 两级，更新 design.md
- [x] 9.4 将真机验证结果写入后续 PR 或交接说明

## 10. Remaining Stabilization

- [ ] 10.1 收敛 native runtime 当前状态源：修正 `core-tun-bridge.json attached=true` 与 `dataplane-spec.json FETCHING_LINKS/blocked` 同时存在的状态不一致
- [ ] 10.2 审查 Host warmup / MQTT / route pending 写回路径，防止中间态覆盖已经 attached 的 active dataplane 状态
- [ ] 10.3 分析 `mqtt connection lost: EOF` 重连抖动和 `no_export_sn_from_acc` route pending，判断是否会影响 runtime snapshot
- [ ] 10.4 补 capability server 生命周期测试或可测试抽象，覆盖普通 disconnect 不 stop/rebind、reconnect 幂等复用
- [ ] 10.5 在 native runtime 默认化前，列出并清理 Android 仍依赖 Host/Core 双进程模型的调用点

## Validation Notes

- Android device validation passed for connect, disconnect, reconnect, and quit App.
- `host.log` showed stale route finalize being discarded by connection generation instead of writing back `ROUTE_TABLE_SYNCING`.
- After quit App, process inspection showed no orphan `linker64`; only the Android app process remained, which is normal Android process retention.
- `dataplane-spec.json` returned to `DISCONNECTED` / `blocked`, and `core-tun-bridge.json` reported `attached=false`.
- Native runtime validation later exposed reconnect failure caused by capability socket rebinding: `Address already in use` on `@ugreenconnect_vpn_protect`.
- Per-session stop/join was tested and rejected on device because protect/owner uid accept threads could remain alive after `LocalServerSocket.close()`.
- Accepted fix is long-lived capability servers: ordinary disconnect no longer stops protect/owner uid sockets, and reconnect reuses the existing endpoints.
- Latest device validation after that fix showed no `Address already in use`, no fdsan/double-close crash, and `core-tun-bridge.json` reported `attached=true`.
- Remaining observed risk: `dataplane-spec.json` can still show `controllerMeta.state=FETCHING_LINKS` / `androidTunAttachMode=blocked` while `core-tun-bridge.json` reports `attached=true`; this is now tracked as status-source cleanup, not as TUN fd ownership failure.
