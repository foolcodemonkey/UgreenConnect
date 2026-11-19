## ADDED Requirements

### Requirement: Performance optimization uses a reproducible baseline

Before changing transport locking, Relay behavior, or buffer ownership, the implementation MUST capture a before baseline containing CPU, heap, allocations, mutex, blocking, throughput, latency, runtime counters and log volume under fixed workloads. The baseline MUST identify binary hash, configuration digest, NC endpoint, network generation and effective log level.

#### Scenario: Baseline is tied to an exact runtime

- **GIVEN** a Flow-L3 performance run is started
- **WHEN** profiles and workload results are saved
- **THEN** the result MUST include binary hash, configuration digest, NC endpoint, network generation and effective log level
- **AND** the same workload MUST be executable after each optimization stage

### Requirement: Profiling remains local and authenticated

Runtime profiles MUST be collected through the existing authenticated local controller or named pipe.

- The change MUST NOT expose pprof on an unauthenticated TCP or LAN listener.
- Profiling MUST be opt-in through a diagnostic debug session.
- Release info operation MUST NOT continuously collect profiles.

#### Scenario: Release info does not expose profiler

- **GIVEN** a normal Release installation runs at info
- **WHEN** network listeners and controller routes are inspected
- **THEN** no unauthenticated pprof TCP or LAN endpoint MUST be available
- **AND** continuous profile collection MUST be disabled

### Requirement: Low-risk telemetry fields avoid per-packet mutexes

`lastRxAt`, `lastTxAt` and the read-only GLX time snapshot MUST use atomic or immutable snapshot publication on packet hot paths. Lifecycle, recovery, waiter and state transitions MUST retain synchronization required for correctness.

#### Scenario: Concurrent traffic and time sync remain race-free

- **GIVEN** TCP/UDP traffic is active while GLX time sync and runtime snapshots execute
- **WHEN** tagged race tests run
- **THEN** no data race MUST be reported
- **AND** last receive/transmit timestamps MUST remain monotonic for the active session

### Requirement: Normal inbound Flow-L3 injection supports owned buffers

The normal GLX business return path MUST support transferring an owned receive buffer into FlowL3/gVisor without copying through `buffer.MakeWithData`.

- Every buffer MUST have one clear owner.
- Every success, miss, invalid, control, close and error path MUST release ownership exactly once.
- A bounded copy fallback MUST remain available.
- Runtime MUST expose owned writes, copy fallbacks, pool activity and outstanding buffers.

#### Scenario: Owned inbound packet completes normally

- **GIVEN** GLX receives a business IPv4 packet owned by an active Flow-L3 tuple
- **WHEN** the packet is injected into gVisor
- **THEN** the owned path counter MUST increase
- **AND** the copy fallback counter MUST not increase
- **AND** the buffer MUST be released exactly once after gVisor finishes with it

#### Scenario: Inbound packet does not match a Flow

- **GIVEN** GLX receives an unknown or stale business tuple
- **WHEN** ownership lookup fails
- **THEN** the owned buffer MUST be released exactly once
- **AND** tuple-miss/drop observability MUST increase
- **AND** outstanding buffers MUST not grow

#### Scenario: Buffer pool is exhausted

- **GIVEN** the owned inbound pool has reached its configured bound
- **WHEN** another valid packet arrives
- **THEN** the implementation MAY use the bounded copy fallback
- **AND** it MUST increase the fallback counter
- **AND** it MUST NOT allocate without a limit

### Requirement: Transport writer changes preserve wire ordering

If transport-lock profiling reaches the implementation threshold, the replacement writer model MUST preserve GLX `pktSeq` wire order, connection generation, recovery preemption and control/BFD liveness. The implementation MUST NOT remove `connMu` and allow uncontrolled concurrent UDP writes.

#### Scenario: Ordered writer crosses a network generation

- **GIVEN** data and BFD writes are queued while a newer network generation replaces the UDP transport
- **WHEN** recovery commits the new transport
- **THEN** old-generation requests MUST NOT write through the new generation
- **AND** committed datagrams MUST preserve `pktSeq` wire order
- **AND** control/BFD writes MUST not be starved by bulk data

### Requirement: Relay changes are profile-gated and reversible

The implementation MUST profile TCP Relay/gonet before changing the current Relay path. If the measured hotspot reaches the profile threshold, an optimized `ReadWaiter/ExtendedConn` adapter MAY be introduced.

- It MUST preserve deadline, cancellation, half-close, FIN, RST and EOF semantics.
- It MUST have a feature-flag fallback to the existing `net.Conn` Relay.
- It MUST NOT alter NC or GLX wire protocols.
- If the threshold is not met, retaining the current pooled Relay with recorded evidence MUST satisfy this requirement.

#### Scenario: Relay hotspot does not reach threshold

- **GIVEN** CPU and allocation profiles place Relay/gonet below the implementation threshold
- **WHEN** the Relay optimization task is reviewed
- **THEN** the current pooled `bufio.Copy` MUST remain the default
- **AND** the no-change decision MUST include profile evidence

#### Scenario: Relay optimization is enabled

- **GIVEN** Relay/gonet exceeds the profile threshold
- **WHEN** the optimized adapter is enabled
- **THEN** large TCP transfers and slow-reader tests MUST preserve bytes and half-close semantics
- **AND** rollback to standard `net.Conn` Relay MUST remain available

### Requirement: Single ordered packet processing remains the default

The default data path MUST retain one ordered packet writer while queue drop is zero and the queue drains under the acceptance workload. Multi-worker, concurrent UDP write and vectored UDP MUST require a separate reviewed change.

#### Scenario: Queue remains healthy under acceptance load

- **GIVEN** the fixed mixed workload runs with one packet writer
- **WHEN** the workload completes
- **THEN** queue drops and write errors MUST be zero
- **AND** queued bytes MUST return to zero
- **AND** the change MUST NOT enable multiple UDP writers

### Requirement: Each optimization meets measurable acceptance thresholds

Each high-risk optimization MUST satisfy all of the following acceptance thresholds before it remains enabled:

- the target hotspot MUST improve by at least 10%, or end-to-end CPU by at least 5%
- throughput MUST NOT regress by more than 3%
- P95 latency MUST NOT regress by more than 5%
- queue drops and write errors MUST remain zero under the fixed acceptance workload
- BFD, recovery, route ownership and DIRECT/GLX routing MUST not regress

#### Scenario: Optimization fails its performance gate

- **GIVEN** an optimization is functionally correct
- **WHEN** before/after measurements fail the required improvement or regression limits
- **THEN** that optimization MUST remain disabled or be reverted
- **AND** its failed measurements MUST be retained in the report

### Requirement: Runtime observability proves the active path

Runtime snapshots MUST expose enough counters to distinguish owned-buffer, copy fallback, pool bypass, queue drop, write error, transport generation and Relay fallback behavior. An optimization MUST NOT be declared complete solely from code inspection or microbenchmarks.

#### Scenario: Release workload remains correctly routed and observable

- **GIVEN** performance optimizations are enabled
- **WHEN** Google, gov.hk, whiteDns UDP and CN DIRECT tests run
- **THEN** Google MUST use US
- **AND** gov.hk MUST use HK
- **AND** whiteDns queries MUST use their pinned exits
- **AND** CN DIRECT traffic MUST not enter GLX
- **AND** runtime counters MUST prove whether optimized or fallback paths were used
