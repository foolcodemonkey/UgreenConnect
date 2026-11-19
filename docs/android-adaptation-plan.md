# Android Host/Core Adaptation Plan

## Scope

This document describes how to adapt the current `mihomo` workspace at `D:\workspace\mihomo\src` to Android, using the Android-related logic in `D:\workspace\20260522\UgreenConnect\src` as reference, but aligned with the **current `mihomo` architecture**, where MQTT is already embedded into `UgreenConnectHost`.

This is not a generic Android VPN note. It is a concrete landing plan for the current codebase.

## Current Baseline

### Current `mihomo` architecture

- `UgreenConnectHost` is already the control-plane center.
- MQTT is no longer an external sidecar process in the main architecture.
- `UgreenConnectHost` already contains:
  - embedded MQTT gateway abstraction
  - HTTP MQTT gateway fallback abstraction
  - route resolver
  - deferred data-plane apply logic
  - `tunAllowed` gating
  - runtime snapshots and richer state management
- `UgreenConnectCore` already contains most Android-aware TUN capabilities:
  - `file-descriptor`
  - Android package / UID related TUN config
  - Android monitor and package lookup logic in `third_party/sing-tun`
  - Android-specific raw-ip normalization pieces

### What changes on Android

Android differs from Windows in one key way:

- On Windows, Host/Core can own virtual adapter creation and route control.
- On Android, `VpnService` belongs to the Android host app, not to Host/Core.

That means Android adaptation must switch from:

- **Windows model**
  - Host/Core create and control TUN

to:

- **Android model**
  - Android host app creates `VpnService`
  - Android host app obtains the TUN fd
  - Android host app passes the TUN fd to `UgreenConnectHost`
  - `UgreenConnectHost` passes that fd to `UgreenConnectCore`
  - `UgreenConnectCore` runs the TUN dataplane using `file-descriptor`

## Target Android Architecture

```mermaid
flowchart TD
    App[Android Host App] -->|VpnService establish + TUN fd| Host[UgreenConnectHost]
    Host -->|ExtraFiles fd=3 + Android YAML| Core[UgreenConnectCore]

    Host -->|Embedded MQTT gateway| MQTT[MQTT runtime in Host]
    Host -->|Business API / Ctrl API| CC[Cloud Control Plane]
    Host -->|Route resolve / NEL / ACC| Route[Route Resolver]

    Core -->|system stack + file-descriptor| TUN[Android VpnService TUN]
    TUN -->|packets| Core
    Core -->|GLX raw_ip| NC[NC Node]
    NC -->|return traffic| Core
    Core -->|inject writeback| TUN
```

## Key Design Decision

The Android landing plan must be based on the following rule:

- **Do not transplant the old three-process Android model mechanically.**

Because in current `mihomo`:

- MQTT is embedded into `UgreenConnectHost`
- the Host state machine is richer than the reference tree
- the reference Host cannot simply replace the current Host

Therefore the correct strategy is:

- reuse the current `mihomo` Host mainline
- graft Android runtime capabilities into Host
- reuse the current Core Android-capable TUN pieces
- keep MQTT embedded in Host

## Final Responsibility Split

### Android Host App

The Android app is outside this repo and already implemented. It is expected to do:

- request VPN permission
- create `VpnService`
- call `VpnService.Builder.establish()`
- obtain the TUN fd
- call `protect()` for sockets that must bypass VPN
- pass the TUN fd to Host
- call Host attach API

### UgreenConnectHost

On Android, Host becomes the single control-plane and orchestration hub:

- owns embedded MQTT runtime
- keeps Ctrl / ACC / Links / NEL state
- decides when dataplane is allowed
- receives TUN fd from Android app
- exposes `/api/host/tun/attach`
- renders Android-specific core config
- launches Core with inherited fd

### UgreenConnectCore

Core remains the dataplane engine:

- consumes inherited TUN fd
- runs `system` TUN stack
- handles DNS hijack
- handles rules
- handles raw-ip forwarding and writeback

## Why the Current Core Is Mostly Enough

The current `UgreenConnectCore` already has the main Android prerequisites:

- TUN config fields in `UgreenConnectCore/listener/config/tun.go`
  - `file-descriptor`
  - `include-android-user`
  - `include-package`
  - `exclude-package`
- Android listener branch in `UgreenConnectCore/listener/sing_tun/server_android.go`
- Android-related TUN runtime in:
  - `UgreenConnectCore/third_party/sing-tun/tun.go`
  - `UgreenConnectCore/third_party/sing-tun/tun_linux.go`
  - `UgreenConnectCore/third_party/sing-tun/tun_rules.go`
  - `UgreenConnectCore/third_party/sing-tun/monitor_android.go`
  - `UgreenConnectCore/third_party/sing-tun/packages_android.go`
- Android TUN packet orientation handling in `UgreenConnectCore/tunnel/rawip.go`

This means the main missing work is not "make Core understand Android". The main missing work is "make Host run the Android attach model correctly".

## What Is Missing Today

From the current `D:\workspace\mihomo\src` baseline, the missing Android adaptation pieces are mainly in `UgreenConnectHost`.

### Missing class A: Android runtime bootstrap in Host

Host still needs Android-specific runtime bootstrap logic:

- environment / bootstrap-file overrides
- Android-friendly child process environment
- `linker64` based ELF execution
- Android-specific HTTP/DNS client fallback

Reference implementation exists in:

- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\platform_overrides.go`
- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\child_env.go`
- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\exec_bin.go`
- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\http_outbound.go`

### Missing class B: Android TUN fd attach chain

Host still needs:

- `androidTunFD` / `androidTunHold` runtime state
- unix socket listener for receiving fd from Android app
- fd attach / detach / status APIs
- `ExtraFiles` mapping for Core child process

Reference implementation exists in:

- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\tun_fd_android.go`
- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\tun_fd_stub.go`

### Missing class C: Android two-phase connect model

Current Windows-style connect flow is not enough.

Android needs:

1. control-plane connected first
2. Core can stay idle or control-plane ready
3. data-plane starts only after `/tun/attach`

Reference pieces exist in:

- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\main.go`
- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\tun_fd_android.go`

### Missing class D: Android-specific core YAML rendering

Current `ctrl_plane.go` mainly renders desktop/Windows-style TUN config.

Android needs a different branch:

- `stack: system`
- `file-descriptor: 3`
- `auto-route: false`
- `auto-detect-interface: false`
- `strict-route: false`
- `inet4-address: 172.19.0.1/30`
- `inet6-address: []`
- `dns-hijack: any:53`
- `ipv6: false`

Reference exists in:

- `D:\workspace\20260522\UgreenConnect\src\UgreenConnectHost\ctrl_plane.go`

## The Correct Android Runtime Flow

## Phase 1: Host startup

Expected behavior:

- Android app starts Host
- Host loads Android bootstrap/env overrides
- Host initializes embedded MQTT gateway
- Host starts route resolver and control-plane dependencies
- Host starts Android TUN fd listener

What must be added into current Host:

- call `applyPlatformBinOverrides()` during config parse
- initialize Android fd listener during runtime boot
- ensure HTTP clients use Android-safe DNS path

## Phase 2: Connect control-plane only

Expected behavior:

- Host performs auth / Ctrl / Links / ACC / NEL work
- Host reaches a state like `CONNECTED_CONTROL`
- Host has enough information to render dataplane later
- Host does **not** assume TUN already exists

On Android, this should be considered the "pre-dataplane ready" state.

Important rule:

- `connect` should not force the Windows tun model onto Android.

## Phase 3: App establishes `VpnService`

Expected behavior:

- Android app creates VPN
- Android app receives `ParcelFileDescriptor`
- Android app extracts raw fd
- Android app sends fd to Host unix socket

Host side:

- receives fd via `SCM_RIGHTS`
- stores it
- returns success to the app

## Phase 4: `/api/host/tun/attach`

Expected behavior:

- Android app calls Host attach API
- Host checks whether:
  - TUN fd exists
  - control-plane links are available
  - local NEL is available or retryable
- Host builds Android dataplane YAML
- Host starts or reloads Core with inherited fd

This is the point where Android enters the real dataplane.

## Phase 5: Core dataplane

Expected behavior:

- Core reads TUN via `file-descriptor`
- uses `system` stack
- runs DNS hijack
- runs rules
- forwards raw-ip to GLX / NC
- writes return traffic back to TUN

## Required Host Changes in `mihomo`

This section lists the required changes by file and by intent.

## 1. `UgreenConnectHost/main.go`

This is the most important integration point.

### Must add

- Android runtime bootstrap hook:
  - call `applyPlatformBinOverrides(&cfg)` after parsing config
- Android fd listener startup:
  - call `startAndroidTunFdListener(s)` during runtime initialization
- Android API registration:
  - `/api/host/tun/attach`
  - `/api/host/tun/detach`
  - `/api/host/tun/status`
- supervisor fields:
  - `androidTunFD int`
  - `androidTunHold *os.File`

### Must modify

- `StartCore()`
  - use Android-safe process execution path
  - append inherited fd via `ExtraFiles`
  - call child env configuration for Core
- connect orchestration
  - add Android control-plane-first branch
  - do not immediately apply Windows tun yaml on Android
- disconnect path
  - clear Android TUN fd state
  - detach dataplane properly

### Must preserve

Do not regress these existing `mihomo` features:

- embedded MQTT gateway
- `tunAllowed`
- deferred route-table logic
- deferred dataplane apply
- runtime snapshot logic

## 2. `UgreenConnectHost/ctrl_plane.go`

### Must add

- a rendering branch for Android inherited fd mode
- a small render options struct or equivalent switch that carries:
  - `androidInheritedTunFD`

### Android rendering rules

- use `stack: system`
- use `file-descriptor: 3`
- disable `auto-route`
- disable `auto-detect-interface`
- disable `strict-route`
- set `inet4-address: 172.19.0.1/30`
- disable IPv6 initially
- use `dns-hijack: any:53`

### DNS rules

Android should avoid desktop-style DNS routing assumptions:

- prefer plain nameserver entries
- do not rely on desktop route behavior for DNS

## 3. `UgreenConnectHost/route_resolver.go`

The current file should remain on the `mihomo` mainline.

### Keep

- `MqttGateway`-based route resolution
- embedded MQTT interactions

### Only adjust if necessary

- HTTP client usage should be Android-safe
- timeouts may need Android tuning

### Do not do

- do not replace this file wholesale with the reference version
- the current version is already aligned with embedded MQTT architecture

## 4. New/ported Android-specific Host files

These should be brought in as supporting modules, not as architecture replacements:

- `platform_overrides.go`
- `child_env.go`
- `exec_bin.go`
- `http_outbound.go`
- `tun_fd_android.go`
- `tun_fd_stub.go`

## How Each Should Be Used

### `platform_overrides.go`

Use for:

- Android bootstrap file
- env overrides for Core path, runtime dir, config path, home dir

Adjust for current architecture:

- because MQTT is embedded, Android bootstrap no longer needs to rely on a separate MQTT child process
- fields related to MQTT binary can remain optional, but should not drive the mainline

### `child_env.go`

Use for:

- configuring Core child environment only

Adjust for current architecture:

- MQTT child handling can be removed or left unused if embedded mode is the only supported Android mode

### `exec_bin.go`

Use for:

- launching Core via `/system/bin/linker64` on Android

### `http_outbound.go`

Use for:

- Android DNS fallback
- Android-safe HTTP client creation

### `tun_fd_android.go`

Use for:

- receiving fd
- attach/detach/status APIs
- patching runtime config for Android
- moving Core from idle/control-plane state to dataplane state

## The Embedded MQTT Impact

This is the most important adaptation constraint.

Because MQTT is embedded into Host:

- Android attach must not assume a separate MQTT process startup order
- Host control-plane readiness should be computed using embedded MQTT readiness
- route resolution, NEL query, return path, and device registration all stay in-process

This changes the operational sequence:

- old reference idea:
  - host -> mqtt process -> core

- current `mihomo` target:
  - host(with embedded mqtt) -> core

Therefore:

- Android attach only needs to coordinate Host and Core
- there is no Android-specific MQTT child process problem to solve anymore

## Proposed Android State Model

The following state interpretation is recommended for `mihomo` Android support:

1. `DISCONNECTED`
- nothing ready

2. `CONNECTING`
- Host is building control-plane

3. `CONNECTED_CONTROL`
- embedded MQTT ready
- Ctrl / Links / ACC / NEL ready enough
- TUN not attached yet

4. `ANDROID_TUN_WAIT_ATTACH`
- optional explicit state, or fold into `CONNECTED_CONTROL`
- waiting for Android app to supply TUN fd

5. `CONNECTED`
- TUN fd attached
- Android dataplane config applied
- Core dataplane running

This model allows UI and app logic to distinguish:

- "control-plane connected"
- "full dataplane connected"

## What Must Not Be Done

To avoid breaking the current `mihomo` mainline:

- do not replace `UgreenConnectHost/main.go` wholesale
- do not replace `UgreenConnectHost/ctrl_plane.go` wholesale
- do not replace `UgreenConnectHost/route_resolver.go` wholesale
- do not reintroduce a hard dependency on an external MQTT sidecar as the Android mainline
- do not push desktop `auto-route: true` tun config into Android
- do not assume package-name rules will always work, because Android permission boundaries may block package XML access

## Recommended File Strategy

## Safe to port almost as-is

- `platform_overrides.go`
- `child_env.go`
- `exec_bin.go`
- `http_outbound.go`
- `tun_fd_android.go`
- `tun_fd_stub.go`
- Android build/sync scripts

## Must be integrated manually

- `main.go`
- `ctrl_plane.go`
- `route_resolver.go`

## Keep current `mihomo` versions as mainline

- embedded MQTT files
- snapshot/runtime instrumentation files
- current route resolver mainline

## Android Build and Delivery

The Android support plan should also include build and packaging workflow.

Reference artifacts:

- `D:\workspace\20260522\UgreenConnect\src\build-android-arm64.sh`
- `D:\workspace\20260522\UgreenConnect\src\sync-android-assets.sh`

Recommended use in `mihomo`:

- build `UgreenConnectCore` for Android arm64
- build `UgreenConnectHost` for Android arm64
- package artifacts into the Android host app private directory
- keep runtime config templates in assets

Because MQTT is embedded, packaging can be simpler than the old three-process model.

## Suggested Implementation Phases

## Phase 1: Android runtime foundation

Add to Host:

- Android bootstrap/env override
- Android Core child env
- Android `linker64` launch
- Android-safe HTTP/DNS transport

Exit criteria:

- Host can start correctly on Android
- Core can be spawned correctly on Android

## Phase 2: TUN fd attach support

Add to Host:

- fd listener
- attach/detach/status APIs
- Core `ExtraFiles` inheritance

Exit criteria:

- Android app can hand TUN fd to Host
- Host can expose attach status correctly

## Phase 3: Android connect state integration

Modify current state machine:

- connect reaches control-plane ready state first
- Android waits for attach before dataplane

Exit criteria:

- `connect` no longer assumes desktop TUN on Android

## Phase 4: Android core YAML rendering

Add Android branch to `ctrl_plane.go`.

Exit criteria:

- Host can generate valid Android fd-based YAML

## Phase 5: End-to-end dataplane validation

Validate:

- Core inherited fd startup
- DNS hijack
- TUN packet ingress
- raw-ip forwarding
- GLX round trip
- return packet writeback

Exit criteria:

- Android business traffic completes full round trip through TUN

## Phase 6: Packaging and release flow

Add Android build and sync scripts to `mihomo`.

Exit criteria:

- one reproducible Android build and packaging workflow exists

## Minimal Viable Android Adaptation Checklist

- Host can read Android bootstrap/env
- Host can launch Core on Android
- Host can receive TUN fd from app
- Host exposes attach/detach/status APIs
- Host renders Android fd-based TUN config
- Host reaches `CONNECTED_CONTROL` before dataplane
- Core starts with `file-descriptor`
- Core can process TUN traffic via `system` stack
- embedded MQTT remains the only MQTT mainline

## Final Recommendation

The Android landing plan for the current `mihomo` should be:

- **Host-centered**
- **fd-based**
- **embedded-MQTT-preserving**
- **incremental integration, not full replacement**

In short:

- keep the current `mihomo` Host architecture
- add Android runtime modules
- add Android TUN attach chain
- add Android-specific core rendering
- reuse the already Android-capable Core

That is the most stable and least regressive way to bring Android support into the current workspace.
