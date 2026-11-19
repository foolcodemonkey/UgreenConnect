## 1. Contract

- [x] 1.1 Define broker auth, protocol session identity and business device identity as separate concepts.
- [x] 1.2 Define dynamic ClientID as `<registeredSerial>_jsEc_js`.
- [x] 1.3 Define one MQTT connection carrying both jsEc and jsExit roles.
- [x] 1.4 Supersede the old keep-client-on-account-switch decision.

## 2. Gateway Runtime

- [x] 2.1 Add one `BuildMQTTIdentity` implementation for ClientID and device topics.
- [x] 2.2 Delay Paho client construction until runtime identity is available.
- [x] 2.3 Serialize Start/Stop/SetIdentity/ResetSessionState.
- [x] 2.4 Reuse the client for repeated identical identities.
- [x] 2.5 Disconnect/recreate the client when identity changes.
- [x] 2.6 Clear session-bound subscriptions/cache during identity rotation.
- [x] 2.7 Reject stale callbacks using active-client and generation checks.
- [x] 2.8 Expose protocolClientID and sessionGeneration in health diagnostics.

## 3. Host Orchestration

- [x] 3.1 Remove the `unknown-local-sn` identity fallback.
- [x] 3.2 Sync identity during login control-plane warmup after registered serial is available.
- [x] 3.3 Sync identity before broker health checks and before the connection cache fast path.
- [x] 3.4 Preserve non-fatal background failure and manual-connect retry behavior.
- [x] 3.5 Propagate delayed connect, connection-lost, reconnect, stop and reset health events to Host.
- [x] 3.6 Update runtime `mqttReady` asynchronously without changing Host connection/data-plane state.

## 4. Packaging

- [x] 4.1 Remove clientId/deviceId from Windows generated MQTT config.
- [x] 4.2 Sanitize reused active/prod/test MQTT configs during incremental packaging.
- [x] 4.3 Make the MQTT test tool require a runtime device serial.

## 5. Verification

- [x] 5.1 Unit test identity format and empty identity rejection.
- [x] 5.2 Unit test delayed construction, same-ID reuse and identity rotation.
- [x] 5.3 Unit test session-state clearing and reset disconnect behavior.
- [x] 5.4 Unit test legacy config compatibility and removal of configured identity fields.
- [x] 5.5 Run mqttgateway tests with the Go race detector.
- [x] 5.6 Run complete UgreenConnectHost test suite.
- [x] 5.7 Run Windows release build (`UgreenConnectHost.exe` SHA-256 `2321D184CB04D8B9C1D787D1DDFF061ECE7EE7936BB6E9434A0E50ABBEB3804A`).
- [ ] 5.8 Install and verify runtime health shows `<actual-SN>_jsEc_js` with no fixed identity.
- [ ] 5.9 Run account switch, Wi-Fi switch and 15-minute broker stability tests.
- [ ] 5.10 If EOF remains, correlate exact timestamps with broker/LB logs or an elevated packet capture.
- [x] 5.11 Unit test MQTT lifecycle health transitions and persisted `host-runtime.json` updates.
- [x] 5.12 Verify MQTT gateway lifecycle tests with the Go race detector after adding the observer.
