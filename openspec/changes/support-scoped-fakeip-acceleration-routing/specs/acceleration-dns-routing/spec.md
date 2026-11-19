## ADDED Requirements

### Requirement: Acceleration DNS MUST support scoped fake-ip for allowlist domains

Host/Core MUST support fake-ip as a scoped domain-entry mechanism for acceleration allowlist domains under scoped TUN routing.

#### Scenario: Targeted acceleration has allowlist domains
- **WHEN** acceleration mode is targeted and at least one valid business allowlist domain exists
- **THEN** Host MUST enable mihomo fake-ip DNS for those allowlist domains
- **AND** Host MUST include the normalized fake-ip CIDR in `tun.route-address`
- **AND** traffic to the returned fake IP MUST enter Core and remain matchable by domain rules

#### Scenario: raw-ip dataplane receives an allowlist fake IP
- **WHEN** Core raw-ip dataplane receives a packet whose destination IP is in the fake-ip pool
- **THEN** Core MUST restore the original domain from the fake-ip mapping before rule matching
- **AND** Core MUST use the restored-domain metadata for `DOMAIN` / `DOMAIN-SUFFIX` rule matching and exit selection
- **AND** before handing the L3 packet to GLX/raw-ip outbound, Core MUST resolve the restored domain to a real target IP and rewrite the packet destination from fake-ip to that real IP
- **AND** Core MUST keep a short-lived reverse mapping so inbound raw-ip replies from the real IP are rewritten back to the fake-ip before TUN injection
- **AND** address rewrites MUST update IPv4 and TCP/UDP checksums
- **AND** the allowlist fake-ip flow MUST NOT fall through to `MATCH,DIRECT` and be dropped for lack of raw-ip DIRECT capability

#### Scenario: Full acceleration has allowlist domains
- **WHEN** acceleration mode is full acceleration and at least one valid business allowlist domain exists
- **THEN** Host MUST apply the same fake-ip domain-entry behavior regardless of acceleration direction
- **AND** direction MUST only affect unmatched real-IP traffic, not allowlist-domain admission

#### Scenario: Full tunnel mode is active
- **WHEN** acceleration mode is full tunnel
- **THEN** Host MUST NOT enable business allowlist fake-ip only for policy splitting
- **AND** Host SHOULD keep DNS behavior aligned with full-tunnel semantics
- **AND** business DNS upstream queries MUST follow the default tunnel exit rather than being route-excluded to local physical-network DNS

### Requirement: fake-ip MUST be deny-by-default for non-accelerated domains

fake-ip MUST NOT become the default DNS result for ordinary, direct, blacklist, local, or control-plane domains.

#### Scenario: Ordinary domain is not in the acceleration allowlist
- **WHEN** an ordinary domain does not match a business acceleration allowlist rule
- **THEN** DNS MUST return real-ip rather than fake-ip

#### Scenario: Domain is explicitly direct or blacklisted
- **WHEN** a domain matches direct or blacklist policy
- **THEN** DNS MUST return real-ip
- **AND** the domain MUST NOT be admitted into the fake-ip route solely because fake-ip is enabled for other domains

#### Scenario: Control-plane domain is queried
- **WHEN** a login, heartbeat, config, MQTT, NEL, route-label, package, or other management/control-plane domain is queried
- **THEN** DNS MUST return real-ip
- **AND** the result MUST be protected from business fake-ip policy

### Requirement: fake-ip filter rules MUST preserve specific allowlist precedence

Host MUST generate fake-ip filter rules in an order that allows specific acceleration allowlist domains to override broader real-ip rules where intended.

#### Scenario: Specific allowlist overlaps broader direct domain
- **WHEN** `www.example.com` is an acceleration allowlist domain and `example.com` is a broader direct or blacklist domain
- **THEN** the generated DNS rule order MUST allow `www.example.com` to receive fake-ip
- **AND** the broader direct or blacklist rule MUST still apply to other domains under `example.com`

#### Scenario: No rule matches a domain
- **WHEN** a domain matches no acceleration allowlist rule
- **THEN** the fake-ip filter MUST fall back to real-ip

### Requirement: whiteDns MUST remain a domain-specific upstream policy

Service-provided white DNS servers MUST be used only as domain-specific upstreams for matching allowlist domains, not as global DNS upstreams.

#### Scenario: Group allowlist domain has group whiteDns
- **WHEN** an ACC group provides allowlist domains and white DNS servers
- **THEN** Host MUST generate `nameserver-policy` entries that bind those domains to the group white DNS servers
- **AND** the matching domain MAY still receive fake-ip at the application-facing DNS response layer

#### Scenario: Service payload provides DNS fields
- **WHEN** `whiteDns`, `whiteDnsData`, `masterDns`, or `standbyDns` appears in service-provided policy data
- **THEN** Host MUST NOT promote those values to global `dns.nameserver` or Host control-plane resolver settings

### Requirement: fake-ip route-address MUST be conditional

Host MUST write the fake-ip CIDR into TUN routing only when at least one valid fake-ip acceleration domain exists.

#### Scenario: fake-ip domain set is non-empty
- **WHEN** fake-ip is enabled for business allowlist domains
- **THEN** Host MUST include `198.18.0.0/16` or the configured normalized fake-ip CIDR in `tun.route-address`

#### Scenario: Full acceleration GeoIP data is temporarily unavailable
- **WHEN** acceleration mode is full acceleration and business allowlist domains require fake-ip
- **AND** GeoIP/CN CIDR data is not ready yet
- **THEN** Host MUST still include the normalized fake-ip CIDR in `tun.route-address`
- **AND** Host MUST NOT emit a config where DNS returns fake-ip but the fake-ip range cannot enter TUN

#### Scenario: fake-ip domain set is empty
- **WHEN** there are no valid business allowlist domains requiring fake-ip
- **THEN** Host MUST NOT include the fake-ip CIDR in `tun.route-address`
- **AND** Host MUST NOT enable fake-ip only as a placeholder

#### Scenario: Targeted mode has no accelerated entry routes
- **WHEN** targeted acceleration has no allowlist IP/CIDR and no fake-ip allowlist domains
- **THEN** Host MUST disable scoped auto-route rather than allowing an empty `route-address` to become full traffic takeover

### Requirement: Windows DNS hijack MUST stay scoped when fake-ip is enabled

Windows fake-ip DNS admission MUST use scoped TUN DNS hijack entries and MUST NOT default to global `any:53` hijack.

#### Scenario: fake-ip is enabled on Windows
- **WHEN** Host needs application DNS queries to reach mihomo for fake-ip responses
- **THEN** Host MUST generate `dns-hijack` only for known DNS entrypoints such as current system DNS, TUN advertised DNS, or dataplane DNS
- **AND** Host MUST NOT emit broad `any:53` by default

#### Scenario: Meta/TUN DNS is installed after config render
- **WHEN** Windows may advertise the Meta/TUN DNS after Host renders the mihomo config
- **THEN** Host MUST precompute the Meta/TUN DNS entrypoint from the current VNet/TUN address when possible
- **AND** Host MUST include that DNS entrypoint in both `tun.route-address` and `tun.dns-hijack`
- **AND** Host MUST NOT hard-code a previously observed Meta/TUN DNS address

#### Scenario: mihomo queries real upstream DNS
- **WHEN** mihomo resolves domains through its configured upstream DNS servers
- **THEN** those upstream DNS server IPs MUST be excluded from business TUN routing
- **AND** upstream DNS queries MUST NOT recursively flow back into the hijacked DNS entrypoint

### Requirement: Policy changes MUST clear stale fake-ip mappings

Host/Core MUST clear or invalidate stale fake-ip mappings when acceleration policy changes could alter domain admission or exit selection.

#### Scenario: Acceleration mode or direction changes
- **WHEN** acceleration mode or direction changes while connected
- **THEN** stale fake-ip mappings from the previous policy MUST be cleared or invalidated before the new policy is treated as active

#### Scenario: Domain policy changes
- **WHEN** allowlist, blacklist, control-plane protection, group mapping, default exit, or fake-ip range changes
- **THEN** stale fake-ip mappings MUST be cleared or invalidated
- **AND** subsequent DNS responses MUST reflect the new policy

### Requirement: Diagnostics MUST make fake-ip admission observable

Runtime diagnostics MUST expose enough information to distinguish DNS resolution problems from TUN admission problems.

#### Scenario: fake-ip is enabled
- **WHEN** runtime diagnostics are collected
- **THEN** diagnostics MUST show that fake-ip is enabled, the fake-ip route CIDR is installed, and DNS hijack entrypoints exist

#### Scenario: allowlist domain is tested
- **WHEN** diagnostics query an acceleration allowlist domain through the application DNS path
- **THEN** the result SHOULD be a fake IP
- **AND** Core logs or diagnostics SHOULD show that the resulting connection is matched by domain policy

#### Scenario: control-plane domain is tested
- **WHEN** diagnostics query a control-plane domain
- **THEN** the result MUST be real-ip
- **AND** diagnostics MUST report if the control-plane domain is accidentally admitted into fake-ip
