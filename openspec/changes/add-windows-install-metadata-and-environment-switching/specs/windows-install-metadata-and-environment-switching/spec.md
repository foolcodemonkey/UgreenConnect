### Summary

Windows UgreenConnect MUST expose a stable HKLM installation metadata contract, use that metadata for UI version display and installer upgrade/downgrade decisions, and use HKLM `SelectedEnvironment` as the Windows runtime environment selection source. The default installed environment MUST be test.

### Requirements

#### R1. Windows installer MUST write UgreenConnect-owned install metadata

The Windows installer MUST write a UgreenConnect-owned machine-level registry key containing the installed version and install metadata.

- The key MUST include the current install version from the installer version source.
- The key MUST include the install path.
- The key MUST include the selected environment.
- The key MUST be under `HKLM\Software\UgreenConnect`.
- The key MUST NOT contain account tokens, passwords, MQTT credentials, or Host API secrets.
- The installer MAY continue relying on Inno Setup for standard Windows uninstall display metadata.

#### R2. Installer MUST gate installation by registry version

Before installing or updating UgreenConnect, the installer MUST read `HKLM\Software\UgreenConnect\InstallVersion`.

- If the registry key or `InstallVersion` value does not exist, installation MUST be allowed.
- If the installer version is greater than the registry version, installation/update MUST be allowed.
- If the installer version is lower than the registry version, installation MUST be blocked as a downgrade.
- If the installer version equals the registry version, repair/reinstall MAY be allowed, but MUST NOT be treated as an upgrade.
- Version comparison MUST use numeric version segment comparison, not lexical string comparison.

#### R3. Upgrade MUST preserve explicit environment selection

When upgrading an existing installation:

- The installer MUST update the installed version metadata.
- The installer MUST NOT overwrite an existing `SelectedEnvironment` value unless an explicit install parameter requests it.
- If no environment value exists, the installer MUST default to `test`.

#### R4. Settings UI MUST display installed version from HKLM registry

The Windows Settings page MUST display the installed UgreenConnect version by reading `HKLM\Software\UgreenConnect\InstallVersion`.

- The Settings page MUST read the registry each time the page loads.
- Refreshing the version row MUST re-read the registry.
- If the registry key or version value is missing, the UI MUST show a clear failure or missing-metadata state.
- The UI MUST NOT use a remote `/api/version/{app}/{platform}` response as the current installed client version.

#### R5. Uninstall MUST remove UgreenConnect-owned install metadata

When uninstalling UgreenConnect:

- The uninstaller MUST stop and uninstall the Host service as today.
- The uninstaller MUST remove the UgreenConnect-owned install metadata key.
- The uninstaller MUST NOT rely on runtime cache cleanup to remove registry metadata.

#### R6. Windows runtime MUST define production and test profiles

Windows runtime configuration MUST define at least two environment profiles:

- `production`
- `test`

Each profile MUST define:

- business API base URL
- ctrl API base URL
- MQTT gateway config path or file name

The runtime MUST reject switching to a profile with missing URLs or missing MQTT gateway config.

The default test profile MUST use:

- business API base URL: `http://app.v4.oceanbluecloud.com`
- ctrl API base URL: `http://ctrl.v4.oceanbluecloud.com`
- local Host API: `http://127.0.0.1:19090`
- local MQTT Gateway HTTP: `http://127.0.0.1:18092`
- MQTT broker: `tls://112.74.102.10:8883`

#### R7. Windows service install arguments MUST allow Host startup to read the selected environment

Whenever the Windows Host service is installed or reinstalled:

- The service arguments MUST include `-environment-config`.
- The service arguments MUST NOT include `-environment`, because that would freeze the environment in SCM service parameters.
- On each Host process start, Host MUST read `HKLM\Software\UgreenConnect\SelectedEnvironment` and resolve the selected profile before connecting to business, ctrl, or MQTT services.
- Changing `SelectedEnvironment` takes effect after the Windows Host service is restarted.

#### R8. UI bootstrap fallback MUST allow registry-selected environment resolution

If the UI starts or repairs Host outside the normal installer path:

- Service repair/reinstall MUST pass `-environment-config` and MUST NOT pass `-environment`.
- Detached Host fallback MUST pass `-environment-config` and MUST NOT pass `-environment`.
- The Host process MUST resolve the selected environment from HKLM at startup.

#### R9. Settings UI MUST NOT expose runtime environment switching

The Windows Settings page MUST NOT show a production/test runtime environment switch.

- Settings MAY continue showing the installed version from HKLM.
- Settings MUST NOT write `SelectedEnvironment`.
- Settings MUST NOT call a Host API to switch runtime environment.

#### R10. Host local API MUST NOT expose runtime environment switching

Host local API MUST NOT provide a user-facing runtime environment operation.

- There MUST NOT be a GET or POST environment endpoint for UI environment switching.
- There MUST NOT be an endpoint that writes `SelectedEnvironment`, updates SCM service arguments, or self-restarts Host to switch environments.

### Scenarios

#### Scenario: Fresh test install records version metadata

- **GIVEN** UgreenConnect is installed with default installer settings
- **WHEN** installation completes
- **THEN** `HKLM\Software\UgreenConnect` MUST contain the installed version
- **AND** `SelectedEnvironment` MUST be `test`
- **AND** the Host service MUST omit `-environment` from SCM service arguments
- **AND** when the Host service starts, Host MUST read `SelectedEnvironment=test` and use test endpoint arguments
- **AND** the test endpoint arguments MUST include `http://app.v4.oceanbluecloud.com`, `http://ctrl.v4.oceanbluecloud.com`, `http://127.0.0.1:18092`, and a test MQTT gateway config whose broker is `tls://112.74.102.10:8883`

#### Scenario: Installer allows install when registry version is missing

- **GIVEN** `HKLM\Software\UgreenConnect` does not exist
- **OR** `InstallVersion` is missing
- **WHEN** the user runs the UgreenConnect installer
- **THEN** installation MUST be allowed
- **AND** the installer MUST write `InstallVersion` after successful install

#### Scenario: Installer allows newer version update

- **GIVEN** `HKLM\Software\UgreenConnect\InstallVersion` is `1.0.0.9`
- **WHEN** the user runs installer version `1.0.0.10`
- **THEN** installation MUST be allowed
- **AND** `InstallVersion` MUST become `1.0.0.10`

#### Scenario: Installer blocks downgrade

- **GIVEN** `HKLM\Software\UgreenConnect\InstallVersion` is `1.0.0.10`
- **WHEN** the user runs installer version `1.0.0.9`
- **THEN** installation MUST be blocked
- **AND** installed files and registry metadata MUST remain unchanged

#### Scenario: Settings shows registry version

- **GIVEN** `HKLM\Software\UgreenConnect\InstallVersion` is `1.2.3.4`
- **WHEN** the user opens Settings
- **THEN** the version row MUST display `1.2.3.4`
- **AND** it MUST have read the value from HKLM registry

#### Scenario: Registry-selected environment takes effect after service restart

- **GIVEN** UgreenConnect is installed
- **AND** `HKLM\Software\UgreenConnect\SelectedEnvironment` is changed to `test`
- **WHEN** the Windows Host service is restarted
- **THEN** the new Host process MUST read `SelectedEnvironment=test`
- **AND** it MUST use test endpoint arguments
- **AND** no UI switch or Host POST switch endpoint is required

#### Scenario: Test profile is incomplete

- **GIVEN** the test profile is missing a URL or MQTT config file
- **WHEN** the user attempts to switch to test
- **THEN** the switch MUST be rejected before service update
- **AND** the UI MUST show a concrete configuration error
- **AND** the existing environment MUST remain active

#### Scenario: Upgrade preserves test selection

- **GIVEN** UgreenConnect is installed with `SelectedEnvironment=test`
- **WHEN** a newer installer upgrades the app
- **THEN** `InstallVersion` MUST update
- **AND** `SelectedEnvironment` MUST remain `test`
- **AND** the Host service MUST not silently move away from test

#### Scenario: UI repairs missing service

- **GIVEN** UgreenConnect is installed with `SelectedEnvironment=test`
- **AND** the Host service is missing
- **WHEN** the UI repairs or reinstalls the service
- **THEN** the recreated service MUST pass `-environment-config`
- **AND** the recreated service MUST NOT pass `-environment`
- **AND** the next Host process start MUST read test from HKLM

#### Scenario: Uninstall removes UgreenConnect registry metadata

- **GIVEN** UgreenConnect is installed
- **WHEN** the user uninstalls UgreenConnect
- **THEN** the Host service MUST be stopped and uninstalled
- **AND** the UgreenConnect-owned install metadata key MUST be removed
