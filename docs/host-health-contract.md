# Host Health Contract

## Scope

This document records the current Windows `UgreenConnectHost` health payload contract used by `UgreenConnectUI` bootstrap and intended for future Android/Linux/HarmonyOS callers.

## Endpoint

- Method: `GET`
- Path: `/health`
- Auth: optional bearer token when `-host-api-secret` is configured
- Purpose: answer both "host API is alive" and "does this host belong to the expected runtime directory"

## Response Shape

Successful responses return HTTP `200` with this JSON envelope:

```json
{
  "code": 0,
  "data": {
    "status": "ok",
    "instanceId": "windows-host-20260529174135-25232",
    "coreInstanceId": "windows-host-20260529174135-25232-core-1780047697157724800",
    "platform": "windows",
    "role": "host",
    "hostState": "RUNNING",
    "coreState": "CONNECTED",
    "loginState": true,
    "lastError": "",
    "updatedAt": "2026-05-29T17:41:55.2799256+08:00",
    "corePid": 24080,
    "hostPid": 25232,
    "homeDir": "D:\\workspace\\mihomo\\src\\output\\release\\windows\\config",
    "configPath": "D:\\workspace\\mihomo\\src\\output\\release\\windows\\config\\config.yaml",
    "runtimeDir": "D:\\workspace\\mihomo\\src\\output\\release\\windows\\config",
    "logRoot": "D:\\workspace\\mihomo\\src\\output\\release\\windows\\log",
    "hostLogFile": "D:\\workspace\\mihomo\\src\\output\\release\\windows\\log\\host\\host-windows-host-20260529174135-25232.log",
    "coreLogFile": "D:\\workspace\\mihomo\\src\\output\\release\\windows\\log\\core\\core-windows-host-20260529174135-25232-core-1780047697157724800.log",
    "controller": "127.0.0.1:19090",
    "controllerAddr": "127.0.0.1:19090",
    "controllerType": "tcp"
  }
}
```

## Canonical Fields

- `status`: health marker, currently always `ok` for a successful response
- `instanceId`: host runtime instance identity
- `coreInstanceId`: current core instance identity
- `hostState`: supervisor state such as `RUNNING`, `RECOVERING`, `DEGRADED`
- `coreState`: connect/runtime state exposed by host control flow
- `runtimeDir`, `homeDir`, `configPath`, `logRoot`: filesystem identity used by UI/bootstrap ownership checks
- `controllerAddr`, `controllerType`: local control endpoint identity
- `hostPid`, `corePid`: current process ids when available
- `lastError`: last known runtime error from host connection state

## Ownership Check

`UgreenConnectUI` treats `/health` as a match only when all of these fields equal the expected launch context:

- `runtimeDir`
- `homeDir`
- `configPath`
- `logRoot`
- `controllerAddr`

If `/health` is reachable but the identity does not match, UI treats the response as a stale or foreign instance and starts the current runtime instead of reusing it.

## Compatibility Notes

- `/runtime/status` remains available for richer diagnostics, but bootstrap should prefer `/health`.
- `controller` is kept as a compatibility alias of `controllerAddr`.
- Callers should ignore unknown fields to allow forward-compatible additions.
