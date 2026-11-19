## ADDED Requirements

### Requirement: MQTT protocol identity is derived from authenticated runtime device identity

The MQTT gateway MUST derive its protocol ClientID from the current authenticated UgreenConnect registered device serial and the canonical local acceleration route. It MUST NOT load a protocol ClientID or subscribable device identity from MQTT configuration.

#### Scenario: Runtime identity creates the protocol session

- **GIVEN** Host has obtained registered serial `SN1`
- **WHEN** Host synchronizes MQTT identity
- **THEN** gateway MUST use `SN1_jsEc_js` as MQTT protocol ClientID
- **AND** gateway MUST subscribe to `devices/SN1_jsEc_js/message`
- **AND** gateway MUST subscribe to `devices/SN1_jsExit_js/message`

#### Scenario: No authenticated identity is available

- **GIVEN** Host has not obtained a registered serial
- **WHEN** embedded MQTT gateway starts
- **THEN** it MUST NOT create or connect a Paho client
- **AND** it MUST remain available for a later identity sync

### Requirement: MQTT configuration contains transport configuration only

MQTT configuration MUST contain broker endpoints, credentials, TLS and timing settings only. Legacy `clientId` and `deviceId` fields MUST be ignored during upgrade and MUST be removed from newly packaged Windows configuration.

#### Scenario: Upgrade reads a legacy config

- **GIVEN** an installed MQTT JSON still contains fixed clientId/deviceId fields
- **WHEN** the new Host loads that JSON
- **THEN** loading MUST succeed
- **AND** neither legacy value may become the active protocol or business device identity

### Requirement: Same identity reuses one MQTT client

Repeated identity sync for the same registered serial MUST reuse the current MQTT client and protocol ClientID. Broker reconnect, physical network change and Core reload MUST NOT rotate MQTT identity.

#### Scenario: Wi-Fi changes while account remains the same

- **GIVEN** active runtime identity is `SN1_jsEc_js`
- **WHEN** the physical network changes and Paho reconnects
- **THEN** the reconnect MUST continue using `SN1_jsEc_js`
- **AND** gateway MUST NOT create an HK/US-specific second MQTT client

### Requirement: Identity changes create a clean MQTT generation

When the authenticated device serial changes or the session is reset, gateway MUST detach and stop the old Paho client, invalidate old callbacks, clear session-bound state, and create a new client only after a new identity is supplied.

#### Scenario: Account changes from SN1 to SN2

- **GIVEN** gateway is connected as `SN1_jsEc_js`
- **WHEN** Host replaces the authenticated account with registered serial `SN2`
- **THEN** the SN1 client MUST be disconnected
- **AND** SN1 subscriptions, device map, pending NEL, return path and retry events MUST be cleared
- **AND** the next client MUST connect as `SN2_jsEc_js`
- **AND** callbacks from the SN1 client MUST NOT mutate SN2 state

### Requirement: Runtime MQTT identity is observable

Gateway health and logs MUST expose the active protocol ClientID and session generation without exposing broker passwords or authentication secrets.

#### Scenario: Operator verifies the installed runtime

- **GIVEN** gateway has connected for registered serial `SN1`
- **WHEN** health is queried
- **THEN** `protocolClientID` MUST equal `SN1_jsEc_js`
- **AND** `sessionGeneration` MUST be non-zero

### Requirement: Host MQTT readiness follows the live broker lifecycle

The embedded gateway MUST notify Host when broker connectivity changes after delayed runtime identity synchronization. Host MUST persist the newest broker connectivity as `mqttReady` without coupling that diagnostic value to Core, TUN, or the active connection state.

#### Scenario: Delayed identity establishes MQTT after bootstrap

- **GIVEN** Host bootstrap completed while gateway was waiting for a registered serial
- **AND** runtime diagnostics currently show `mqttReady=false`
- **WHEN** identity synchronization creates a Paho client and `OnConnect` succeeds
- **THEN** Host MUST persist `mqttReady=true` without requiring a Core restart or another bootstrap refresh

#### Scenario: Broker connection is lost and automatically restored

- **GIVEN** the data plane is `CONNECTED` and diagnostics show `mqttReady=true`
- **WHEN** Paho reports connection lost
- **THEN** Host MUST persist `mqttReady=false`
- **AND** Host MUST leave the data plane `CONNECTED`
- **WHEN** Paho reconnects the same runtime identity
- **THEN** Host MUST persist `mqttReady=true`

#### Scenario: MQTT session is reset

- **WHEN** the active MQTT session is stopped or reset
- **THEN** Host MUST persist `mqttReady=false`
- **AND** stale callbacks from the old session MUST NOT restore readiness
