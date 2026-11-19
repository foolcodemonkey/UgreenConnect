## ADDED Requirements

### Requirement: Windows Host consumes LICENSE_ACCELERATION bandwidth data

Windows Host MUST parse each `LICENSE_ACCELERATION` message into a typed bandwidth snapshot instead of acknowledging and discarding the body.

- It MUST support the existing message envelope extraction path.
- It MUST record message UUID, source, account scope, received time, validity, content hash and license generation.
- It MUST retain the service's raw top-level and per-export bandwidth values for diagnostics.
- It MUST NOT log the complete license payload or credentials.

#### Scenario: Valid inline license is accepted

- **GIVEN** the active account receives a `LICENSE_ACCELERATION` body containing top-level `bandwidth=10` and exports US=5 and HK=0/shared
- **WHEN** Host processes the message
- **THEN** Host MUST persist a typed snapshot for the active account
- **AND** the snapshot MUST identify the source message and content hash
- **AND** the message body MUST not be discarded after validation

#### Scenario: Malformed license preserves last-good state

- **GIVEN** Host has an unexpired valid license snapshot
- **WHEN** a newer `LICENSE_ACCELERATION` message contains an invalid, negative, ambiguous or overflowing bandwidth value
- **THEN** Host MUST reject the new snapshot with a field-level reason
- **AND** it MUST retain the unexpired last-good snapshot
- **AND** it MUST NOT disconnect or reload Core

### Requirement: Shared and explicit exits follow the confirmed independent-limit rule

Host MUST resolve an effective limit for each active acceleration exit using exactly this rule:

```text
explicit export bandwidth > 0 -> use that export bandwidth
shared, missing, or zero export bandwidth -> use the top-level shared default bandwidth
```

The top-level value MUST NOT be implemented as an aggregate parent bucket, residual pool or subtraction budget.

#### Scenario: Explicit and shared exits are resolved independently

- **GIVEN** top-level bandwidth is 10 Mbps
- **AND** US is explicitly 5 Mbps
- **AND** HK and JP are shared
- **AND** SG is explicitly 3 Mbps
- **WHEN** Host resolves the effective policy
- **THEN** US MUST resolve to 5 Mbps with source `explicit`
- **AND** HK MUST resolve to 10 Mbps with source `shared-default`
- **AND** JP MUST resolve to 10 Mbps with source `shared-default`
- **AND** SG MUST resolve to 3 Mbps with source `explicit`

#### Scenario: Explicit usage does not reduce a shared exit

- **GIVEN** US resolves to 5 Mbps and HK resolves to the shared default 10 Mbps
- **WHEN** US is concurrently using its full 5 Mbps
- **THEN** the client policy for HK MUST remain 10 Mbps
- **AND** Host MUST NOT calculate a 5 Mbps remainder for HK

### Requirement: Policy resolution supports any number of active exits

Host MUST resolve exits by normalized identity rather than hard-coded country branches. Exit codes MUST be trimmed and canonicalized consistently with ACC group and `ExitTarget` code matching.

#### Scenario: A new export code requires no limiter code change

- **GIVEN** an ACC configuration activates US, HK, JP and SG
- **AND** the license contains matching export records or a valid shared default
- **WHEN** Host renders the effective policy
- **THEN** all four exits MUST appear exactly once
- **AND** no HK/US-only branch MUST be required

#### Scenario: Duplicate export codes conflict

- **GIVEN** one license message contains two canonical `US` records with different bandwidth values
- **WHEN** Host validates the snapshot
- **THEN** it MUST reject the complete new snapshot
- **AND** it MUST NOT select one record by array order

### Requirement: Host normalizes bandwidth to unambiguous integer bps

Host MUST convert valid server Mbps values using `1 Mbps = 1,000,000 bit/s` and MUST publish positive integer `limit-bps` values to Core.

- Core-facing policy MUST NOT use `0` to mean shared or unlimited.
- Negative, non-finite, fractional-without-contract and overflowing values MUST be rejected.
- `limitSource` MUST be `explicit` or `shared-default`.

#### Scenario: Mbps values are converted at the Host boundary

- **GIVEN** the server supplies an explicit export value of 5 Mbps and a shared default of 10 Mbps
- **WHEN** Host normalizes the policy
- **THEN** the explicit limit MUST be `5000000` bps
- **AND** the shared default MUST be `10000000` bps
- **AND** Core MUST not need to know the original Mbps representation

#### Scenario: No effective positive value exists

- **GIVEN** an active exit has no positive explicit value
- **AND** the top-level shared default is missing or zero
- **WHEN** Host resolves the policy
- **THEN** that exit MUST be marked `missing-effective-limit`
- **AND** it MUST NOT be rendered as unlimited

### Requirement: License bandwidth state is account-scoped and persisted in runtime-cache

Host MUST persist the normalized snapshot in the existing `runtime-cache.json`; it MUST NOT create another runtime JSON file for bandwidth policy.

- A cached snapshot MUST only be restored for the same authenticated account/session scope.
- Logout and account replacement MUST clear or invalidate the old account snapshot.
- An identical message hash MUST be idempotent and MUST NOT advance generation.
- A validated content change MUST atomically replace the snapshot and advance generation.

#### Scenario: Same-account startup uses an unexpired cache

- **GIVEN** `runtime-cache.json` contains an unexpired snapshot for the authenticated account
- **WHEN** Host starts a new connection before a duplicate license push arrives
- **THEN** Host MAY render the cached effective policy
- **AND** it MUST expose that the policy source is runtime-cache

#### Scenario: Account changes

- **GIVEN** runtime-cache contains a license snapshot for account A
- **WHEN** account B logs in or replaces the session
- **THEN** Host MUST NOT apply account A's limits to account B
- **AND** the stale snapshot MUST be cleared or invalidated

### Requirement: License validity is enforced without coupling it to connection state

An unexpired last-good snapshot MAY remain active while a newer message or Core PATCH fails. Once no valid snapshot remains, affected accelerated exits MUST fail closed rather than become unlimited.

- License fetch, parse, persistence and PATCH states MUST be independent from UI CONNECTED state.
- Expiry MUST NOT tear down TUN, NC, BFD, Core or DIRECT traffic.
- A later valid policy MUST recover through hot update.

#### Scenario: Background refresh fails while last-good remains valid

- **GIVEN** the client is CONNECTED with an unexpired applied policy
- **WHEN** the next license refresh or Core PATCH fails
- **THEN** the connection MUST remain CONNECTED
- **AND** the last-good policy MUST remain active
- **AND** Host MUST report `DEGRADED_LAST_GOOD`

#### Scenario: Last-good policy expires

- **GIVEN** an accelerated exit has no unexpired effective policy
- **WHEN** new GLX business traffic targets that exit
- **THEN** that exit MUST reject new business enqueue with reason `bandwidth-policy-not-ready` or equivalent
- **AND** TUN, NC, control traffic and DIRECT MUST remain active

### Requirement: Host delivers a complete versioned effective policy to Core

Initial `ugreenconnect-dataplane` schema v2 MUST carry a complete bandwidth policy containing generation, content hash, byte-accounting mode and one effective record per required exit. Connected changes MUST use the authenticated local controller and a replace-all generation-guarded PATCH.

#### Scenario: Initial schema v2 contains every required exit

- **GIVEN** ACC declares required exits US and HK and Host has a valid license snapshot
- **WHEN** Host renders the initial Core configuration
- **THEN** `bandwidth-policy.exits` MUST contain exactly US and HK
- **AND** each record MUST identify code, SN, route40, positive `limit-bps`, source and bandwidth generation

#### Scenario: Connected policy changes

- **GIVEN** Core has applied bandwidth generation 7
- **WHEN** Host receives a valid replacement resolved as generation 8
- **THEN** Host MUST PATCH a complete generation 8 snapshot through the authenticated local controller
- **AND** it MUST NOT perform Core reload, TUN rebuild, NC reconnect or UI state transition

#### Scenario: Stale policy PATCH is rejected

- **GIVEN** Core has already applied generation 8
- **WHEN** Host sends different content with generation 7 or 8
- **THEN** Core MUST reject it as stale or conflicting
- **AND** Host MUST reconcile from Core runtime state rather than force a reload

### Requirement: Tunnel bandwidth metadata does not become a shared client limiter

`links.payload.Tunnels[].BandwidthLimit` MUST NOT be connected as a parent/root limiter above all logical exits. Host MAY use it for transport diagnostics and contract validation only unless a future reviewed server contract explicitly changes this rule.

#### Scenario: Tunnel metadata is lower than one effective exit

- **GIVEN** tunnel metadata reports 10 Mbps
- **AND** an effective license policy independently resolves one exit above that value
- **WHEN** Host validates the policy
- **THEN** Host MUST expose a contract mismatch warning
- **AND** it MUST NOT silently rewrite all exit policies into a 10 Mbps shared root bucket

### Requirement: Runtime diagnostics explain every effective result

Host runtime diagnostics MUST expose the license state and the derivation of every active exit without exposing sensitive payloads.

#### Scenario: Operator inspects resolved policy

- **GIVEN** a valid policy has been rendered or patched
- **WHEN** runtime diagnostics are read
- **THEN** they MUST show message identity/hash/generation, validity and applied Core generation
- **AND** each exit MUST show raw value, effective bps, source and render reason
- **AND** a missing, stale, expired or PATCH-failed state MUST have an explicit reason

