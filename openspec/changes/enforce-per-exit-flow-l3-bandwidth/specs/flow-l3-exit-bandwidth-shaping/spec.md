## ADDED Requirements

### Requirement: Core shapes GLX business traffic at the logical exit boundary

Core MUST apply bandwidth policy after Flow routing has selected an `ExitTarget` and before/after GLX transports the business frame. It MUST use the validated route40-to-exit ownership snapshot as the hot-path lookup key.

- TCP, UDP and compatible raw-IP business frames with a known exit MUST be covered.
- DIRECT traffic MUST not enter this shaper.
- Under schema v2 enforcement, unknown, stale or policy-less business routes MUST fail closed with a diagnostic reason.

#### Scenario: Routed Flow uses its selected exit shaper

- **GIVEN** a Flow is pinned to the US `ExitTarget` and its route40
- **WHEN** its inner IP packets enter GLX
- **THEN** their byte cost MUST be charged to the US shaper
- **AND** they MUST not be charged to the default or HK shaper

#### Scenario: DIRECT traffic bypasses GLX shaping

- **GIVEN** mihomo routes a normal website Flow to DIRECT
- **WHEN** the Flow uses the physical system path
- **THEN** no GLX exit bandwidth counter or token bucket MUST be touched

### Requirement: Each exit has an independent aggregate limit

All concurrent business Flows assigned to the same exit MUST share one aggregate limiter per direction. Different exits MUST have independent token buckets and MUST NOT share a parent/root limiter.

#### Scenario: Multiple US Flows share one 5 Mbps limit

- **GIVEN** US has an effective limit of 5 Mbps
- **WHEN** 32 TCP Flows and UDP traffic use US concurrently
- **THEN** their aggregate US throughput MUST be limited to approximately 5 Mbps after warmup
- **AND** each Flow MUST NOT receive a separate 5 Mbps allowance

#### Scenario: US does not consume HK tokens

- **GIVEN** US is limited to 5 Mbps and HK is limited to 10 Mbps
- **WHEN** US and HK carry traffic concurrently
- **THEN** US MUST consume only US tokens
- **AND** HK MUST consume only HK tokens
- **AND** Core MUST NOT enforce a 10 Mbps aggregate root bucket across them

### Requirement: Upload and download are independently limited

Each exit MUST have separate uplink and downlink token buckets, queues and counters. Both directions MUST use the same effective configured bps until the server contract defines separate values, but one direction MUST NOT consume the other's tokens.

#### Scenario: Bidirectional traffic uses independent buckets

- **GIVEN** HK has an effective limit of 10 Mbps
- **WHEN** upload and download run concurrently through HK
- **THEN** uplink MUST be paced by the HK uplink bucket
- **AND** downlink MUST be paced by the HK downlink bucket
- **AND** upload token usage MUST not reduce the downlink configured allowance

### Requirement: Only inner IP business bytes are accounted

The limiter MUST charge the length of the inner IP packet. It MUST NOT charge GLX headers, NC framing, outer UDP/IP overhead, BFD, handshakes, probes or controller traffic.

#### Scenario: GLX framing does not alter accounting

- **GIVEN** a 1400-byte inner IP packet is wrapped in a larger GLX/UDP datagram
- **WHEN** Core accounts the packet
- **THEN** exactly 1400 bytes MUST be charged to the selected exit direction

#### Scenario: BFD remains outside the limiter

- **GIVEN** an exit's business queue is saturated
- **WHEN** BFD or GLX control frames are generated
- **THEN** they MUST not wait for business tokens
- **AND** they MUST remain eligible for immediate bounded-priority transport

### Requirement: Uplink pacing does not block gVisor and preserves GLX wire order

The gVisor packet worker MUST perform a bounded enqueue and MUST NOT sleep waiting for rate tokens. Each active exit MAY pace independently, but all ready business frames MUST pass through one final ordered transport writer.

- GLX `pktSeq` MUST be assigned at final send commit, after pacing.
- Uncontrolled concurrent UDP writes MUST NOT be introduced.
- Control/BFD MUST receive bounded priority over business frames.
- Transport generation MUST be checked before final write.

#### Scenario: A slow exit does not block another exit

- **GIVEN** US has a full pacing queue and HK has available tokens
- **WHEN** packets for both exits arrive through the single gVisor packet worker
- **THEN** enqueueing US MUST not sleep the packet worker
- **AND** HK packets MUST remain eligible to reach the final writer

#### Scenario: Per-exit pacing preserves pktSeq wire order

- **GIVEN** HK and US pacing workers release frames at different times
- **WHEN** the shared NC transport sends them
- **THEN** one final writer MUST serialize the datagrams
- **AND** `pktSeq` MUST reflect actual committed wire order
- **AND** no per-exit worker may directly race another UDP write

#### Scenario: Network generation changes with queued frames

- **GIVEN** old-generation business frames are queued during Wi-Fi rebind
- **WHEN** a new transport generation becomes active
- **THEN** old frames MUST NOT be written through the new socket as current-generation traffic
- **AND** every dropped or drained pooled frame MUST be released exactly once

### Requirement: Downlink pacing does not block the GLX read loop

The GLX UDP read loop MUST classify control and business frames immediately. For business frames, it MUST transfer an `OwnedInboundPacket` lease or bounded pooled copy to the selected exit's downlink queue and return to reading without waiting for tokens.

#### Scenario: Business packet ownership moves to the queue

- **GIVEN** GLX receives a valid US business frame backed by an owned inbound buffer
- **WHEN** the frame is admitted to the US downlink queue
- **THEN** queue ownership MUST replace the read-loop ownership
- **AND** the read loop MUST not release the buffer
- **AND** the worker MUST commit or drop and release it exactly once

#### Scenario: Downlink queue rejects a packet

- **GIVEN** the selected exit exceeds its queue byte, delay or global memory limit
- **WHEN** another owned business packet arrives
- **THEN** the read loop MUST drop it with a precise counter
- **AND** release the owned buffer exactly once
- **AND** continue processing later BFD/control datagrams

#### Scenario: Owned receive capacity is unavailable

- **GIVEN** the bounded owned-buffer pool is exhausted
- **WHEN** a valid business frame arrives
- **THEN** Core MAY use the existing bounded pooled-copy fallback
- **AND** it MUST record the fallback
- **AND** it MUST NOT retain a reusable read buffer or allocate without a bound

### Requirement: Token buckets and queues have explicit finite bounds

Core MUST use a byte-oriented token bucket for each active exit and direction. The default burst window MUST be 100 ms, with a burst large enough for the maximum accepted inner packet and capped at 256 KiB unless a reviewed configuration changes it.

Each per-exit per-direction queue MUST enforce both a byte limit and a maximum queue-age budget, and all shaping queues MUST share a global memory cap. Lazy workers MUST be created only for active exits and reclaimed after idle.

#### Scenario: Queue capacity is exhausted

- **GIVEN** traffic exceeds an exit's configured rate long enough to hit a queue bound
- **WHEN** another business packet is enqueued
- **THEN** enqueue MUST fail quickly
- **AND** the packet MUST be dropped and released with a bound-specific reason
- **AND** memory MUST remain below the configured global cap

#### Scenario: Configured exits remain idle

- **GIVEN** a policy contains many exits but only US carries traffic
- **WHEN** runtime worker state is inspected
- **THEN** Core MUST NOT preallocate active queues and goroutines for every unused exit
- **AND** idle workers MUST eventually retire without losing policy state

### Requirement: Scheduling avoids per-packet timer and copy regressions

The implementation MUST use reusable timers/update channels or an equivalent bounded scheduler. It MUST NOT create a new timer goroutine for every packet, add an extra packet copy solely for shaping, or copy the old 100000-packet queue design.

#### Scenario: Packet microbenchmark remains allocation-bounded

- **GIVEN** an active shaper processes MTU-sized packets below and above the configured rate
- **WHEN** the shaping microbenchmarks run
- **THEN** queue and timer allocation rates MUST remain bounded and reported
- **AND** the normal existing pooled frame/owned inbound paths MUST not gain an additional payload copy

### Requirement: Bandwidth policy hot updates are atomic and generation guarded

Core MUST validate a complete replacement policy before atomically publishing it. Updates MUST have an independent bandwidth generation and content hash.

- Same generation and same hash MUST be idempotent.
- Stale or conflicting generations MUST be rejected.
- Increasing or decreasing a rate MUST wake affected workers and apply to unsent traffic.
- Hot update MUST NOT reload Core, rebuild TUN, reconnect NC or mutate connection state.

#### Scenario: Rate decreases while packets are queued

- **GIVEN** US is 8 Mbps with queued unsent traffic
- **WHEN** a valid policy atomically changes US to 3 Mbps
- **THEN** unsent traffic MUST continue at the new 3 Mbps pace
- **AND** Core MUST not flush the queue in one old-rate burst
- **AND** the NC session MUST remain established

#### Scenario: Identical PATCH is retried

- **GIVEN** generation 8 with hash H is already active
- **WHEN** Host retries generation 8 with hash H
- **THEN** Core MUST return idempotent success
- **AND** it MUST not recreate workers or reset counters unnecessarily

#### Scenario: Partial policy cannot become visible

- **GIVEN** one exit record in a replacement snapshot is invalid
- **WHEN** Core validates the PATCH
- **THEN** the whole replacement MUST be rejected
- **AND** readers MUST continue seeing the previous complete snapshot

### Requirement: Missing or expired policy blocks only affected GLX business exits

Under schema v2 enforcement, Core MUST NOT silently treat a required exit without an effective positive limit as unlimited. It MUST keep transport control, TUN, DIRECT and other valid exits alive. Schema v1 MAY preserve the pre-change unshaped behavior only as an explicit `absent-legacy-unenforced` upgrade compatibility mode; schema v2 MUST NOT automatically fall back to it.

#### Scenario: One exit loses authorization

- **GIVEN** HK has a valid policy and US policy is missing or expired
- **WHEN** new business traffic targets both exits
- **THEN** HK MUST continue under its configured limiter
- **AND** US MUST reject business admission with an explicit policy reason
- **AND** BFD/control and DIRECT MUST remain operational

#### Scenario: Legacy schema v1 is explicit rather than misleading

- **GIVEN** Core receives a schema v1 Flow-L3 configuration during an upgrade window
- **WHEN** runtime bandwidth state is inspected
- **THEN** Core MAY continue the pre-change unshaped data path
- **AND** it MUST report `absent-legacy-unenforced`
- **AND** it MUST NOT report that license bandwidth enforcement is active

#### Scenario: Schema v2 cannot silently downgrade

- **GIVEN** Core is running a schema v2 Flow-L3 generation
- **WHEN** its required bandwidth policy becomes missing or expired
- **THEN** affected GLX business exits MUST fail closed
- **AND** Core MUST NOT switch to legacy unshaped behavior

### Requirement: Runtime diagnostics prove shaping behavior per exit

Core `/runtime/glx` MUST report policy identity and per-exit/per-direction accepted, paced, sent/injected, waiting, queue and drop metrics. It MUST distinguish queue-full, delay-budget, global-memory, stale-generation, route-miss and policy-missing drops.

#### Scenario: Operator verifies a multi-exit test

- **GIVEN** US and HK carry concurrent traffic
- **WHEN** `/runtime/glx` is sampled before and after the workload
- **THEN** it MUST show separate US/HK configured rates and counters
- **AND** it MUST show independent uplink/downlink queue and wait values
- **AND** it MUST expose bandwidth and dataplane generations

### Requirement: Enabled shaping meets functional and performance gates

The implementation MUST satisfy all of the following before default enablement:

- configured steady-state rate error no greater than 5% after warmup
- no-policy/observe-only throughput regression no greater than 3%
- under-limit P95 latency regression no greater than 5%
- no BFD timeout, session reset, `pktSeq` out-of-order, route ownership or DIRECT regression
- all queue memory remains bounded and drains to zero
- no owned buffer, pooled frame, worker, timer or route alias leak in a 24-hour run

#### Scenario: A shaping implementation fails a gate

- **GIVEN** functional tests pass but an acceptance workload exceeds a regression or correctness threshold
- **WHEN** rollout is reviewed
- **THEN** shaping MUST remain observe-only or disabled for Release
- **AND** the failed measurements MUST be retained with binary/config hashes
