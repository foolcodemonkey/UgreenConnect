## ADDED Requirements

### Requirement: Host async workers MUST be invalidated by connection lifecycle changes

Host MUST prevent stale connection or dataplane async workers from writing current runtime state after disconnect, reconnect, logout, or runtime shutdown.

#### Scenario: User disconnects while deferred route finalize is sleeping
- **WHEN** a deferred route finalize worker is waiting on backoff
- **AND** the user disconnects before the worker wakes
- **THEN** the worker MUST be invalidated
- **AND** it MUST NOT write `ROUTE_TABLE_SYNCING`, `ROUTE_TABLE_PENDING`, `CONNECTED_CONTROL`, `APPLYING_CORE_CONFIG`, or `DATA_PLANE_CONNECTING` after disconnect completes

#### Scenario: User reconnects while stale worker from previous connection still exists
- **WHEN** a new connect attempt starts
- **AND** an async worker from the previous connection is still running
- **THEN** the previous worker MUST be treated as stale
- **AND** only workers belonging to the current connection generation may modify current connection state

#### Scenario: Runtime session changes while dataplane worker is running
- **WHEN** logout, session replacement, or runtime shutdown happens
- **AND** dataplane apply or route finalize work is still running
- **THEN** that worker MUST be invalidated before it can publish status or mutate dataplane state

### Requirement: Session generation MUST NOT be the only guard for connection workers

Host MUST distinguish auth/session lifetime from connection/dataplane lifetime.

#### Scenario: User disconnects without logging out
- **WHEN** the active auth session remains unchanged
- **AND** the user clicks disconnect
- **THEN** Host MUST still invalidate connection/dataplane async work
- **AND** stale worker rejection MUST NOT rely only on `sessionGeneration`

#### Scenario: User performs fast disconnect and reconnect
- **WHEN** disconnect and reconnect happen under the same auth session
- **THEN** Host MUST use a connection or dataplane generation to determine which worker owns state writes

### Requirement: Android first-phase fix MUST preserve UI and business flow

The immediate Android fix MUST NOT change visible UI style, page structure, or user-facing login/connect/disconnect/logout behavior.

#### Scenario: Host async lifecycle is fixed
- **WHEN** implementation adds generation/cancel guards
- **THEN** Android UI MUST continue to call the same visible login, connect, disconnect, logout, and exit flows
- **AND** no UI style or layout change is allowed as part of this fix

#### Scenario: Android manager consumes backend state
- **WHEN** Android UI reads connection state
- **THEN** it MUST continue to consume manager/snapshot-level state rather than Host-specific implementation types

### Requirement: Windows compatibility MUST be preserved

The first-phase generation/cancel fix MUST preserve Windows runtime architecture and build outputs.

#### Scenario: Windows is built after Host async guard changes
- **WHEN** shared Host code adds connection/dataplane generation checks
- **THEN** Windows MUST continue to build with its existing exe/service model
- **AND** Windows MUST NOT be required to merge Host/Core into a single service process for this fix

#### Scenario: Windows disconnect/reconnect behavior uses shared Host code
- **WHEN** Windows executes disconnect or reconnect flows
- **THEN** generation guards MAY prevent stale worker state pollution
- **AND** they MUST NOT introduce Android-only assumptions about `VpnService`, TUN fd ownership, or JNI runtime

### Requirement: Android target architecture SHOULD make VpnService the runtime owner

The long-term Android architecture SHOULD make `UgreenConnectVpnService` the owner of Android runtime lifecycle.

#### Scenario: Android runtime starts in the target architecture
- **WHEN** UI requests connect
- **THEN** AndroidConnectionManager SHOULD delegate to VpnService-owned runtime
- **AND** VpnService SHOULD create the TUN fd, start runtime, attach dataplane, and publish a single runtime snapshot

#### Scenario: Android runtime stops in the target architecture
- **WHEN** UI requests disconnect or the VPN is revoked
- **THEN** VpnService SHOULD close TUN fd, cancel runtime work, detach dataplane, and publish a stable disconnected or revoked snapshot

#### Scenario: Native runtime backend is introduced
- **WHEN** Android adopts JNI/native runtime
- **THEN** Host/Core SHOULD be compiled into one Android runtime shared library loaded by the VpnService runtime
- **AND** UI MUST NOT directly load or own Host/Core native runtime

#### Scenario: JNI surface is introduced
- **WHEN** NativeRuntimeBackend is implemented
- **THEN** JNI calls MUST sit behind the VpnService-owned runtime layer
- **AND** AndroidConnectionManager MUST NOT directly call JNI methods
- **AND** capability registration for `protect(fd)` and owner uid lookup MUST be explicit at the native backend boundary

### Requirement: Cross-platform source strategy MUST remain shared

Android and Windows SHOULD continue sharing Host/Core business logic while allowing platform-specific runtime packaging.

#### Scenario: Android uses native runtime packaging
- **WHEN** Android compiles Host/Core into an `.so`
- **THEN** Windows MAY continue compiling Host/Core into exe/service artifacts from the same shared source tree
- **AND** platform differences MUST be expressed through build targets, runtime backend adapters, and platform capability registration

#### Scenario: Android build reaches native runtime target
- **WHEN** the Android target architecture is implemented
- **THEN** Android SHOULD produce a single `libugreenconnect_runtime.so`
- **AND** the existing two-process `libugreenconnect_host.so` / `libugreenconnect_core.so` packaging SHOULD be treated as a transition model
- **AND** Windows MUST NOT be required to merge Host/Core into a single exe or service process

#### Scenario: Runtime capability is platform-specific
- **WHEN** Android needs `protect` or owner uid lookup
- **THEN** those capabilities MUST be represented at the Android runtime boundary
- **AND** the representation MUST NOT force Windows to adopt Android-specific APIs

### Requirement: Android capability socket servers MUST survive ordinary disconnect/reconnect

Android `protect(fd)` and owner uid capability socket servers MUST be treated as VpnService/app-process capabilities, not as per-connection resources.

#### Scenario: User disconnects while capability servers are running
- **WHEN** a native/process Android runtime session has started `protect` and owner uid capability servers
- **AND** the user clicks disconnect
- **THEN** ordinary disconnect MUST detach the dataplane and close the current TUN fd
- **AND** ordinary disconnect MUST NOT stop and immediately rebind the capability socket servers

#### Scenario: User reconnects after disconnect
- **WHEN** capability socket servers are already running
- **AND** the user clicks connect again
- **THEN** capability server start MUST be idempotent
- **AND** reconnect MUST reuse the existing capability endpoints
- **AND** logs MUST NOT contain `Address already in use` for `@ugreenconnect_vpn_protect` or `@ugreenconnect_vpn_owner_uid`

#### Scenario: VPN service is revoked or destroyed
- **WHEN** Android revokes the VPN or destroys the VpnService process owner
- **THEN** capability socket servers MUST be released as part of service/process cleanup
- **AND** this cleanup MUST NOT be required for normal disconnect/reconnect correctness

### Requirement: Validation MUST cover stale-worker reconnect regression

The fix MUST be validated by automated tests and Android device regression.

#### Scenario: Unit tests cover stale route finalize
- **WHEN** a route finalize worker is created under generation N
- **AND** disconnect advances to generation N+1
- **THEN** the worker from generation N MUST be unable to write pending or connected states

#### Scenario: Android device validates disconnect then reconnect
- **WHEN** the debug APK is installed on a device
- **AND** user completes connect, disconnect, reconnect, and app exit
- **THEN** logs and runtime snapshots MUST show no stale `ROUTE_TABLE_SYNCING` write after disconnect
- **AND** no orphan Host/Core `linker64` process may remain after app exit

#### Scenario: Android device validates capability server reconnect
- **WHEN** the debug APK uses VpnService-owned native/process runtime
- **AND** user completes connect, disconnect, and reconnect
- **THEN** the TUN fd MUST be recreated per connection
- **AND** capability socket servers MUST remain stable across ordinary disconnect/reconnect
- **AND** reconnect MUST NOT fail with `Address already in use`
