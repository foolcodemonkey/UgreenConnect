## 1. Baseline

- [x] 1.1 Confirm current runtime does not instantiate `newHostMQTTCompat()`.
- [x] 1.2 Confirm active embedded path is `newEmbeddedMqttGateway()` -> `internal/mqttgateway.Service`.
- [x] 1.3 Confirm `mqtt_compat.go` and `mqtt_compat_test.go` still exist in current repo.
- [x] 1.4 Confirm current route finalize wake implementation exists and identify all wake call sites.

## 2. Remove Legacy Compat

- [x] 2.1 Delete `UgreenConnectHost/mqtt_compat.go`.
- [x] 2.2 Delete `UgreenConnectHost/mqtt_compat_test.go`.
- [x] 2.3 Remove stale references to `newHostMQTTCompat`, `hostMQTTCompat`, and `hostMQTTCompat*`.
- [x] 2.4 Confirm OpenSpec docs referencing old compat are not treated as production references.

## 3. Preserve Supported MQTT Gateway

- [x] 3.1 Keep `MqttGateway` interface unchanged.
- [x] 3.2 Keep `mqtt_gateway_embedded.go` as the supported embedded adapter.
- [x] 3.3 Keep `mqtt_gateway_http_client.go` as HTTP fallback.
- [x] 3.4 Run/extend `internal/mqttgateway` tests for role behavior.

## 4. Lock MQTT Role Semantics

- [x] 4.1 Ensure local NEL report publishes through `jsEc`.
- [x] 4.2 Ensure remote exit device query publishes through `jsExit`.
- [x] 4.3 Ensure local self-write does not count as remote confirmation.
- [x] 4.4 Ensure remote exit response merges without corrupting canonical local store.
- [ ] 4.5 Ensure `EDGE_VNET_IP.exportEdge` can provide primary export SN when ACC groups are empty.

## 5. Harden Event-Driven Route Finalize

- [ ] 5.1 Verify `wakeRouteFinalize()` is non-blocking and uses buffered channel size 1.
- [ ] 5.2 Verify each finalize round owns its own wake channel.
- [ ] 5.3 Verify finalize exit only clears its own active channel.
- [ ] 5.4 Verify ACC config ready calls `wakeRouteFinalize("acc-config-ready")`.
- [ ] 5.5 Verify local NEL ready calls `wakeRouteFinalize("local-nel-ready")`.
- [ ] 5.6 Ensure timer/backoff remains fallback only.
- [ ] 5.7 Ensure connection generation invalidates stale finalize loops.

## 6. Tests

- [ ] 6.1 Add/keep test: ACC-ready wake wakes route finalize before fallback timer.
- [ ] 6.2 Add/keep test: local-NEL-ready wake wakes route finalize.
- [ ] 6.3 Add/keep test: repeated wake does not block and coalesces.
- [ ] 6.4 Add/keep test: stale connection generation cannot publish route state.
- [ ] 6.5 Add/keep test: timer fallback still retries if no wake arrives.
- [ ] 6.6 Add/keep test: removing compat does not reduce `internal/mqttgateway` role coverage.

## 7. Verification

- [x] 7.1 Run `rg "newHostMQTTCompat|hostMQTTCompat" UgreenConnectHost` and confirm no production/test references remain.
- [x] 7.2 Run `go test ./internal/mqttgateway` from `UgreenConnectHost`.
- [x] 7.3 Run `go test .` from `UgreenConnectHost`.
- [ ] 7.4 Run Android Kotlin compile: `.\gradlew.bat :app:compileDebugKotlin` from `android_ugreenconnect`.
- [ ] 7.5 Run Android debug build: `.\gradlew.bat :app:assembleDebug` from `android_ugreenconnect`.
- [ ] 7.6 Device smoke: first connect should consume ACC/NEL arrival via wake, not wait for coarse backoff.
