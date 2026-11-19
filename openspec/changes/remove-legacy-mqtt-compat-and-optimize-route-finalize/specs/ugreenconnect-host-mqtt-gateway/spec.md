## REMOVED Requirements

### Requirement: Host may provide a legacy in-package MQTT compat gateway

The Host previously contained `hostMQTTCompat` in the `main` package. This legacy gateway is no longer supported.

#### Scenario: Legacy compat symbols are absent

- **WHEN** the Host package is searched for `newHostMQTTCompat` or `hostMQTTCompat`
- **THEN** no production or test references remain

## MODIFIED Requirements

### Requirement: Host embedded MQTT gateway behavior is provided by internal mqttgateway

When embedded MQTT gateway is enabled, Host MUST use `internal/mqttgateway.Service` through `newEmbeddedMqttGateway()`.

#### Scenario: Embedded mode starts supported implementation

- **GIVEN** embedded MQTT gateway is enabled
- **WHEN** Host initializes MQTT gateway
- **THEN** Host creates `newEmbeddedMqttGateway()`
- **AND** it delegates to `internal/mqttgateway.Service`
- **AND** it does not instantiate legacy compat gateway

### Requirement: Local and remote acceleration MQTT roles remain split

The supported MQTT gateway MUST keep local EC reporting and remote exit querying on separate roles.

#### Scenario: Local NEL report uses local EC role

- **GIVEN** Host has resolved local NEL for current device
- **WHEN** Host registers local NEL
- **THEN** MQTT publish topic uses `jsEc:js/request`
- **AND** payload topic is `jsEc`

#### Scenario: Remote acceleration exit query uses exit role

- **GIVEN** Host needs NEL for remote acceleration exit SN
- **WHEN** Host queries devices
- **THEN** MQTT publish topic uses `jsExit:js/request`
- **AND** payload topic is `jsExit`

#### Scenario: Remote response does not corrupt local canonical store

- **GIVEN** Host has canonical local device state
- **WHEN** remote exit response arrives
- **THEN** remote data is merged for route resolution
- **AND** local canonical store is not incorrectly replaced or cleared

### Requirement: no_export_sn_from_acc MUST trigger active route recovery

`no_export_sn_from_acc` represents missing control-plane route metadata, not a terminal failure.

#### Scenario: ACC config arrives while route finalize is waiting

- **GIVEN** route finalize is waiting because export SN is unavailable
- **WHEN** ACC config arrives and contains usable export SN metadata
- **THEN** Host MUST wake route finalize immediately
- **AND** Host MUST NOT wait only for the fallback timer

#### Scenario: Local NEL arrives while route finalize is waiting

- **GIVEN** route finalize is waiting because local NEL is not ready
- **WHEN** local NEL is registered or loaded from cache
- **THEN** Host MUST wake route finalize immediately
- **AND** Host MUST retry route finalization without waiting for coarse backoff

#### Scenario: No wake arrives

- **GIVEN** route finalize is waiting
- **WHEN** neither ACC config nor local NEL arrives
- **THEN** fallback timer MAY retry
- **AND** the timer MUST remain a watchdog, not the primary success path

#### Scenario: Disconnect or reconnect invalidates old finalize

- **GIVEN** route finalize is running under connection generation N
- **WHEN** disconnect or reconnect advances to generation N+1
- **THEN** the old finalize worker MUST NOT publish current route or connection state

### Requirement: Android UI and runtime ownership MUST remain unchanged

This change MUST NOT alter Android UI or VpnService runtime ownership.

#### Scenario: MQTT cleanup is implemented

- **WHEN** legacy compat is removed and event-driven route finalize is verified
- **THEN** Android login/connect/disconnect/logout visible behavior remains unchanged
- **AND** VpnService continues to own TUN fd lifecycle
- **AND** Windows build output shape remains unchanged
