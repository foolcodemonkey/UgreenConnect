# Windows Host/Core CC-NC Full Flow

## Scope

This document describes the current Windows-side end-to-end flow for `UgreenConnectUI`, `UgreenConnectHost`, and `UgreenConnectCore`, including:

- local process architecture
- control-plane flow between UI, Host, CC, MQTT, and NC
- data-plane establishment between Core and NC
- how Windows traffic is intercepted
- how business packets complete the full round trip

The analysis is based on the current code and one real runtime sample:

- `d:\workspace\mihomo\src\output\release\log\host.log`
- `d:\workspace\mihomo\src\output\release\log\core.log`
- `d:\workspace\mihomo\src\output\release\config\host-runtime.json`

## Roles

- `UI`: local Windows desktop app, responsible for user interaction and calling Host APIs.
- `Host`: local supervisor and control-plane orchestrator. It logs in, registers the device, talks to CC, manages MQTT identity, resolves routes, generates runtime config, and starts/reloads Core.
- `Core`: local traffic engine. It owns TUN, DNS hijack, rule matching, GLX session management, and raw IP packet forwarding.
- `CC`: cloud control plane. In current code it includes both Business API and Ctrl API, and also the MQTT broker side.
- `NC`: network-side acceleration node. It provides `ecAddr` for NEL lookup and the GLX endpoint that carries business traffic.
- `MQTT Gateway`: local sidecar or embedded service used by Host to bridge into MQTT and resolve `SN -> NEL`.

## Current Runtime Sample

From the current Windows runtime:

- Host PID: `17072`
- Core PID: `25584`
- Host-to-Core controller: named pipe `\\.\pipe\mihomo-host-17072`
- Core binary: `UgreenConnectCore.exe`
- Core config path: `d:\workspace\mihomo\src\output\release\config\config.yaml`

The runtime manifest is captured in `host-runtime.json`.

## High-Level Architecture

```mermaid
flowchart TD
    UI[UgreenConnectUI] -->|Local HTTP API| Host[UgreenConnectHost]
    Host -->|Start/Reload via named pipe controller| Core[UgreenConnectCore]

    Host -->|Business API: login/register/account| CCBiz[CC Business API]
    Host -->|Ctrl API: acceleration payload and messages| CCCtrl[CC Ctrl API]

    Host -->|SetIdentity / RegisterNEL / QueryNEL| MQTTGW[Local MQTT Gateway]
    MQTTGW -->|TLS MQTT 8883| Broker[CC MQTT Broker]

    Host -->|ecAddr lookup for local NEL| NC[NC Node]
    CCCtrl -->|edge/acc push or message task| Host

    Host -->|Render TUN + GLX YAML| Core
    Core -->|Create TUN / DNS hijack / rules| Win[Windows Network Stack]
    Win -->|Business packets enter TUN| Core
    Core -->|Route resolve: dstIP -> SN -> NEL -> routeLabel| Host
    Core -->|GLX raw_ip traffic| NC
    NC -->|GLX raw_ip return traffic| Core
    Core -->|Inject packet back to TUN| Win
```

## Process Model

### 1. UI and Host

- The UI does not talk to Core directly.
- The UI calls Host local APIs such as connect, disconnect, status, and auth-related APIs.
- Host is the local entry point for orchestration.

### 2. Host and Core

- Host starts Core as a child process.
- Host passes a named pipe controller to Core.
- Host can later reload Core configuration through that controller.
- Core is therefore the packet engine, while Host remains the orchestrator.

### 3. Why Host and Core are split

- Host is easier to evolve for login, control, routing, and runtime management.
- Core remains focused on traffic interception and packet forwarding.
- This split is visible in the code:
  - Host boot and Core management are in `UgreenConnectHost/main.go`
  - Core runtime boot is in `UgreenConnectCore/main.go`

## End-to-End Main Flow

```mermaid
sequenceDiagram
    participant UI as UI
    participant H as Host
    participant C as Core
    participant CC as CC
    participant M as MQTT Gateway/Broker
    participant NC as NC

    UI->>H: Click Connect
    H->>C: Apply minimal no-TUN profile
    H->>CC: Business login/account/register
    CC-->>H: Device serial
    H->>M: SetIdentity(localSN/cloudSN)
    H->>CC: GET edgeNode acceleration payload
    CC-->>H: Links and control payload
    H->>NC: Query ecAddr for local NEL
    NC-->>H: local NEL
    CC-->>H: Push edge/acc or message task
    H->>M: QueryDevices / QueryNEL(target SN)
    M-->>H: target NEL
    H->>H: Build final TUN + GLX config
    H->>C: Reload final config
    C->>C: Start TUN, DNS hijack, GLX outbound
    Win->>C: Business packet enters TUN
    C->>H: Resolve dstIP -> SN -> NEL -> routeLabel
    C->>NC: Send GLX raw_ip packet
    NC-->>C: Return GLX raw_ip packet
    C->>Win: Inject packet back into TUN
```

## Detailed Stage Breakdown

## Stage 0: Host Starts Core in Idle Mode

- Host prepares runtime directory, logging, and single-instance lock.
- Host starts Core and gives it a controller address.
- Core initially runs with a safe idle profile:
  - `tun.enable: false`
  - `dns.listen: 127.0.0.1:1053`
  - `mixed-port: 7890`
  - `MATCH,REJECT`

Purpose:

- keep Core alive
- keep the controller ready
- avoid hijacking system traffic before the control plane is ready

## Stage 1: Business Login and Device Registration

Host performs business-side calls:

- version query
- terminal lookup
- login
- account query
- ugreen-connect register

At the end of registration, Host receives the cloud serial for the current device.

Why this matters:

- the serial becomes the identity used by Ctrl API
- the same identity is also used by MQTT identity sync

## Stage 2: Host Ensures MQTT Identity

After device registration succeeds:

- Host ensures the MQTT Gateway is alive
- Host sets local MQTT identity with `SetIdentity`

Purpose:

- align the local device identity with the cloud-side serial
- prepare `SN -> NEL` resolution for later route calculation

## Stage 3: Host Pulls Initial Connection Payload from CC

Host calls the Ctrl API for acceleration payload:

- current path: `/ctrl/v1/edgeNode/acceleration`

This payload usually contains:

- one or more `Links`
- each link's `RemoteIp`
- `RemotePort`
- `TunnelId`
- `LinkId`
- optional route label information

What this means:

- Host now knows which NC candidates exist
- but this may still be insufficient to render the final data plane if ACC route data is incomplete

## Stage 4: Host Resolves Local NEL from NC

Host resolves the local device NEL by calling NC `ecAddr`.

Current strategy:

- prefer `https://<nc>:18082/v1/ecAddr`
- fallback to `http://<nc>:8082/v1/ecAddr`

In the runtime sample:

- NC candidate: `61.145.124.80`
- `http://61.145.124.80:8082/v1/ecAddr` succeeds
- local NEL: `22.53.0`

Why local NEL is important:

- it is used to derive the local route label
- Host later injects this local route label into GLX config so return packets can be mapped back correctly

## Stage 5: Host Waits for ACC Route Information

After the initial connection payload is fetched, Host may still not have enough data to complete route rendering.

In the current sample, Host enters:

- `CONNECTED_CONTROL`
- waiting for `/edge/acc` push

This means:

- control plane is up
- identity is ready
- initial NC info is ready
- but route/export mapping is not complete enough yet

Where the missing data comes from:

- `/edge/acc` HTTP push
- or message pull tasks that contain the ACC payload

## Stage 6: ACC Payload Is Applied

ACC payload carries the business forwarding intent. It may include:

- `groups`
- `exportList`
- `vnetIp`
- `exportEdge`
- white IP files

Host applies it to `routeResolver`.

At this point Host can answer:

- which export `SN` should be used for current business traffic
- which VNet IP belongs locally
- which prefixes map to which target SN

This is the bridge between control-plane policy and data-plane routing.

## Stage 7: MQTT Resolves Target SN to Target NEL

After ACC is applied, Host resolves:

- `destination IP -> destination SN`
- `destination SN -> destination NEL`

The `SN -> NEL` path goes through the local MQTT Gateway:

- subscribe the device topic if needed
- trigger `QueryDevices`
- call `QueryNEL(sn)`

If MQTT still does not have the mapping:

- Host can retry
- and may fallback to a Ctrl-side `SN -> NEL` API if configured

In the runtime sample:

- target SN: `0080ab0e7608e4c2cc1a759ed0569fa7`
- target NEL: `19.13.0`

## Stage 8: Host Renders the Final Core Config

Once all required pieces are available, Host renders the final Core runtime YAML.

It injects:

- `tun.enable: true`
- TUN stack mode
- local TUN address from ACC VNet IP
- DNS hijack
- route-exclude-address for NC endpoints
- process exclusions for Host/Core
- one GLX proxy per NC link
- raw IP route table for each tunnel
- target route labels
- local route label derived from local NEL

This is the exact point where control-plane data becomes Core data-plane configuration.

## Final Data-Plane Config Shape

The generated runtime config effectively contains:

- a TUN inbound for system traffic interception
- DNS hijack on port `53`
- one or more `glx` outbounds
- a `PROXY` group that selects the GLX outbounds
- rules:
  - direct for NC endpoint CIDRs
  - direct for loopback and required local targets
  - direct for Host/Core processes
  - `MATCH,PROXY` for everything else

This means the normal business path is forced into GLX once the full config is applied.

## Stage 9: Core Reloads and Enables TUN

Host validates the rendered config and reloads Core.

After reload:

- TUN becomes active
- Core starts DNS hijack
- auto-route is enabled
- Windows traffic starts entering the virtual interface

In the runtime sample:

- TUN address becomes `100.63.1.46/32`
- auto-route is enabled
- DNS hijack starts immediately

## How Traffic Is Intercepted on Windows

Current interception method is TUN-based.

The path is:

1. Core creates the TUN adapter.
2. Auto-route changes the effective routing behavior of Windows.
3. User-space traffic that matches the active route path enters TUN.
4. DNS traffic to port `53` is hijacked inside the TUN listener.
5. Core resolves metadata and decides the outbound path.

Important details:

- `UgreenConnectHost.exe` and `UgreenConnectCore.exe` are explicitly excluded to avoid self-looping.
- NC endpoint addresses are also excluded from interception so tunnel transport itself goes out directly.
- DNS is intercepted before generic forwarding.

## DNS Flow

```mermaid
flowchart LR
    App[Windows App] -->|DNS query| TUN[TUN Listener]
    TUN -->|hijack any:53| CoreDNS[Core DNS Handler]
    CoreDNS --> Upstream[Configured upstream DNS]
    Upstream --> CoreDNS
    CoreDNS --> TUN
    TUN --> App
```

What happens:

- app sends DNS packet
- packet enters TUN
- Core sees destination port `53`
- Core hijacks it and sends it through its DNS resolver path
- response is sent back to the app

## Data-Plane Selection Logic

Once a non-DNS business packet enters Core:

1. Core parses metadata.
2. Core resolves the effective outbound.
3. Core unwraps proxy groups until it reaches a leaf adapter.
4. If that leaf supports `RawIPWriter`, Core sends the full L3 packet to it.
5. If the leaf does not support raw IP, Core drops the packet rather than silently changing semantics.

This is why `DIRECT` may be dropped in strict raw-IP mode:

- it is not equivalent to a GLX raw-IP path
- the system chooses correctness over accidental semantic fallback

## Core and NC GLX Session Establishment

After the final config is active and the first business packet hits GLX:

- Core creates a GLX session to the NC endpoint
- current sample endpoint: `61.145.124.80:2288`

Observed steps in logs:

1. `session created`
2. `sendPortRegister`
3. receive `PortRegister ACK`
4. session state becomes ready
5. BFD and other control frames continue

That means the actual packet-carrying path is established only after Core starts using the GLX adapter.

## GLX Control and Data Flow

```mermaid
flowchart TD
    Pkt[Business IP packet from TUN] --> Resolve[Resolve dstIP to SN/NEL/routeLabel]
    Resolve --> GLX[GLX outbound]
    GLX --> PR[PortRegister]
    PR --> PRAck[PortRegister ACK]
    PRAck --> Ready[Session Ready]
    Ready --> Encapsulate[Encapsulate raw IP into GLX data frame]
    Encapsulate --> NC[NC endpoint]
    NC --> Return[Return GLX data frame]
    Return --> Decode[Decode GLX and extract raw IP]
    Decode --> Inject[Inject raw IP back to TUN]
```

## How a Single Business Packet Completes the Round Trip

Below is the practical path for one business packet after data plane is active.

### Outbound direction

1. A Windows app sends a packet, for example to `4.145.79.82:443`.
2. The packet is routed into TUN.
3. Core inspects the destination IP.
4. Host route resolver logic maps:
   - `dstIP -> target SN`
   - `target SN -> target NEL`
   - `target NEL -> routeLabel`
5. Core chooses a GLX outbound such as `NC_275_276_111`.
6. Core wraps the raw IP packet into a GLX data frame.
7. Core sends the GLX frame to the NC endpoint `61.145.124.80:2288`.

### Inbound direction

1. NC returns a GLX frame.
2. Core receives the GLX frame.
3. Core extracts the raw IP payload.
4. Core injects the raw IP packet back into the TUN stack.
5. Windows sees the packet as if it arrived from the network.
6. The original app receives the response.

## Full Data Round-Trip Diagram

```mermaid
sequenceDiagram
    participant App as Windows App
    participant TUN as TUN
    participant Core as Core
    participant Host as Host Route Resolver
    participant NC as NC

    App->>TUN: Send TCP/UDP packet
    TUN->>Core: Deliver raw IP packet
    Core->>Host: Resolve dstIP
    Host-->>Core: target SN + target NEL + routeLabel
    Core->>NC: GLX frame carrying raw IP
    NC-->>Core: GLX frame carrying return raw IP
    Core->>TUN: Write back raw IP packet
    TUN->>App: Deliver response
```

## Runtime Sample Timeline

The current log sample can be summarized as:

1. Host starts and boots Core with an idle profile.
2. User logs in successfully.
3. User triggers connect.
4. Host temporarily enforces `TUN disabled`.
5. Host registers the device and gets serial `264e035c...`.
6. Host ensures MQTT identity.
7. Host fetches initial acceleration payload from CC.
8. Host resolves local NEL from NC and gets `22.53.0`.
9. Host enters `CONNECTED_CONTROL` because ACC export SN is not ready yet.
10. ACC data becomes available.
11. Host resolves target SN and target NEL through MQTT.
12. Host renders final Core config.
13. Core reloads and enables TUN with local VNet IP `100.63.1.46`.
14. Core starts GLX session to `61.145.124.80:2288`.
15. First business packets are sent as GLX `raw_ip`.
16. Return traffic is injected back into TUN successfully.

## Current Key Identifiers in the Sample

- controller pipe: `\\.\pipe\mihomo-host-17072`
- local TUN IP: `100.63.1.46`
- local NEL: `22.53.0`
- NC ecAddr host: `61.145.124.80`
- NC GLX endpoint: `61.145.124.80:2288`
- tunnel id: `275`
- link id: `276`
- target SN: `0080ab0e7608e4c2cc1a759ed0569fa7`
- target NEL: `19.13.0`
- target route40: `19923152`
- local route40: `23069520`

## Why the Current Design Works

This Windows architecture works because responsibilities are clearly split:

- Host owns identity, CC orchestration, MQTT coordination, route resolution, and config generation.
- Core owns packet interception, TUN operations, DNS hijack, GLX transport, and raw IP injection.
- CC decides policy and connectivity intent.
- MQTT fills the target `SN -> NEL` mapping.
- NC is the actual packet transport peer.

So the entire path is not "UI directly opens a tunnel", but:

- UI asks Host to connect
- Host turns cloud control information into a concrete local traffic policy
- Core applies that policy and sends Windows traffic to NC
- NC returns packets
- Core injects them back into the Windows stack

## Troubleshooting Breakpoints

When debugging the current flow, the best checkpoints are:

1. Business login and register:
   - if this fails, serial and ctrl identity never become ready
2. MQTT identity and query:
   - if this fails, `SN -> NEL` cannot be resolved
3. ACC payload application:
   - if this fails, Host remains in `CONNECTED_CONTROL`
4. Final Core config render:
   - if this fails, TUN and GLX are never enabled
5. GLX session ready:
   - if this fails, packets cannot reach NC
6. TUN writeback:
   - if this fails, return traffic cannot get back to Windows apps

## Summary

The current Windows-side flow is:

1. Host starts Core in a safe idle mode.
2. Host completes login, registration, and ctrl identity setup.
3. Host prepares MQTT identity and local NEL.
4. Host waits for enough ACC information to know which export SN to use.
5. Host resolves target NEL through MQTT.
6. Host renders a strict `TUN + GLX raw_ip` profile for Core.
7. Core enables TUN and starts intercepting Windows traffic.
8. Core sends intercepted packets to NC using GLX.
9. NC returns packets.
10. Core injects them back into the TUN stack so Windows applications receive responses.

That is the complete current end-to-end chain for Windows.
