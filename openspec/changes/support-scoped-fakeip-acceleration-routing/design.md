## Context

mihomo 官方同时支持两类“从 IP 连接恢复域名上下文”的机制：

- `fake-ip`：DNS 返回虚拟 IP，连接进入 Core 后通过 fake-ip 池反查原始域名。
- `redir-host` / mapping：DNS 返回真实 IP，Core 记录真实 IP 到域名的映射；只有当真实 IP 连接已经进入 Core 时，映射才有机会生效。

UgreenConnect 当前 scoped TUN 的关键矛盾是：

```text
域名规则需要 Core 看到连接
但 scoped TUN 只按 IP/CIDR 决定连接是否进入 Core
白名单域名解析出的真实 IP 不稳定，也未必在 route-address 中
```

所以 `redir-host + nameserver-policy` 可以保证“查得对”，但不能保证“连得进 Core”。选择性 fake-ip 可以给白名单域名一个稳定入口：只要 fake-ip CIDR 被 TUN 接管，连接就一定进入 Core，并且 Core 能恢复域名上下文。

Core raw-ip 数据面必须把 fake-ip 反查结果真正带入后续规则匹配链路。只在临时 metadata 副本上做 fake-ip -> domain 还原，然后继续用原始 fake-ip metadata 匹配规则，会导致白名单流量落到默认 `MATCH,DIRECT`；而 raw-ip DIRECT 没有物理网卡回注能力，最终表现为 DNS 已返回 fake-ip 但 TCP 连接超时。

规则匹配正确还不够。GLX raw-ip 出口发送的是完整 L3 包，如果包内目的地址仍是 `198.18.x.x`，出口侧会把 fake-ip 当成真实公网目的地址，连接仍会失败。因此 fake-ip 命中后，Core 必须在出站前把 L3 包目的地址改写为原始域名解析出的真实 IP，并保存短 TTL 反向映射；入站回包注入 TUN 前再把真实源 IP 改回应用原先连接的 fake-ip，同时修正 IPv4/TCP/UDP checksum。

## Goals / Non-Goals

**Goals:**

- 支持白名单域名稳定进入 TUN/Core。
- 保持非加速流量不进入 TUN，业务本地转发仍然是真的物理网卡转发。
- 保持白名单域名使用服务端下发的专用 DNS 解析。
- 保持控制面、黑名单、普通未命中域名 real-ip。
- 避免用真实 DNS A/AAAA 结果动态维护长期 route-address。
- 支持模式热切换时清理旧 fake-ip 映射。

**Non-Goals:**

- 不恢复全局 fake-ip。
- 不使用 NRPT、PowerShell 改系统 DNS、Host 本地 53 代理作为默认方案。
- 不把服务端下发 DNS 改造成全局 `dns.nameserver`。
- 不要求 Core raw-ip 支持业务 `DIRECT` 回注物理网卡。
- 不把所有 `:53` 都宽泛劫持为 `any:53`。

## Decisions

### 1. fake-ip is scoped to acceleration allowlist domains

Host 只在存在有效业务白名单域名时启用 `dns.enhanced-mode: fake-ip`。

白名单域名来源包括：

- `EDGE_ACC.groups[].whiteDomain`
- `BLACK_WHITE.runtimePolicy.whiteDomain`
- HOSTNAME 中明确要求加速的域名
- 兼容期内已经被解释为域名加速目标的白名单 DNS 条目

非域名白名单，例如 IP/CIDR/PORT，不应单独触发 fake-ip。

### 2. fake-ip default is real-ip, not fake-ip

`fake-ip-filter-mode` 必须使用 rule 模式，并且末尾必须是 real-ip 默认策略。

规则顺序原则：

```text
控制面/管理面/本地域名 -> real-ip
更具体的业务白名单域名 -> fake-ip
黑名单/直连域名 -> real-ip
普通未命中域名 -> real-ip
```

更具体白名单必须能覆盖父域/大域黑名单。否则 `www.example.com` 白名单可能被 `example.com` 黑名单挡住，导致拿不到 fake-ip。

### 3. fake-ip route entry is conditional

`198.18.0.0/16` 只能在存在有效 fake-ip 域名集合时写入 `tun.route-address`。

如果 fake-ip 域名集合为空：

- 不得写 fake-ip CIDR。
- 不得为了占位开启 fake-ip。
- Mode=2 如果也没有白名单 IP/CIDR，必须关闭 scoped auto-route，避免空 `route-address` 退化成全量接管。

### 4. white DNS remains a nameserver-policy concern

服务端下发的 `whiteDns` 是白名单域名的解析上游，不是全局 DNS。

Host 应按 group 建立映射：

```text
group.whiteDomain / group white domain file
  -> group.whiteDns / group white DNS file
  -> nameserver-policy
```

fake-ip 生效后，DNS 响应给应用的是 fake IP；但 Core 内部仍应使用 `nameserver-policy` 中的专用 DNS 解析该域名的真实目标，保持服务端策略语义。

### 5. Windows DNS hijack must stay scoped

Windows 上启用 fake-ip 时，应用 DNS 查询必须进入 mihomo，否则应用拿不到 fake-ip。

DNS 接管边界：

- 只 hijack 当前系统 DNS IP、TUN 广告 DNS、dataplane spec DNS 等明确入口的 `:53`。
- 如果 Meta/TUN DNS 可能晚于配置渲染才出现在系统 DNS 列表里，Host 必须根据当前 VNet/TUN 地址推导并预置该 DNS 入口。例如 VNet/TUN 地址 `100.63.1.46` 对应 DNS 入口 `100.63.1.47`，该值必须运行时计算，不能写死。
- 不默认输出 `dns-hijack: any:53`。
- mihomo 自己的真实上游 DNS 必须写入 `route-exclude-address`，避免 DNS upstream 回流 TUN。
- 被 hijack 的系统 DNS 入口不能同时作为 upstream exclude 的唯一依据，否则应用 DNS 会绕开 Core。

### 6. Mode behavior

#### Mode=0 全转

- 不启用业务 fake-ip。
- 黑白名单忽略。
- 全量业务流量按全转语义进入默认出口。
- DNS 仍返回 real-ip，但 business DNS upstream 必须通过 `#RULES` 或等价机制随默认出口出站，不能从物理网卡直连国内 DNS 后把污染 IP 交给全转数据面。

#### Mode=2 定向加速

- 白名单 IP/CIDR 写入 `route-address`。
- 白名单域名返回 fake-ip，fake-ip CIDR 写入 `route-address`。
- 黑名单和未命中域名返回 real-ip，默认不进入 TUN。
- 进入 TUN 后，YAML rules 只负责选择对应国家出口或默认出口。

#### Mode=1 全加速

- 白名单域名 fake-ip 与 Mode=2 一致，不受 direction 影响。
- 黑名单域名返回 real-ip，不进入 fake-ip 池。
- 未命中 IP 是否进入 TUN 由 direction + GeoIP/CN CIDR 决定。
- 未命中域名默认 real-ip，后续按真实 IP 的 direction/CIDR 策略决定入口。

### 7. Policy changes must clear stale DNS mappings

以下变化必须触发 fake-ip/DNS 映射清理或 Core reload 后的等价清理：

- mode 变化
- direction 变化
- group code/default/export 变化
- 白名单域名集合变化
- 黑名单域名集合变化
- 控制面保护域名集合变化
- fake-ip range 变化

清理目标是避免：

- 旧白名单域名在切到黑名单/未命中后继续返回旧 fake-ip。
- 旧 group 域名在切换出口后继续命中旧出口。
- 控制面域名曾被误分配 fake-ip 后继续污染连接。

## Risks / Trade-offs

**Risk: fake-ip cache 污染热切换**
如果只 reload YAML 但不清 fake-ip 映射，旧域名可能短时间继续拿旧 fake IP。
-> 缓解：策略切换时显式 flush fake-ip 或执行能清理 fake-ip cache 的 Core reload。

**Risk: DNS hijack 入口不完整**
如果应用仍查询未被 hijack 的 DNS，白名单域名会拿到真实 IP，无法稳定进入 Core。
-> 缓解：运行态暴露当前 DNS hijack entrypoints，并在诊断中验证白名单域名查询是否返回 fake-ip。

**Risk: 规则顺序错误**
父域 real-ip 规则可能挡住更具体 fake-ip 白名单。
-> 缓解：fake-ip-filter 按“控制面 real-ip、具体白名单 fake-ip、直连 real-ip、MATCH real-ip”的顺序生成，并补顺序测试。

**Trade-off: fake-ip 增加 DNS 复杂度**
相比 redir-host，fake-ip 多了映射池和 cache flush 要求。
-> 取舍：它换来 scoped TUN 下域名白名单的稳定入口，避免把 CDN 真实 IP 动态路由作为长期主路径。
