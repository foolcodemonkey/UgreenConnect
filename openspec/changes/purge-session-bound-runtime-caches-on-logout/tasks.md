## 1. Baseline Audit

- [x] 1.1 盘点 logout 触发链：`/api/logout -> clearSession -> handleAuthSessionChanged(false)`
- [x] 1.2 输出 runtime-dir 文件清单，并标记为 session-bound / diagnostics / static
- [x] 1.3 记录当前点击连接预热、route prefetch、MQTT session reset 已覆盖和未覆盖的缓存

## 2. Session-Bound Cleanup Contract

- [x] 2.1 建立统一的 session-bound cache inventory
- [x] 2.2 明确所有账号会话级内存态必须接入 logout reset orchestration
- [x] 2.3 明确所有账号会话级落盘文件必须在 logout 后删除或写空
- [x] 2.4 明确 route/runtime reload 遇到缺失来源时只能视为 unknown，禁止 destructive downgrade 已有效的 ACC/defaultSN 状态

## 3. Runtime Artifact Purge Guardrails

- [x] 3.1 确认 `auth-session.json`、`runtime-cache.json` 在 logout 后被删除
- [x] 3.2 确认兼容残留文件 `selected-acc-device.json`、`acc-route-cache.json`、`edge-acc-config.json`、`vnetip-mapping.json` 的清理策略
- [x] 3.3 删除 `host-runtime.json`、`host-connect-status.json`、`core-config.generated.yaml`、`core-config.last-good.yaml`、`core-runtime-config.json`
- [x] 3.4 删除 snapshot / message-pull / connect / fetch-links / identity-sync 等账号相关 sidecar 文件
- [x] 3.5 将 `configPath` 对应活动配置重置为 idle profile，确保不保留旧账号活动配置

## 4. Warmup / Prefetch Isolation

- [x] 4.1 确认 warmup timer、pending attempts、pending reason、connectionSnapshot 在 logout 后全部失效
- [x] 4.2 确认 route prefetch、selected ACC、MQTT pending session state 在 logout 后不可 replay
- [x] 4.3 明确后续新增预热缓存必须接入 logout reset 编排

## 5. Restore / Hydration Rules

- [x] 5.1 限定 `hydrateRuntimeCacheAfterLogin()` 只可恢复当前有效 session 的允许对象
- [x] 5.2 禁止已删除的账号相关 sidecar 文件参与登录后的 hydrate / replay
- [x] 5.3 确认退出账号后登录其他账号时不会复用旧 links / local NEL / ACC route / MQTT identity
- [x] 5.4 审计 route resolver / legacy sidecar merge 路径，确保 `edge-acc-config.json`、`vnetip-mapping.json` 缺失不会把有效 catalog/defaultSN 覆盖成空

## 6. Session Replacement and Async Generation Isolation

- [x] 6.1 把 `true -> true` 的账号替换明确定义为 session rollover，而不是仅视为 `hasSession=true`
- [x] 6.2 调整 auth/session change contract，能够区分 same-session refresh 与 cross-account / cross-token replacement
- [x] 6.3 确认 `true -> true` replacement 会复用完整 logout-equivalent reset orchestration
- [x] 6.4 为 message pull 增加 session generation / stale-result guard，旧 session 返回结果不得写入当前状态
- [x] 6.5 为 MQTT NEL verification / retry publish 增加可取消或 generation-bound 的 session 隔离
- [ ] 6.6 审计 warmup rerun、route prefetch、deferred apply 等异步 worker，确保 session replacement 后旧 worker 不得继续 apply
- [x] 6.7 补回归测试覆盖“不显式 logout，直接从账号 A 登录切到账号 B”不得再复现 `no_export_sn_from_acc`

## 6A. Active Recovery for Current-Session Route Pending

- [x] 6A.1 明确 `no_export_sn_from_acc` 不是普通 lightweight retry，而是控制面元数据缺件恢复信号
- [x] 6A.2 在 warmup 获取 `/ctrl/v1/edgeNode/acceleration` payload 后，主动消费其中的 `ACC/vnetip`
- [x] 6A.3 当 payload 已提供 primary/selected export SN 时，立即触发 route prefetch / NEL resolve
- [x] 6A.4 补回归测试覆盖“payload 已含 ACC/vnetip 时，不得继续卡在 `no_export_sn_from_acc`”

## 7. Validation

- [x] 7.1 补测试覆盖 logout 后 session-bound 内存态清空
- [x] 7.2 补测试覆盖 logout 后 session-bound 文件删除
- [x] 7.3 补测试覆盖 generated core config、runtime metadata、snapshot sidecar 在 logout 后被删除
- [x] 7.4 做双账号回归：账号 A 登录并触发预热 -> logout -> 账号 B 登录，不得继续走 A 的缓存
- [x] 7.5 补测试覆盖“已有有效 ACC state + 缺失兼容 sidecar 文件”时 route resolver 不发生 destructive downgrade
- [x] 7.6 做双账号污染回归：账号 A 先触发 `no_export_sn_from_acc` 或连接失败，再 logout / 登录账号 B，账号 B 连接不得继承 A 的 pending route 状态
- [x] 7.7 补测试覆盖 `true -> true` account replacement 场景
- [x] 7.8 补测试覆盖旧 session 的 message pull / MQTT verification 结果在新 session 中被丢弃
- [x] 7.9 补测试覆盖当前账号点击连接时，control payload 已带 `ACC/vnetip` 的主动恢复路径
