## 1. OpenSpec Baseline

- [ ] 1.1 冻结本 change 的共享层范围，明确该 change 只收敛 Host/Core 共享契约、测试矩阵和保护原则
- [ ] 1.2 标记 `android-end-to-end-integration` 为平台实现层 change，并在后续补一版 Windows 对齐 change
- [ ] 1.3 对齐共享术语，至少统一 `CONNECTED_CONTROL`、`DATAPLANE_ATTACH_READY`、`DATAPLANE_HEALTHY`、`DEGRADED`、`ROLLBACK`
- [ ] 1.4 输出一份共享层与平台层责任边界表，明确哪些问题必须在 Host/Core 统一解决，哪些由 Android/Windows 分别适配
- [ ] 1.5 确认现有 Android 调试结论与 Windows 运行模型是否属于同一类共享契约缺口，避免把共享问题误归类为单平台问题

## 2. Shared Runtime Contract

- [ ] 2.1 在 Host 运行时状态中区分控制面 ready、attach ready、attach success、health success、rollback/degraded
- [ ] 2.2 统一完整连接成功的对外口径，禁止平台只凭控制面或 attach 成功就宣布 fully connected
- [ ] 2.3 为共享状态补统一错误码和失败原因字段，覆盖控制面未就绪、attach 失败、探活失败、出口不可用、回滚触发
- [ ] 2.4 为共享状态定义字段级契约，明确哪些字段必须由 Host 提供、哪些字段由 Core 回传、哪些字段仅供平台展示
- [ ] 2.5 统一二次连接、断开重连、残留会话清理的共享判定标准，禁止平台各自维护不同 stale-session 规则
- [ ] 2.6 为 UI/日志/runtime 输出建立统一状态映射，避免同一时刻 Host、Core、平台层展示不同结论
- [x] 2.7 定义 Host-owned auth/session 契约，明确运行时登录态必须由 Host 持有并驱动副作用
- [x] 2.8 规定平台登录、刷新、退出、心跳等认证动作与本地 Host API 的关系，禁止 steady-state 依赖额外 session sync

## 3. Dataplane Health Gate

- [ ] 3.1 设计共享数据面健康校验最小闭环，明确探活输入、输出和成功阈值
- [ ] 3.2 规定 attach 成功后必须先通过健康闸门，再进入完整连接成功态
- [ ] 3.3 定义健康闸门失败后的共享行为，至少覆盖 degraded、stub、rollback 三类结果
- [ ] 3.4 明确健康校验的最小验收维度，至少覆盖控制面 ready、真实流量出站、回包或等价探测成功
- [ ] 3.5 规定健康闸门与平台流量接管的先后关系，避免流量已接管但尚未具备保护动作
- [ ] 3.6 定义健康校验失败后的重试、降级和保护触发边界，避免无限重试或静默黑洞
- [ ] 3.7 明确哪些探活属于共享层逻辑，哪些探活属于平台层补充诊断，防止重复实现或口径不一致

## 4. Diagnostics Alignment

- [ ] 4.1 统一运行时诊断的事实源，确保诊断读取路径与真实连接链路一致
- [ ] 4.2 审查 Android 和 Windows 当前诊断实现，找出所有误走远端、误走旁路的检查项
- [ ] 4.3 统一诊断输出字段，至少能看出 control ready、dataplane attach、dataplane health、rollback state
- [ ] 4.4 为诊断建立“真实连接路径 vs 诊断读取路径”对照表，逐项消除不一致项
- [ ] 4.5 明确诊断中哪些失败属于误报、哪些属于真实阻断，并统一错误分级
- [ ] 4.6 统一平台导出日志与共享运行态字段，保证 Android 和 Windows 都能定位到 Host/Core 的同一层问题

## 5. Runtime Protection and Rollback

- [ ] 5.1 定义共享保护触发条件，例如默认流量已接管但健康探测失败
- [ ] 5.2 规定 Host/Core 如何协同进入保护态，并向平台层暴露明确动作建议
- [ ] 5.3 定义 Android 和 Windows 的平台回滚动作映射，确保两端都能恢复默认网络出口
- [ ] 5.4 定义“控制面存活但数据面不可用”的共享保护态，避免系统继续伪装成 fully connected
- [ ] 5.5 明确回滚动作完成后的共享终态，区分 rollback success、rollback partial、rollback failed
- [ ] 5.6 规定保护态下的 UI/日志/诊断表现，确保用户和研发都能识别真实风险而不是只看到已连接
- [ ] 5.7 统一 attach 失败、出口不可用、无回包、探活失败等场景与平台回滚动作的映射表

## 6. Android Alignment

- 已落地的一期实现：
- Android 连接状态已补 `CONTROL_READY / DATAPLANE_ATTACH_READY / DATAPLANE_CONNECTED` 分层辅助语义
- Android `core bridge attach` 后已增加 Host 侧 dataplane 确认，不再把 attach 调用本身视为完整成功
- Android 已补最小外部可达性探测，探测失败时执行 `detach + stop vpn + host disconnect` 本地回滚
- Android 运行时诊断已统一改走本地 Host 事实源，不再把 `/health`、`/host/status`、`/runtime/status` 打到公网
- Android 已补一期纯逻辑单元测试，覆盖 Host 状态分层、Host 可达性回退、attach 状态分类、最小健康闸门目标选择
- Android 运行时诊断已补最近一次 dataplane health probe 快照输出，可直接看到 probe `status/target/httpCode/message`
- Android 已补 connect poll 状态机纯逻辑测试，覆盖 attach-ready、full-connected、idle grace window、degraded/idle failure 等分支
- Android 当前 debug 包已完成 `assembleDebug` 构建验证，产物可落到 `app/build/outputs/apk/debug/app-debug.apk`
- Android 真机首连与二次连接已验证走通，成功路径已确认覆盖 `CONNECTED_CONTROL -> TUN attach -> DATAPLANE_CONNECTED -> dataplane health probe success`
- Android 真机验证仍暴露 `HostSessionSync -> /api/host/session -> 404 -> Host 重启` 风险，且会伴随 `127.0.0.1:7890 / :1053 address already in use` 噪音，需在下一轮修复 Host/App 会话同步契约
- Android 认证主链路已开始按方案 B 迁移到 Host-owned auth flow：登录、刷新、退出、账号读取、心跳已切到本地 Host auth API，连接主链路已移除 steady-state `HostSessionSync`
- 方案 B 首轮真机验证已确认不再出现 `HostSessionSync -> /api/host/session -> 404`，但暴露 Host `authGateway` 未复用统一 Android business outbound transport，导致 `/api/login` 命中 `[::1]:53` DNS 解析失败
- Host `authGateway` 已切换复用统一 `newBusinessHTTPTransport/newOutboundDialer`，并补回归测试，后续需重新装机验证 Host-owned auth flow 真机登录与首连/二次连接闭环
- 方案 B 二轮真机验证已确认 Host-owned auth flow 登录成功，`runtime/status.loginState=true`，首连已重新走通到 `DATAPLANE_CONNECTED + dataplane probe success`，且未再出现 `session 404` 与 `[::1]:53` DNS 错误
- 二次连接当前仍未闭环成功：断开链路可正常执行 `core bridge detach + HostTunApi.detach + /api/host/disconnect=200`，但重连时 `VpnService startTunnel failed: Address already in use`，随后 Host 被回落到 `DISCONNECTED`
- 已定位二次连接根因到 Android `VpnService` 辅助本地 socket 重绑竞态：重连时 `UgreenConnectVpnOwnerUidServer.start()` 在 `teardownVpn()` 后立即重绑 `ugreenconnect_vpn_owner_uid`，因旧 socket 名尚未完全释放而抛 `Address already in use`
- Android VPN 本地 server 已补“关闭后等待 accept 线程退出 + `Address already in use` 绑定重试”修复，并新增纯逻辑单测覆盖重试 helper；下一步需重新装机验证二次连接是否闭环成功
- Android 二次连接回归已通过：`/api/host/disconnect=200` 后再次 `/api/host/connect=200`，未再出现 `startTunnel failed: Address already in use`，`UgreenConnectVpnProtect/OwnerUid` 本地 server 能正常重绑，最终重新走到 `DATAPLANE_CONNECTED + dataplane probe success`
- Android 当前已完成并验证的主能力边界：Host-owned auth flow、首连、断开、二次连接、`dataplane health probe success`、本地 diagnostics 事实源一致性
- Android 当前仍待继续收口的点：`AuthStore` 角色进一步收窄、`HostSessionSync` 彻底退场、warmup/message pump 副作用专项验证、与 Windows 共享状态映射进一步统一
- Android 已进一步收窄 `AuthStore` 的登录位语义：当前仅作为 UI/冷启动缓存，启动恢复与心跳启动均已改按 Host `/runtime/status.loginState` 判断
- `HostSessionSync` 当前仅保留为迁移期兼容 helper，已明确标注为 transitional compatibility；steady-state 主链路不再引用该对象
- Host-owned auth/session 副作用链路已补充验证：`authGateway.captureTokens()/clearSession()` 会触发 `onSessionChanged`，`handleAuthSessionChanged(true)` 会驱动 `message pump` 保持运行、runtime cache hydrate 和 `session-ready` warmup，登出则清理 runtime cache 与 control-plane hot state
- 真机日志已观测到 Host 登录后 `runtime/status.loginState=true`、runtime cache 更新/重载，以及登出时 `runtime cache cleared on logout`，确认当前实现不再依赖 `404 -> Host 重启`
- Android 已开始补齐与 Windows 的本地 Host 业务入口对齐：除平台壳动作外，业务请求继续收敛到 `Host`，其中 `TerminalApi`、`VersionApi` 已从 App 直连远端迁移为 `App -> local Host -> remote business API`
- 当前新增收口方向已确认：继续补 `LOCAL_NEL_PENDING` vs `ROUTE_TABLE_PENDING` 区分与可观测性，并把 Android 普通 logout 收敛为 `Host auth success + cleanup best effort`

- [ ] 6.1 让 Android 当前连接/诊断/回滚逻辑对齐新的共享运行时契约
- [x] 6.2 校验 Android `VpnService` 接管后是否严格执行健康闸门和失败回滚
- [x] 6.3 清理 Android 端“真实连接链路”和“运行时诊断链路”不一致的问题
- [x] 6.4 对齐 Android `CONNECTED_CONTROL -> TUN attach -> health pass` 的成功路径，使其严格服从共享成功口径
- [ ] 6.5 审查 Android `VpnService` 默认路由接管、DNS 宣告、attach 后回滚动作，确认不再出现整机断网黑洞
- [ ] 6.6 为 Android 运行时补日志导出或可观测能力，确保能稳定拿到 `host.log`、`core.log` 与共享状态字段
- [ ] 6.7 清理 Android 平台特有的临时兜底逻辑，标记哪些仍属过渡实现、哪些已进入正式契约
- [x] 6.8 为 Android 二次连接补专门验证路径，确认旧会话清理、attach 重试和健康闸门能闭环工作
- [x] 6.9 将 Android 登录、刷新 token、退出登录从 `App -> remote API` 迁移为 `App -> local Host auth API`
- [x] 6.10 将 Android `AuthStore` 从运行时 session 事实源收窄为 UI/冷启动缓存，避免继续支配 Host 登录态
- [x] 6.11 将 `HostSessionSync` 标记为过渡兼容逻辑，并在 Host-owned auth flow 稳定后移出 steady-state 主链路
- [x] 6.12 为 Android 补登录后 Host warmup/message pump/session 副作用验证，确保不再依赖 `404 -> Host 重启`
- [x] 6.13 将 Android `TerminalApi`、`VersionApi` 从 App 直连远端迁移为本地 Host 业务入口，进一步对齐 Windows UI -> Host 路径
- [ ] 6.14 区分 `LOCAL_NEL_PENDING` 与 `ROUTE_TABLE_PENDING`，补 local NEL 时序衔接、rerun 唤醒与字段级可观测性
- [ ] 6.15 将 Android 普通 logout 收敛为 Host auth success + 平台清理 best-effort，并移除 logout 主链中的 `stopCore`

## 7. Windows Alignment

- [ ] 7.1 盘点 Windows 当前连接成功口径、运行时保护和诊断路径，与共享契约逐项对齐
- [ ] 7.2 校验 Windows 数据面接管后是否具备与 Android 对等的健康校验和失败回滚
- [ ] 7.3 补齐 Windows 对共享错误码、保护态和可观测字段的接入
- [ ] 7.4 对齐 Windows 本地 Host/UI 展示的连接状态，确保与共享状态机一一对应
- [ ] 7.5 审查 Windows 数据面接管、出口探活、失败保护和网络恢复动作，确认与 Android 对等
- [ ] 7.6 统一 Windows 运行时诊断事实源，避免本地服务路径与诊断路径分叉
- [ ] 7.7 梳理 Windows 二次连接、快速重连和旧配置复用逻辑与共享 stale-session 契约的关系
- [ ] 7.8 为 Windows 补共享保护态下的日志、runtime 和 UI 可观测字段，确保问题定位不依赖人工猜测
- [ ] 7.9 复核 Windows 现有 `UI -> Host /api/login|/api/token/refresh|/api/logout` 路径是否完整满足 Host-owned auth/session 契约

## 8. Shared Automated Tests

- [ ] 8.1 为 Host/Core 共享状态机补单元测试，覆盖连接、断开、二次连接、残留会话清理
- [ ] 8.2 为共享健康闸门补单元测试，覆盖探活成功、探活失败、误判保护、恢复重试
- [ ] 8.3 为共享诊断路径选择补单元测试，防止真实链路与诊断链路再次分叉
- [ ] 8.4 为共享保护态与回滚判定补单元测试，覆盖路由接管后黑洞场景
- [ ] 8.5 为共享错误码和失败原因映射补单元测试，防止平台层消费同一状态时出现歧义
- [ ] 8.6 为共享 reconnect/stale-session 规则补单元测试，覆盖断开后重连、快速重连、attach 重试
- [ ] 8.7 为共享状态到 UI/runtime/log 展示映射补测试，确保外部呈现不再漂移
- [ ] 8.8 为 Host-owned auth/session 生命周期补共享测试，覆盖 login、refresh、logout、session change 回调和持久化

## 9. Platform Tests

- [ ] 9.1 为 Android 补平台测试，覆盖 `VpnService` 建立、attach、revoke、健康失败回滚
- [ ] 9.2 为 Windows 补平台测试，覆盖路由接管、数据面 attach、失败回滚和恢复
- [ ] 9.3 建立统一端到端联调清单，确保 Android/Windows 验证同一批关键场景
- [ ] 9.4 为 Android 和 Windows 统一首连、断开、二次连接、出口失效、恢复成功等核心场景验收标准
- [ ] 9.5 为平台测试补共享日志采集要求，保证 Android 和 Windows 的失败样本都可回溯到 Host/Core 共享层
- [ ] 9.6 建立“共享契约通过后平台适配必须验证”的发布前检查项，防止只跑单平台测试
- [ ] 9.7 为 Android 登录后连接、Token 刷新后连接、退出后清理、冷启动恢复等场景补平台验证，确认 Host 是唯一运行时 session 事实源

## 10. Delivery and Follow-up

- [ ] 10.1 输出共享层实施顺序，先收敛契约和测试，再推动平台实现修改
- [ ] 10.2 为 Android 和 Windows 各自补后续实现任务拆分，避免共享层完成后平台层无人承接
- [ ] 10.3 将本 change 与现有 Android change 建立依赖关系，防止两个 change 在状态语义上漂移
- [ ] 10.4 基于本 change 新增 Android 平台实现清单，按连接链路、诊断、保护、测试四组继续拆分
- [ ] 10.5 基于本 change 新增 Windows 平台实现清单，按连接链路、诊断、保护、测试四组继续拆分
- [ ] 10.6 明确共享层完成后的验收门槛，要求至少共享单元测试通过、Android 平台测试通过、Windows 平台测试通过后才允许宣告对齐完成
