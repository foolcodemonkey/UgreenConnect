## ADDED Requirements

### Requirement: Host/Core MUST expose one cross-platform connection contract

Android and Windows implementations MUST share one logical Host/Core runtime contract for connection state and failure semantics.

#### Scenario: Control plane is ready but dataplane is not yet healthy
- **WHEN** control-plane prerequisites are ready but dataplane attach or dataplane health validation is incomplete
- **THEN** the runtime MUST expose a state distinct from full connectivity and MUST NOT report that state as equivalent to fully connected

#### Scenario: Platform adapters present connection state
- **WHEN** Android or Windows surfaces connection status to UI, logs, or diagnostics
- **THEN** both platforms MUST preserve the shared Host/Core meaning of control-ready, attach-ready, dataplane-active, dataplane-healthy, degraded, and rollback

### Requirement: Full connectivity MUST require dataplane health validation

The system MUST NOT claim full connectivity based only on control-plane readiness, attach success, or route takeover.

#### Scenario: Attach succeeds but external reachability is not yet verified
- **WHEN** dataplane attach succeeds but the shared health gate has not yet confirmed real dataplane availability
- **THEN** the runtime MUST remain in a pre-healthy state and MUST NOT expose full connectivity

#### Scenario: Health validation fails after traffic takeover
- **WHEN** platform traffic has already been redirected into the shared dataplane and the health validation fails
- **THEN** the runtime MUST enter a degraded, stub, or rollback-related state instead of pretending connectivity succeeded

### Requirement: Diagnostics MUST use the same logical path as production connectivity

Diagnostics MUST use the same logical state source and route semantics as production connectivity.

#### Scenario: Local Host API is the source of runtime state
- **WHEN** the production connection flow relies on local Host/Core runtime APIs or files
- **THEN** diagnostics MUST read from the same local sources instead of issuing unrelated remote HTTP checks

#### Scenario: Diagnostic result is reported
- **WHEN** diagnostics report connectivity or failure information
- **THEN** the diagnostic output MUST distinguish control readiness, dataplane attach status, dataplane health status, and rollback/degraded status

### Requirement: Runtime protection MUST exist after traffic takeover

Once platform traffic is redirected to the shared dataplane, Host/Core MUST provide a protection mechanism for unhealthy dataplane conditions.

#### Scenario: Android VPN or Windows route takeover succeeds but dataplane becomes unhealthy
- **WHEN** the platform adapter has already redirected default or business traffic into the shared dataplane
- **THEN** Host/Core MUST expose a protection trigger and the platform adapter MUST execute the platform-appropriate rollback or degradation action

#### Scenario: Protection is triggered
- **WHEN** the runtime enters a protection-related state
- **THEN** the system MUST preserve a machine-readable failure reason that explains whether the problem came from attach failure, no available exit, no return traffic, health probe failure, or rollback failure

### Requirement: Shared automated tests MUST cover Host/Core semantics

Shared Host/Core semantics MUST be protected by automated tests rather than only manual platform debugging.

#### Scenario: Shared runtime state machine changes
- **WHEN** the Host/Core runtime state machine is modified
- **THEN** unit tests MUST cover connection, disconnect, reconnect, stale-session cleanup, and failure-state transitions

#### Scenario: Shared health gate or protection logic changes
- **WHEN** dataplane health validation or runtime protection logic is modified
- **THEN** unit tests MUST cover healthy attach, unhealthy attach, false-positive prevention, degraded fallback, and rollback trigger behavior

### Requirement: Host MUST own the runtime auth/session lifecycle

The runtime auth/session lifecycle MUST be owned by the local Host rather than by a platform app-side session copy.

#### Scenario: Platform login succeeds
- **WHEN** Android or Windows completes a runtime login flow
- **THEN** the local Host MUST become the source of truth for the active access token, refresh token, persisted auth session, and session-change side effects

#### Scenario: Session state changes
- **WHEN** login, refresh, logout, or session invalidation changes the runtime session
- **THEN** Host MUST update in-memory auth state, persist the canonical `auth-session.json`, and trigger the existing session-change callbacks that drive message pump, warmup, runtime cache, and stale-session cleanup behavior

#### Scenario: Platform wants to know whether runtime is logged in
- **WHEN** Android or Windows needs runtime login state for connect, diagnostics, or UI decisions
- **THEN** the platform MUST read Host-owned runtime state instead of inferring that state from an app-only cache

### Requirement: Android MUST use Host-owned auth flow in steady state

Android steady-state runtime auth MUST use local Host auth APIs instead of relying on a separate app-to-cloud login plus session sync bridge.

#### Scenario: Android performs login, token refresh, or logout
- **WHEN** Android executes login, refresh-token, or logout behavior for the runtime
- **THEN** it MUST prefer the local Host auth endpoints so that Host acquires and applies the session as part of the normal auth flow

#### Scenario: Android keeps temporary compatibility logic
- **WHEN** Android still carries temporary session-sync compatibility code during migration
- **THEN** that logic MUST be treated as transitional and MUST NOT remain the primary steady-state path for runtime auth ownership

#### Scenario: Android connect path starts after login
- **WHEN** Android starts a new connection after login or refresh
- **THEN** the runtime MUST already reflect the Host-owned session without requiring a `404 -> restart host -> reload session file` fallback path

### Requirement: Platform business entrypoints MUST converge on local Host APIs

Platform adapters MUST use local Host APIs as the primary entrypoint for business requests that influence runtime semantics, while keeping platform-owned shell actions in the platform layer.

#### Scenario: Platform needs login context or business metadata
- **WHEN** Android or Windows needs terminal code, version metadata, account data, heartbeat validation, or auth-related requests that affect runtime behavior
- **THEN** the platform MUST prefer local Host business APIs so that outbound routing, auth headers, session side effects, and logging all flow through the same Host-owned path

#### Scenario: Platform performs shell-specific integration
- **WHEN** Android or Windows performs platform-owned shell actions such as `VpnService` permission, TUN attach/detach, route takeover, window navigation, or process lifecycle control
- **THEN** those actions MAY remain in the platform adapter and do not need to be forced into Host-only implementation

#### Scenario: Android steady-state business flow is aligned with Windows
- **WHEN** Android resolves terminal code or version information as part of login, settings, startup, or runtime recovery
- **THEN** it MUST use the local Host entrypoint instead of directly calling the remote business API from the app process

### Requirement: Host MUST expose distinct local-NEL-pending semantics

Host runtime state MUST distinguish waiting on local NEL production from waiting on route-table finalize.

#### Scenario: Deferred route finalize starts before local NEL is ready
- **WHEN** Host has enough control-plane inputs to defer route finalize but the local NEL is still unresolved
- **THEN** Host MUST expose a distinct `LOCAL_NEL_PENDING` condition instead of collapsing that state into generic `ROUTE_TABLE_PENDING`

#### Scenario: Platform reads connection observability while local NEL is pending
- **WHEN** Android or Windows reads Host connect/runtime status during a pending connect
- **THEN** Host MUST provide machine-readable fields that indicate whether local NEL is ready, when it was last updated, and whether deferred finalize is still waiting on `local_nel` or `route_table`

#### Scenario: Local NEL becomes available after deferred finalize is already running
- **WHEN** asynchronous local NEL resolution succeeds after deferred route finalize has started
- **THEN** Host MUST trigger a rerun of deferred finalize without waiting only for the next passive backoff interval

### Requirement: Android logout MUST treat cleanup as best effort

Android steady-state logout MUST be auth-first and MUST NOT require deep platform cleanup to declare logout success.

#### Scenario: Host logout succeeds but platform cleanup is slow
- **WHEN** Android receives a successful response from the local Host logout API
- **THEN** the UI MUST immediately treat runtime logout as successful, stop heartbeat, and return to the login screen even if detach, VPN stop, or host disconnect cleanup is still running

#### Scenario: Android performs logout cleanup
- **WHEN** Android performs post-logout cleanup of dataplane, VPN, or Host connection state
- **THEN** those actions MUST run as background best-effort cleanup and any failure MUST surface as warning-level cleanup feedback instead of redefining logout itself as failed

#### Scenario: Android handles ordinary logout vs app shutdown
- **WHEN** Android executes an ordinary user logout rather than full app quit or explicit runtime reset
- **THEN** it MUST NOT require `stopCore()` as part of the ordinary logout success path

### Requirement: Platform tests MUST verify the shared contract, not redefine it

Android and Windows platform tests MUST verify their adapters against the shared Host/Core contract instead of inventing new success semantics.

#### Scenario: Android platform validation
- **WHEN** Android validates `VpnService`, TUN attach, or revoke behavior
- **THEN** the validation MUST confirm Android follows the shared control-ready, attach-ready, dataplane-healthy, and rollback semantics

#### Scenario: Windows platform validation
- **WHEN** Windows validates route takeover, local service connection, or dataplane recovery behavior
- **THEN** the validation MUST confirm Windows follows the same shared Host/Core runtime semantics as Android

#### Scenario: Platform auth/session validation
- **WHEN** Android or Windows validates login, refresh-token, logout, cold-start restore, or reconnect-after-login behavior
- **THEN** the validation MUST confirm that Host remains the only runtime session source of truth and that platform caches do not redefine runtime login state
