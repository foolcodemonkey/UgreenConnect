# Baseline Audit Notes

## 1. Logout Trigger Chain

当前 Host 的账号退出/切换主链已经明确为：

1. `/api/logout`
2. `authGateway.clearSession()`
3. `handleAuthSessionChanged(false)`
4. `disconnectOrchestrate()`
5. `clearConnectionRuntimeCachesOnLogout()`

对下一账号登录的入口则是：

1. `handleAuthSessionChanged(true)`
2. `hydrateRuntimeCacheAfterLogin()`
3. `scheduleConnectionInputsWarmup("session-ready", ...)`

启动恢复场景中还有一条附加链路：

1. `newAuthGateway(...).loadSession()`
2. `startHostRuntime()`
3. `sanitizeRuntimeCacheForSessionRestore("startup-before-route-resolver")`
4. `newRouteResolver(...)`
5. `ensureRuntimeCacheForStartupSession(...)`

## 2. Runtime-Dir Inventory

### Session-Bound Files

这些文件承载账号相关运行态，logout 后必须删除，且不得作为下一账号 restore 输入：

- `auth-session.json`
- `runtime-cache.json`
- `selected-acc-device.json`
- `acc-route-cache.json`
- `edge-acc-config.json`
- `vnetip-mapping.json`
- `host-runtime.json`
- `host-connect-status.json`
- `core-config.generated.yaml`
- `core-config.last-good.yaml`
- `core-runtime-config.json`
- `dataplane-spec.json`
- `*.snapshot.json`
- `message-pull-*.json`
- `connect-*.json`
- `fetch-links-*.json`
- `mqtt-gateway-identity-sync.json`
- `route-table-deferred.json`
- `local-nel-resolve.json`
- `return-path-sync.json`

### Warmup-Oriented Runtime Cache Fields

这些字段允许在同一有效 session 的 startup/login restore 中继续存在：

- `runtimeCache.Links`
- `runtimeCache.LocalNEL`

### Route-Bound Runtime Cache Fields

这些字段在 startup/login restore 时必须 scrub，不能从旧 session 直接 replay：

- `runtimeCache.AccConfig`
- `runtimeCache.VNetIP`
- `runtimeCache.SelectedAcc`
- `runtimeCache.Routes`

### Diagnostics / Static

以下内容允许保留，不参与 session restore：

- `logs/`
- 安装级静态配置
- 二进制和静态资源

## 3. Covered vs. Uncovered Session State

### Covered by Logout Reset

- MQTT session identity / subscriptions via `ResetSessionState()`
- route resolver runtime state
- selected ACC residue
- persisted ACC route residue
- warmup timer / pending attempts / pending reason
- `connectionSnapshot`
- control-plane payload hot state
- runtime cache file
- account-scoped runtime artifacts
- active core config reset to idle

### Covered by Session-Restore Scrub

- startup/login restore no longer rehydrates route-bound runtime cache fields
- legacy route-resolver sidecars are removed before they can repopulate ACC state

### Remaining Standing Rule

后续新增任何 warmup/prefetch/session-bound cache 时，必须同时满足：

1. 接入 `resetControlPlaneHotStateOnLogout()` 或等价 logout reset 主链
2. 明确是否允许参与 startup/login restore
3. 如果允许 restore，加入 `sanitizeRuntimeCacheForSessionRestore()` 的 allowlist 审查
4. 补对应的 logout / account-switch regression test
