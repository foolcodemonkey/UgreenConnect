## Context

MQTT 身份分为三层，不能继续混为一个配置字段：

| 层级 | 来源 | 用途 |
|---|---|---|
| Broker authentication | username/password | broker 登录认证 |
| MQTT protocol session | `<registeredSerial>_jsEc_js` | CONNECT ClientID、连接唯一性 |
| Business device ownership | registered serial | payload `id`、device topic、NEL/route ownership |

## Target Flow

```text
Host process starts
  -> load broker endpoint/credentials only
  -> embedded gateway Start
  -> WAITING_IDENTITY (no Paho client, no broker TCP)

valid auth session
  -> UgreenConnect register returns serial
  -> normalize runtime device SN
  -> BuildMQTTIdentity(SN, jsEc/js)
       clientID = SN_jsEc_js
       local topic = devices/SN_jsEc_js/message
       remote topic = devices/SN_jsExit_js/message
  -> create one Paho client
  -> physical-interface TCP/TLS bypass
  -> MQTT CONNECT
  -> subscribe jsEc + jsExit roles
  -> query remote-exit snapshot / prewarm route state
```

## Decisions

### 1. Runtime identity is the only MQTT session source

`Config` and `ConfigWire` do not expose `ClientID` or `DeviceID`. `BuildMQTTIdentity()` is the only place that builds the protocol ID and device-specific topic names.

### 2. Client construction is delayed

`New()` stores broker configuration and initializes in-memory state only. `Start()` starts background housekeeping and returns successfully while waiting for identity. `SetIdentity()` creates/connects Paho only when both conditions hold:

- service has started
- authenticated runtime device SN is non-empty

### 3. Lifecycle operations are serialized

Start, Stop, SetIdentity and ResetSessionState share one lifecycle lock. The active Paho pointer is protected separately so publish/query/health can take a stable snapshot without holding the lifecycle lock across normal network operations.

### 4. Identity rotation is destructive for session-bound state

When generated ClientID changes:

1. detach the old client so callbacks become stale immediately
2. increment session generation
3. clear old subscriptions, device maps, pending NEL, return-path and retry events
4. disconnect the old client
5. install the new active device identity
6. create/connect a new client

Old OnConnect, connection-lost and message callbacks must verify the active client/generation before mutating state.

### 5. Reconnect does not rotate identity

The same registered serial always produces the same ClientID. Physical network changes and broker reconnect therefore use Paho auto-reconnect on the same client. Core reload and Flow-L3 configuration changes do not rebuild MQTT.

### 6. Background failure remains control-plane degraded

Login prewarm may fail to connect MQTT without invalidating the login session or applying a partial data plane. Manual connect retries identity sync. Route readiness still requires a fresh remote-exit snapshot; broker TCP connected alone is insufficient.

### 7. MQTT health is event-driven and diagnostic-only

The embedded gateway emits a health snapshot when it enters `WAITING_IDENTITY`, prepares a client, receives Paho `OnConnect`, receives `ConnectionLost`, stops, or resets its session. Host callbacks only enqueue the newest snapshot; a Host worker updates `bootstrap.MQTTReady` and rewrites the runtime manifest outside the Paho callback.

This live update MUST NOT call the connection state machine, restart Core, rebuild TUN, alter `bootstrap.Ready`, or change `connectionState`. In particular, an MQTT EOF may set `mqttReady=false` while an already established data plane remains `CONNECTED`; Paho reconnect later restores `mqttReady=true`.

## Risks and Mitigations

- **Broker restrictions on ClientID length:** old project already used the same composite pattern; health exposes the exact generated ID for field verification。
- **Old callback race after account switch:** active client pointer and generation checks discard stale callbacks。
- **Old package config survives incremental packaging:** Windows packaging explicitly removes legacy identity keys.
- **EOF persists:** dynamic identity removes fixed-ID collision risk but does not replace broker/LB packet-level diagnosis。
- **Paho callback blocked by manifest I/O:** Host uses a buffered latest-wins handoff, so callbacks never write files directly。
- **Diagnostic event flaps the data plane:** the event consumer has a narrow write contract covering only `MQTTReady` and its update timestamp。
