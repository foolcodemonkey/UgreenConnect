## ADDED Requirements

### Requirement: Session-ready warmup obtains current registered identity

When a valid login session becomes available, Host MUST obtain or reuse the current account's registered serial and derive the local/cloud SN identity used by MQTT gateway.

#### Scenario: Login prewarm obtains registered identity

- **GIVEN** the user has a valid login session
- **AND** the user has not clicked connect
- **WHEN** session-ready warmup starts
- **THEN** Host MUST obtain or reuse the current account's registered serial
- **AND** Host MUST derive the local/cloud SN identity used by MQTT gateway

### Requirement: Background warmup may sync MQTT identity

When Host has a valid session and registered serial during background warmup, Host MUST be allowed to call MQTT gateway identity sync without requiring a manual connect action.

#### Scenario: Login prewarm locks MQTT identity before connect

- **GIVEN** the user has a valid login session
- **AND** Host has obtained the registered serial
- **AND** the user has not clicked connect
- **WHEN** background warmup syncs MQTT gateway identity
- **THEN** gateway MUST report a locked active device identity for the current session

### Requirement: MQTT gateway locks identity before device query

Before Host queries remote acceleration devices, MQTT gateway MUST have a locked active device identity derived from the current session's registered serial.

#### Scenario: Query devices waits for locked identity

- **GIVEN** MQTT gateway has no locked active device identity
- **WHEN** Host attempts to query remote acceleration devices
- **THEN** the query MUST NOT be treated as route-ready input
- **AND** the pending reason MUST remain observable

### Requirement: Background warmup does not start data-plane connection

Background identity sync, query devices, and route prefetch MUST NOT enable TUN, apply active core config, or transition Host into a connected data-plane state.

#### Scenario: Background route prewarm remains control-only

- **GIVEN** background warmup syncs identity and queries devices
- **WHEN** route prefetch succeeds or fails
- **THEN** Host MUST NOT enable TUN
- **AND** Host MUST NOT apply active data-plane core config
- **AND** Host MUST NOT transition to a connected data-plane state

### Requirement: Export SN collection uses VNetIP authority

When `EDGE_VNET_IP.exportEdge` is available, Host MUST use it as the source of truth for acceleration出口 SN catalog and target SN collection.

#### Scenario: VNetIP exportEdge supplies target SNs

- **GIVEN** `EDGE_VNET_IP.exportEdge` contains HK and US出口 SNs
- **WHEN** Host collects background route prefetch targets
- **THEN** Host MUST use those vnetip export SNs as the target SN catalog

### Requirement: Primary remote出口 NEL is prefetched after identity lock

After MQTT identity is locked and vnetip export SNs are available, Host MUST prefetch SN -> NEL for the selected出口 SN when present; otherwise Host MUST prefetch the default出口 SN.

#### Scenario: Login prewarm resolves default出口 NEL

- **GIVEN** a valid session has locked MQTT identity
- **AND** vnetip catalog contains a default出口 SN
- **AND** QueryDevices can return a NEL for that SN
- **WHEN** background warmup runs route prefetch
- **THEN** Host MUST cache the resolved NEL and route label for the default出口
- **AND** `/api/host/acc/devices` SHOULD expose route-ready status for that device

### Requirement: Route-ready state is distinct from catalog visibility

Host APIs and UI-facing data MUST distinguish:

- catalog-visible devices from `EDGE_VNET_IP.exportEdge`
- route-ready devices with resolved NEL and route label
- pending or failed devices without usable route data

#### Scenario: Login prewarm discovers catalog but route is pending

- **GIVEN** `EDGE_VNET_IP.exportEdge` contains HK and US出口 SNs
- **AND** MQTT identity sync or QueryDevices has not completed
- **WHEN** `/api/host/acc/devices` is requested
- **THEN** Host MAY return HK and US as catalog-visible devices
- **AND** Host MUST NOT mark those devices route-ready without resolved NEL/route label

### Requirement: Background prewarm failures are non-fatal and observable

If background MQTT identity sync, QueryDevices, or SN -> NEL prefetch fails, Host MUST keep the login session and catalog cache intact, and MUST expose the failure via logs, sidecar diagnostics, API fields, or equivalent observability.

#### Scenario: Manual connect still recovers after background failure

- **GIVEN** background prewarm failed to resolve remote出口 NEL
- **WHEN** the user clicks connect later
- **THEN** the manual connect path MUST retry identity sync/device query/SN->NEL as needed
- **AND** the earlier background failure MUST NOT permanently block connection

#### Scenario: Account changes while prewarm is in flight

- **GIVEN** background identity sync or route prefetch is in flight for account A
- **WHEN** the user logs out or replaces the session with account B
- **THEN** account A results MUST NOT update current MQTT identity, runtime cache, selected route, or device route state
