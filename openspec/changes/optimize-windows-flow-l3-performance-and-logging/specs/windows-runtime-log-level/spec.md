## ADDED Requirements

### Requirement: Windows runtime uses one machine-level log level

Windows Host MUST read `HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect\LogLevel` from the 64-bit registry view at process startup.

- The value MUST be `REG_SZ`.
- Parsing MUST be case-insensitive.
- Canonical values MUST include `debug`, `info`, `warning`, `error`, and `silent`.
- `warn` MAY be accepted as an alias for `warning`.
- Host MUST treat the resolved value as immutable until the process restarts.

#### Scenario: Registry info is applied at startup

- **GIVEN** `HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect\LogLevel` is `INFO`
- **WHEN** Host starts
- **THEN** the effective canonical level MUST be `info`
- **AND** the value MUST remain unchanged until the Host process restarts

### Requirement: Missing or invalid values fall back to debug

If the registry key is missing, unreadable, empty, or invalid, Host MUST continue starting with effective level `debug` and MUST emit one diagnostic identifying the fallback and source. Host MUST NOT create a replacement registry value.

#### Scenario: Developer fallback remains debug

- **GIVEN** Host starts without a readable registry value
- **WHEN** logging is initialized
- **THEN** the effective level MUST be debug
- **AND** startup MUST continue
- **AND** one fallback diagnostic MUST be emitted

### Requirement: One effective level controls all Windows runtime logs

The effective level MUST control Host structured logs, embedded MQTT gateway logs, generated Core YAML `log-level`, and bootstrap, idle, reload, and final business Core configurations. Host and Core MUST NOT report different effective levels for the same Host process generation.

#### Scenario: Host and Core levels remain consistent

- **GIVEN** the effective registry level is `warning`
- **WHEN** Host renders bootstrap and business Core configurations
- **THEN** Host and embedded MQTT MUST filter below warning
- **AND** every generated Core YAML MUST contain `log-level: warning`

### Requirement: Release installer defaults a fresh install to info

The Windows Release installer MUST define `DefaultLogLevel=info` and write it when `LogLevel` does not exist.

- Upgrade or repair MUST NOT overwrite an existing `LogLevel`.
- A diagnostic installer MAY explicitly define `DefaultLogLevel=debug`.
- Release packaging MUST pass the intended default explicitly.

#### Scenario: Fresh Release install defaults to info

- **GIVEN** `HKEY_LOCAL_MACHINE\SOFTWARE\UgreenConnect\LogLevel` does not exist
- **WHEN** a Release installer completes and Host starts
- **THEN** the registry value MUST be `info`
- **AND** Host logs MUST use info
- **AND** generated Core YAML MUST contain `log-level: info`

#### Scenario: Upgrade preserves diagnostic debug

- **GIVEN** an existing installation has `LogLevel=debug`
- **WHEN** a newer Release installer upgrades or repairs UgreenConnect
- **THEN** `LogLevel` MUST remain debug
- **AND** the next Host process MUST generate Core YAML with `log-level: debug`

### Requirement: Windows retires the legacy logging JSON

Windows Host MUST NOT create or read `ugreenconnect-logging.json` after this change.

- The Release package MUST NOT include that file.
- Host MAY delete a legacy auto-generated file after resolving the registry profile.
- Cleanup failure MUST NOT block startup.
- Non-Windows platforms MUST retain their existing logging profile behavior.

#### Scenario: Existing logging JSON is migrated away

- **GIVEN** a Windows installation contains a legacy auto-generated `ugreenconnect-logging.json`
- **WHEN** Host starts with a valid registry profile
- **THEN** Host MUST use the registry value
- **AND** it MUST NOT read or recreate the JSON file
- **AND** cleanup failure MUST only produce a warning

### Requirement: Disabled log levels avoid expensive work

When a log level is disabled, the runtime MUST avoid unnecessary formatting, payload serialization, hexdump generation, and diagnostic snapshot construction on hot paths. WARN, ERROR, FATAL and state transitions MUST remain available at the appropriate effective level.

#### Scenario: Info suppresses debug hot-path work

- **GIVEN** effective level is info
- **WHEN** Flow-L3 carries business traffic
- **THEN** per-packet debug logs and control-frame dumps MUST NOT be formatted or written
- **AND** recovery transitions and warnings MUST still be recorded

### Requirement: Log-level mutation remains outside Host API and UI

Host MUST NOT expose an API that writes `LogLevel`, and the Windows UI MUST NOT add a log-level switch in this change. An external administrator changes the registry and restarts the Host service.

#### Scenario: External registry change requires restart

- **GIVEN** Host is running with effective level info
- **WHEN** an administrator changes the registry value to debug without restarting Host
- **THEN** the current process MUST remain at info
- **AND** the next Host process after service restart MUST use debug
- **AND** no Host write API or UI switch is required
