# Windows ACC Embedded vnetIp Direct Prefetch

## 1. Background

- This change only targets the first-connect path on Windows.
- In the cold-start case, local ACC and route cache data may be empty.
- The desired behavior is:
  - `message pull` receives `ACC`
  - embedded `vnetIp` backfills the default group's `ExportList`
  - the default export `SN` becomes known immediately
  - Host directly calls `prefetchRouteForSN(defaultSN)`
  - the resolved route is written into `runtime-cache.json`

## 2. Problem Before This Change

- `applyEdgeAccUpdate()` already backfilled `ExportList` from embedded `vnetIp`.
- But after `primaryExportSNFromACC(req)` succeeded, it did not directly call `prefetchRouteForSN(primarySN)`.
- Instead, it launched an anonymous goroutine that:
  - called `triggerMQTTQueryDevices(ctx)`
  - called `resolveNELBySN(ctx, sn)`
  - discarded the result
- That path did not guarantee a direct `rememberLastGoodRoute()` write.
- As a result, the first connect could still wait until the later render path to produce the route cache entry.

## 3. Code Change

- File: `UgreenConnectHost/route_resolver.go`
- Function: `applyEdgeAccUpdate()`

### 3.1 Old behavior

- If `selectedSN` existed, call `prefetchRouteForSN(selectedSN)`.
- If primary `SN` existed, launch a custom goroutine with:
  - `triggerMQTTQueryDevices(ctx)`
  - `resolveNELBySN(ctx, sn)`

### 3.2 New behavior

- Keep the existing selected-device prefetch.
- After `primaryExportSNFromACC(req)` succeeds:
  - directly call `go r.prefetchRouteForSN(primarySN)`
- Skip the duplicate primary prefetch if `selectedSN == primarySN`.

## 4. Why This Matches The Intended First-Connect Path

- The first-connect decision is no longer based on historical selection priority.
- Once the embedded `vnetIp` inside the `ACC` payload is enough to derive the default `SN`, Host immediately enters the standard prefetch pipeline.
- `prefetchRouteForSN()` already does the full route persistence flow:
  - resolve NEL
  - convert NEL to route label
  - update route state
  - call `rememberLastGoodRoute()`
  - write `runtime-cache.json` routes

## 5. Expected Logs After This Change

- After `ACC update exportList backfilled from embedded-vnetip ...`, the host should soon print:

```text
ACC route prefetch start sn=...
ACC route prefetch success sn=... nel=... route40=...
runtime cache routes updated: count=...
```

- This should happen before the later render path needs to rescue the primary route.

## 6. Validation

- Added a focused test in `UgreenConnectHost/route_resolver_cache_test.go`.
- The test simulates:
  - `ACC` with embedded `vnetIp`
  - default group without prefilled `ExportList`
  - in-memory SN -> NEL cache already available
- Expected result:
  - `applyEdgeAccUpdate()` triggers direct primary `SN` prefetch
  - route for that `SN` is persisted into `runtime-cache.json`

## 7. Scope

- This change only improves the point where default `SN` becomes known from embedded `vnetIp`.
- It does not change:
  - overall deferred finalize architecture
  - message pump order
  - selected ACC behavior
  - full reconnect lifecycle
