## Design

### Current State

Current runtime MQTT selection is:

```text
s.mqttGateway = newHTTPMqttGatewayClient(...)

if cfg.mqttGatewayEmbedded {
  s.mqttGateway = newEmbeddedMqttGateway(...)
}
```

`newEmbeddedMqttGateway()` delegates to:

```text
internal/mqttgateway.Service
```

The legacy `hostMQTTCompat` implementation still exists, but current runtime does not need it.

### Why Legacy Compat Must Go

`mqtt_compat.go` is not a thin adapter. It duplicates:

- MQTT client lifecycle
- local NEL registration
- query devices
- subscribe device
- return path update
- SN -> NEL cache
- route/topic normalization

The postmortem confirmed the dangerous semantic split:

```text
jsEc   = local EC / local NEL report
jsExit = remote acceleration exit query
```

The old compat implementation carries legacy single-route assumptions. Keeping it means future code can accidentally reconnect old semantics.

Deletion is safer than maintaining two MQTT stacks.

### Supported Role Model

The supported embedded gateway must keep:

```text
RegisterNEL(local NEL)
  -> publish to jsEc

Query remote exit SN
  -> publish/query through jsExit
```

Success evidence must be combined, not inferred from one point:

- broker ack
- type=8 return payload
- remote verification / device table confirmation
- actual Core data-plane traffic

### Event-Driven Route Finalize

The old model was time-driven:

```text
route pending
  -> sleep 3s
  -> retry
  -> sleep 6s
  -> retry
```

The target model is event-driven:

```text
route pending
  -> wait for ACC/NEL wake OR fallback timer
  -> ACC arrives
  -> wake route finalize immediately
  -> retry
```

Current project already has:

- `routeFinalizeWakeCh`
- `wakeRouteFinalize(reason)`
- `local-nel-ready`
- `acc-config-ready`

This change must verify and harden that behavior.

### Wake Channel Ownership

The wake channel must follow these rules:

- one buffered wake channel per active finalize round
- buffer size 1
- wake is non-blocking
- repeated wakes may be coalesced
- channel must not be closed
- finalize exit only clears the channel if it still owns the active channel
- connection generation checks remain authoritative

This avoids:

- send-on-closed panic
- old connection waking new connection
- wake callers blocking
- lost correctness when disconnect/reconnect happens

### Timer Is Fallback Only

Backoff remains only as a watchdog for missing events.

The system must not rely on timer sleep for normal ACC/NEL arrival.

### Android Runtime Boundary

This change is Host/MQTT/route-finalize scoped.

It must not change:

- VpnService TUN fd ownership
- JNI/native runtime contract
- Android UI business flow
- Windows process model
