# Change Summary

## Scope Completed in This Round

本轮实现完成了 `purge-session-bound-runtime-caches-on-logout` 中与以下两条主线直接相关的落地：

1. logout / account-switch 后的 session-bound runtime residue 清理
2. route resolver reload 遇到缺失来源时的 non-destructive guardrail

## Implemented

- 建立了基线审计文档，记录：
  - logout / login / startup-session-restore 主链
  - runtime-dir 文件分类
  - 已覆盖与未覆盖的 session-bound state

- logout 主链现在会：
  - 重置 active core config 到 idle profile
  - 调用 `mqttGateway.ResetSessionState(...)`
  - 清空 route resolver 内存态
  - 删除 route resolver legacy session files
  - 删除 runtime cache 与 account-scoped runtime artifacts

- startup/login session restore 现在会：
  - 在 route resolver 初始化前 scrub runtime cache 中的 route-bound restore fields
  - 只保留 warmup-oriented cache（如 `Links`、`LocalNEL`）
  - 清除 legacy route-resolver sidecar，避免其参与 hydrate / replay

- 代码中已经明确约束：
  - 新增 session-bound control-plane / warmup cache 必须接入 logout reset orchestration
  - 新增 restoreable cache 必须经过 session-restore allowlist 审查

- route resolver 的 `reloadRuntimeStateFromDisk()` 现在会：
  - 在 reload 前保留内存快照
  - 对 `accConfig`、`vnetConfig`、`lastGoodRoutes`、`selectedAcc` 应用缺失来源保护
  - 避免因为 sidecar 缺失把有效 `ACC/defaultSN/route` 状态降级成空

## Regression Coverage Added

- `TestReloadRuntimeStateFromDiskDoesNotDowngradeValidInMemoryACCStateWhenSourcesAreMissing`
- `TestHandleAuthSessionChangedAccountSwitchClearsPreviousAccountPendingResidue`
- `TestClearConnectionRuntimeCachesOnLogoutRemovesSessionBoundFiles`
- `TestHandleAuthSessionChangedOnLogoutDisconnectsAndPurgesArtifacts`
- `TestClearPersistedSessionFilesRemovesLegacyRouteResolverFiles`
- `TestHydrateRuntimeCacheAfterLoginSanitizesRouteRestoreFields`
- `TestEnsureRuntimeCacheForStartupSessionSanitizesExistingRuntimeCache`

## Validation

在 `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost` 下执行：

```powershell
go test ./...
```

结果通过。

## Remaining Work

- 继续审计是否还有其他 runtime reload 路径会把 `missing` 错当成 `authoritative empty`
