## 1. Spec Validation

- [ ] 1.1 Confirm this change is scoped to background control-plane readiness, not data-plane connect.
- [ ] 1.2 Confirm `EDGE_VNET_IP.exportEdge` remains the source of truth for export SN catalog.
- [ ] 1.3 Confirm whether first implementation should prefetch default/selected SN only or all exportEdge SNs.

## 2. Background Identity Sync

- [ ] 2.1 Define where `session-ready` warmup should call MQTT identity sync.
- [ ] 2.2 Ensure identity sync requires a valid current auth session and registered serial.
- [ ] 2.3 Ensure identity sync results are generation-bound and cannot apply after logout/account replacement.
- [ ] 2.4 Expose success/failure via sidecar/logs such as `mqtt-gateway-identity-sync.json`.

## 3. Device Query and Remote NEL Prefetch

- [ ] 3.1 Define how background warmup triggers `QueryDevices` after identity lock.
- [ ] 3.2 Define how to collect target SNs from vnetip exportEdge.
- [ ] 3.3 Define how default/selected SN route prefetch writes route state/cache.
- [ ] 3.4 Preserve manual connect retry behavior if background prefetch fails.

## 4. UI and Diagnostics Contract

- [ ] 4.1 Define catalog-visible vs route-ready device semantics for `/api/host/acc/devices`.
- [ ] 4.2 Define how UI should display devices with no `routeStatus` or failed route prefetch.
- [ ] 4.3 Add diagnostic fields/logs for identity locked, query devices result, and SN -> NEL prefetch status.

## 5. Verification Plan

- [ ] 5.1 Add host warmup tests for session-ready identity sync without manual connect.
- [ ] 5.2 Add route resolver tests for vnetip exportEdge target SN collection and prefetch.
- [ ] 5.3 Add MQTT gateway tests confirming QueryDevices is allowed only after locked identity.
- [ ] 5.4 Add UI/API contract tests or snapshots for catalog-only vs route-ready devices.
- [ ] 5.5 Validate runtime logs show route-ready prewarm without clicking connect.
