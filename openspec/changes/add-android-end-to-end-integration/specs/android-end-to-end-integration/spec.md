## ADDED Requirements

### Requirement: Android connect flow MUST separate control-plane readiness from dataplane readiness

Android connection behavior MUST distinguish control-plane success from full dataplane success.

#### Scenario: Connect completes before TUN is attached
- **WHEN** Android App has not yet provided a valid TUN fd
- **THEN** the system MUST be able to enter a control-plane-ready state without claiming full dataplane connectivity

#### Scenario: Runtime exposes control-only state
- **WHEN** control-plane dependencies such as ACC, NEL, links, and runtime config are ready, but TUN attach has not happened
- **THEN** runtime state MUST expose a distinguishable status equivalent to `CONNECTED_CONTROL` or `ANDROID_TUN_WAIT_ATTACH`

### Requirement: Android App MUST be the producer of TUN fd

The Android host application MUST own `VpnService` lifecycle and MUST be the producer of the TUN file descriptor.

#### Scenario: App creates VPN tunnel
- **WHEN** Android VPN permission is granted and `VpnService.Builder.establish()` succeeds
- **THEN** the Android host application MUST obtain the TUN fd and pass it to `UgreenConnectHost` through the agreed attach transport

#### Scenario: Host does not create Android VPN tunnel
- **WHEN** Android dataplane is being prepared
- **THEN** `UgreenConnectHost` MUST NOT be treated as the owner that creates `VpnService` or system VPN routes directly

### Requirement: Host MUST expose a stable Android TUN attach contract

`UgreenConnectHost` MUST expose a stable contract for Android TUN attach lifecycle management.

#### Scenario: Attach is requested with valid prerequisites
- **WHEN** a valid TUN fd exists and the minimum control-plane prerequisites are satisfied
- **THEN** `/api/host/tun/attach` MUST attempt to transition the system into Android dataplane mode

#### Scenario: Attach is requested before control-plane is ready
- **WHEN** a TUN fd exists but required ACC, NEL, links, or dataplane prerequisites are still unavailable
- **THEN** the attach result MUST explicitly indicate either `stub` fallback or a rejected attach reason

#### Scenario: Status is queried
- **WHEN** `/api/host/tun/status` is requested
- **THEN** the response MUST expose whether fd exists, whether attach succeeded, whether the system is in `stub`, and the latest failure reason if attach is not ready

### Requirement: Android dataplane inputs MUST come from one logical spec version

Android Builder inputs and Core dataplane inputs MUST be derived from the same logical data model revision.

#### Scenario: Builder and Core consume dataplane config
- **WHEN** Android App prepares `VpnService.Builder` and Host prepares Core Android dataplane config
- **THEN** both sides MUST consume the same `DataplaneSpec` generation identified by shared `version` and `hash`

#### Scenario: Static Android constants drift from runtime config
- **WHEN** Android-side static defaults diverge from Host/Core-rendered dataplane parameters
- **THEN** the implementation MUST treat that as a spec violation and converge on the unified `DataplaneSpec`

### Requirement: Android inherited-fd mode MUST define explicit dataplane semantics

Android inherited-fd mode MUST have a standardized dataplane behavior contract.

#### Scenario: Core starts with inherited fd
- **WHEN** Android dataplane is started with an inherited TUN fd
- **THEN** Core MUST consume that fd as the TUN ingress source and run the Android dataplane using the Android-specific rendering branch

#### Scenario: Android route ownership
- **WHEN** Android inherited-fd mode is active
- **THEN** Android system route ownership MUST remain with `VpnService`, while Core only consumes TUN traffic and applies DNS, rules, forwarding, and writeback semantics

### Requirement: Android end-to-end rollout MUST be validated by real dataplane traffic

Android support MUST NOT be considered complete based only on logs or control-plane connectivity.

#### Scenario: End-to-end validation
- **WHEN** Android attach is declared successful
- **THEN** validation MUST include TUN ingress, DNS handling, raw-ip forwarding, and return traffic writeback for real business traffic

#### Scenario: Stub fallback exists
- **WHEN** the system enters `stub` fallback during Android attach
- **THEN** runtime and validation artifacts MUST make that state visible and MUST NOT report it as equivalent to full Android dataplane success
