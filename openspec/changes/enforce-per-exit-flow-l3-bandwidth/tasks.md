## 1. Capture and Freeze the Server Contract

- [ ] 1.1 Capture a redacted real `LICENSE_ACCELERATION` message for the configured 10 Mbps license and record envelope/body shape, JSON types, message UUID and source.
  - Acceptance: The sample proves where top-level `bandwidth`, `direction`, `exportList`, per-export bandwidth, shared encoding, TTL or authorization expiry are located.
  - Verify: Add a table to `design.md` or a redacted fixture and compare it with the backend UI values.
  - Files: OpenSpec evidence or `UgreenConnectHost/testdata` only; no production behavior yet.
- [ ] 1.2 Confirm export code normalization and mapping to ACC group code, `ExitTarget.Code`, SN and route40.
  - Acceptance: US/HK and at least one synthetic extra exit map deterministically without a country-specific branch.
  - Verify: Document one end-to-end identity table from server message through Core route40.
  - Files: `design.md` and test fixtures.
- [ ] 1.3 Confirm the service/NC meaning of `links.payload.Tunnels[].BandwidthLimit` and whether the remote side independently enforces an aggregate session cap.
  - Acceptance: The answer is recorded; client policy remains independent per exit regardless of remote physical capacity.
  - Verify: Run or schedule US+HK concurrent throughput and retain raw results.
  - Files: OpenSpec evidence and performance report.

## 2. Implement the Host License Snapshot

- [ ] 2.1 Add typed `LICENSE_ACCELERATION` payload decoding through the existing message envelope helpers.
  - Acceptance: Inline/object/string envelope variants parse into one canonical model; malformed values return field-level errors.
  - Verify: `go test ./...` in `UgreenConnectHost` with parser table tests.
  - Files: `UgreenConnectHost/message_pump.go`, a new focused license bandwidth module, parser tests.
- [ ] 2.2 Canonicalize exit code and convert valid Mbps to integer bps with overflow checks.
  - Acceptance: `5 -> 5000000`, `10 -> 10000000`; negative, ambiguous fractional and overflow inputs fail.
  - Verify: Unit tests for numeric JSON/string compatibility and every rejection path.
  - Files: Host license bandwidth module and tests.
- [ ] 2.3 Replace the current discard-only handler with validate, persist, confirm and schedule-apply behavior.
  - Acceptance: Valid messages are not discarded; duplicate hash is idempotent; bad messages preserve last-good.
  - Verify: Message-pump tests assert confirm status and generation behavior.
  - Files: `UgreenConnectHost/message_pump.go`, tests.

## 3. Add Account-Scoped Cache and Policy Resolution

- [ ] 3.1 Extend the existing `runtime-cache.json` model with `accelerationLicenseBandwidth`; do not create another JSON file.
  - Acceptance: Snapshot round-trips atomically with raw/default/export values, hash, UUID, source, validity and generation.
  - Verify: Runtime-cache round-trip and corrupted-file tests.
  - Files: `UgreenConnectHost/runtime_cache.go`, tests.
- [ ] 3.2 Integrate login, logout, session replacement and startup hydration rules.
  - Acceptance: Same-account unexpired cache restores; cross-account and expired data never apply.
  - Verify: Existing control-plane cache lifecycle tests plus new license cases.
  - Files: Host runtime/session cache lifecycle and tests.
- [ ] 3.3 Implement the exact effective-limit resolver for every active ACC exit.
  - Acceptance: top=10, US=5, HK=shared, JP=shared, SG=3 resolves to 5/10/10/3 with correct sources and no root bucket.
  - Verify: Table-driven tests include many exits, duplicate codes, missing top/default and inactive exports.
  - Files: New Host policy resolver and tests.
- [ ] 3.4 Add validity/TTL and last-good state transitions.
  - Acceptance: State is one of `ABSENT`, `VALID`, `DEGRADED_LAST_GOOD`, `EXPIRED_BLOCKED`; none directly mutates UI connection state.
  - Verify: Fake-clock tests across refresh failure and expiry.
  - Files: Host policy state module and tests.

## 4. Define and Render the Host-to-Core Contract

- [ ] 4.1 Extend `ugreenconnect-dataplane` to schema v2 with a complete `bandwidth-policy` section.
  - Acceptance: Generation/hash/accounting/exits are represented and validated; v1 remains explicitly observable as absent compatibility mode.
  - Verify: Host YAML golden tests and Core config parse tests.
  - Files: `UgreenConnectHost/ctrl_plane.go`, `UgreenConnectCore/config/ugreenconnect_dataplane.go`, tests.
- [ ] 4.2 Validate policy exits against required exit code, SN, route40 and dataplane generation.
  - Acceptance: duplicate, missing, zero-rate and identity-mismatched records fail before publication.
  - Verify: Core table tests for each invalid contract.
  - Files: Core dataplane config and tests.
- [ ] 4.3 Add authenticated `PATCH /runtime/glx/bandwidth` with replace-all, base generation, generation and hash semantics.
  - Acceptance: Same generation/hash is idempotent; stale/conflicting/partial input is rejected; valid input publishes atomically.
  - Verify: Controller auth, conflict, idempotency and atomicity tests.
  - Files: Core controller runtime routes, bandwidth request model, tests.
- [ ] 4.4 Add the Host PATCH client and background reconcile loop.
  - Acceptance: Updates do not invoke Core reload, TUN rebuild, NC reconnect or UI transition; timeout retains last-good and retries with a bound.
  - Verify: Host integration tests with fake controller and connection-state assertions.
  - Files: New Host bandwidth patch client/reconciler and tests.

## 5. Build the Core Bandwidth Manager Foundation

- [ ] 5.1 Promote `golang.org/x/time/rate` to a direct Core dependency and add a focused `glxBandwidthManager` module outside `glx.go`.
  - Acceptance: Manager accepts only effective bps and has no license/UI semantics.
  - Verify: Core module tidy diff is limited and unit tests compile with `with_gvisor`.
  - Files: `UgreenConnectCore/go.mod`, `go.sum`, new outbound bandwidth files.
- [ ] 5.2 Upgrade GLX business route ownership from route membership to immutable route40-to-exit identity snapshots.
  - Acceptance: Lookup returns code, SN, dataplane generation and bandwidth generation without list scanning.
  - Verify: Route publication, alias, stale generation and concurrent read tests.
  - Files: Core GLX route ownership module and tests.
- [ ] 5.3 Implement one lazy shaper per active exit with independent uplink/downlink token buckets.
  - Acceptance: Same-exit flows share one direction bucket; exits and directions never share tokens.
  - Verify: Deterministic fake-clock unit tests for aggregate and independent behavior.
  - Files: Core bandwidth manager and tests.
- [ ] 5.4 Implement 100 ms burst calculation and validate maximum packet compatibility.
  - Acceptance: Burst covers an accepted inner packet, respects floor/cap and rejects impossible configurations.
  - Verify: Boundary tests for low/high rates, MTU and max inner packet.
  - Files: Core bandwidth configuration and tests.

## 6. Implement Non-Blocking Uplink Shaping

- [ ] 6.1 Add bounded per-exit uplink admission using the existing pooled GLX business frame ownership.
  - Acceptance: gVisor's single packet worker never waits for tokens; every send/drop/close releases the frame once.
  - Verify: Queue-full, shutdown, panic and race tests; packet worker latency test.
  - Files: `UgreenConnectCore/adapter/outbound/glx_frame_writer.go`, new queue module, tests.
- [ ] 6.2 Add per-exit pacing workers with reusable timer/update signaling.
  - Acceptance: Different exits progress independently; no per-packet goroutine/timer leak; same-exit order remains FIFO.
  - Verify: Fake-clock scheduling and allocation benchmarks.
  - Files: Core uplink scheduler and tests/benchmarks.
- [ ] 6.3 Route all paced frames through one final ordered transport writer.
  - Acceptance: `pktSeq` is assigned at final commit, UDP writes are serialized and old-generation frames never write the new transport.
  - Verify: Concurrent HK/US/control tests assert committed wire order and generation.
  - Files: GLX transport writer module and tests.
- [ ] 6.4 Give BFD/control frames bounded priority without business starvation.
  - Acceptance: Saturated business queues cannot delay BFD beyond its timing contract; sustained control cannot permanently starve data.
  - Verify: Stress tests with control flood and rate-limited business traffic.
  - Files: GLX ordered writer and BFD integration tests.

## 7. Implement Owned-Buffer Downlink Shaping

- [ ] 7.1 Classify business route40 in the GLX read loop and transfer owned leases into bounded per-exit downlink queues.
  - Acceptance: Read loop never waits for bandwidth tokens and no reusable read buffer escapes without ownership.
  - Verify: Owned enqueue/route-miss/queue-full tests under race detector.
  - Files: `UgreenConnectCore/adapter/outbound/glx.go`, downlink queue module, tests.
- [ ] 7.2 Pace then commit packets into FlowL3/gVisor, releasing every lease exactly once.
  - Acceptance: normal commit, drop, stale generation, shutdown, panic and worker cancellation all have one release.
  - Verify: Instrumented release-count tests and existing owned-buffer tests.
  - Files: Core downlink worker and tests.
- [ ] 7.3 Preserve the existing bounded pooled-copy fallback without adding another normal-path payload copy.
  - Acceptance: fallback is observable and bounded; normal owned path remains the default.
  - Verify: Pool-exhaustion tests and allocation benchmark.
  - Files: GLX owned receive integration and benchmarks.

## 8. Enforce Bounds and Hot-Update Lifecycle

- [ ] 8.1 Enforce per-exit queue byte cap, 250 ms age budget and a 32 MiB global shaping memory cap.
  - Acceptance: First reached bound rejects new business admission with a distinct reason; control memory is independent.
  - Verify: Deterministic cap/age/global-pressure tests and memory assertions.
  - Files: Core queue budget manager and tests.
- [ ] 8.2 Atomically apply rate increase, decrease, add, remove and identical policy updates.
  - Acceptance: Unsent packets use the new rate; decrease does not flush at old speed; partial policy is never visible.
  - Verify: Fake-clock update tests plus concurrent race tests.
  - Files: Core manager/PATCH integration and tests.
- [ ] 8.3 Integrate route/network generation drain and worker retirement.
  - Acceptance: Old aliases retire only after ownership ends; idle workers exit; shutdown drains or drops with exact release and reason.
  - Verify: Wi-Fi rebind, mode switch, disconnect and repeated update stress tests.
  - Files: GLX lifecycle integration and tests.
- [ ] 8.4 Enforce per-exit fail-closed behavior when authorization is absent or expired.
  - Acceptance: Only affected GLX business exits block; valid exits, TUN, NC, BFD, controller and DIRECT remain alive.
  - Verify: Mixed valid/expired exit integration test.
  - Files: Host/Core policy state integration and tests.

## 9. Add Diagnostics and Operational Evidence

- [ ] 9.1 Expose Host license/effective policy/applied generation diagnostics in the existing runtime state.
  - Acceptance: Every exit shows raw value, effective bps, source and render reason; secrets/full payload are absent.
  - Verify: Runtime JSON contract tests.
  - Files: Host runtime snapshot and tests.
- [ ] 9.2 Extend Core `/runtime/glx` with per-exit/per-direction policy, rate, wait, queue, drop and ownership metrics.
  - Acceptance: Operators can distinguish explicit/shared policy and every drop category.
  - Verify: Snapshot tests after synthetic workloads.
  - Files: Core runtime snapshot and tests.
- [ ] 9.3 Add sampled state-transition logs and remove any per-packet info logging introduced by shaping.
  - Acceptance: info contains policy generation transitions and sustained errors, not enqueue/send spam.
  - Verify: Fixed workload log-level distribution check.
  - Files: Host/Core logging call sites and log measurement script.
- [ ] 9.4 Add tunnel-vs-license and remote aggregate-cap diagnostics.
  - Acceptance: Mismatches are visible but never synthesize a client root limiter.
  - Verify: Unit test with tunnel 10 and multiple independent exit limits.
  - Files: Host policy diagnostics and tests.

## 10. Verify Function, Performance and Release Behavior

- [ ] 10.1 Run Host full tests and race tests.
  - Acceptance: All new parser/cache/resolver/PATCH/lifecycle tests pass.
  - Verify: `go test ./...` and `go test -race ./...` from `UgreenConnectHost`.
- [ ] 10.2 Run Core tagged tests, race tests and vet.
  - Acceptance: Config, Flow-L3, outbound and tunnel packages pass with `with_gvisor`.
  - Verify: Commands listed in `design.md` complete successfully.
- [ ] 10.3 Benchmark scheduler, queue and owned-buffer paths before and after shaping.
  - Acceptance: Observe-only/no-policy throughput regression is at most 3%; no extra normal-path payload copy is introduced.
  - Verify: Retain `benchstat` and allocation output with commit/binary hash.
- [ ] 10.4 Run the fixed multi-exit Windows matrix: top=10, US=5, HK=shared, JP=shared, SG=3.
  - Acceptance: Each exit stays within 5% after warmup; US/HK and HK/JP concurrent tests prove no client root bucket; same-exit flows aggregate.
  - Verify: Save throughput raw data and before/after `/runtime/glx` snapshots.
- [ ] 10.5 Verify independent upload/download, TCP/UDP, DIRECT, BFD/control and whiteDns behavior.
  - Acceptance: Both directions enforce their own limit; DIRECT is absent from GLX counters; control remains healthy under saturation.
  - Verify: Automated workload plus route/log/runtime evidence.
- [ ] 10.6 Verify hot update 5 -> 8 -> 3 Mbps while CONNECTED.
  - Acceptance: Rate changes without Core reload, TUN rebuild, NC reconnect or UI state transition.
  - Verify: Correlate Host state, Core generation, process IDs, adapter identity and NC session logs.
- [ ] 10.7 Run Wi-Fi switching, mode switching, manual disconnect and 24-hour stability.
  - Acceptance: No BFD regression, stuck worker, queue memory, buffer, timer, goroutine or route alias leak.
  - Verify: Runtime counters drain to zero and race/leak evidence is retained.
- [ ] 10.8 Complete Release rollout evidence and update the Flow-over-L3 architecture document.
  - Acceptance: Schema v2 policy, exact business rule, final performance data, NC aggregate contract and rollback state are documented.
  - Verify: OpenSpec strict validation and architecture-document review pass before packaging.
  - Files: This change, `docs/ugreenconnect-flow-over-l3-final-architecture.md`, release evidence.

## Completion Rules

- A checkbox is complete only when its acceptance statement and verification evidence both exist.
- Server contract capture must finish before production parser semantics are frozen.
- Host may be implemented before Core shaping, but Release MUST NOT claim bandwidth enforcement until both capabilities and the Windows matrix pass.
- No task may introduce a shared/root limiter, per-Flow full allowance, unbounded queue, per-packet timer goroutine or uncontrolled concurrent UDP writer.
- A failed performance or stability gate keeps shaping observe-only/disabled; it is not waived by functional correctness.

