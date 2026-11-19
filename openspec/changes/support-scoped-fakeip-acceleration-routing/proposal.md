## Why

当前 Windows 加速路由已经从“所有业务流量进 Core，再由 YAML `DIRECT` 兜底”收敛到 scoped TUN：只有需要加速的 IP/CIDR 才进入 TUN，业务直连流量留在物理网卡。

这个方向解决了 raw-ip 数据面无法承载业务 `DIRECT` 的根因，但暴露出另一个域名入口问题：

- 白名单域名通过 `nameserver-policy` 可以用服务端下发的专用 DNS 查到真实 IP。
- 但 scoped TUN 只按 IP/CIDR 接管流量。
- 白名单域名解析出的真实 IP 可能不在 `route-address` 中。
- 后续 TCP/UDP 连接就会直接走物理网卡，Core 看不到连接，也就无法按 `DOMAIN` 规则选择对应出口。

`redir-host` / DNS mapping 只能在“真实 IP 连接已经进入 Core”之后把 IP 反查回域名；它不能让一个没有命中 `route-address` 的真实 IP 自动进入 TUN。

如果继续用“解析白名单域名真实 IP，再动态写入 route-address”的方案，会引入 CDN/TTL/地域调度/浏览器实际解析差异等不稳定因素。该方案不应作为长期主路径。

因此需要原则性支持 mihomo 官方更适合这个场景的做法：对白名单加速域名使用选择性 `fake-ip`，用 fake-ip 网段作为稳定 TUN 入口，再由 Core 根据 fake-ip 映射恢复域名上下文并匹配 `DOMAIN` 规则。

## What Changes

### 1. Reintroduce fake-ip as a scoped domain-entry mechanism

fake-ip 只用于“域名白名单需要稳定进入 TUN”的场景，不作为全局 DNS 模式。

启用条件：

- Mode=1 全加速或 Mode=2 定向加速
- 存在有效业务白名单域名来源，例如 `EDGE_ACC.groups[].whiteDomain`、可解释为域名的 `whiteDns`/HOSTNAME 规则、或 `BLACK_WHITE.runtimePolicy.whiteDomain`
- 当前不是 Mode=0 全转

### 2. Keep control-plane and local/direct domains real-ip

控制面、管理面、隧道端点相关域名、黑名单域名、普通未命中域名必须返回 real-ip。

fake-ip 规则不能污染：

- 登录、鉴权、心跳、配置拉取、消息确认
- MQTT/NEL/route label 等控制链路
- 本机回环、内网、系统保留域名
- 黑名单或显式本地直连域名

### 3. Use fake-ip range as the stable TUN route entry

当存在有效 fake-ip 域名集合时，Host 必须把 fake-ip CIDR 写入 `tun.route-address`：

```yaml
dns:
  enhanced-mode: fake-ip
  fake-ip-range: 198.18.0.1/16

tun:
  route-address:
    - 198.18.0.0/16
```

这只表示“fake-ip 域名连接能进入 TUN”，不表示所有域名都应该进入 TUN。真正的准入边界由 DNS fake-ip 规则控制。

### 4. Preserve white-domain DNS upstream semantics

白名单域名仍然应使用服务端下发的同组 `whiteDns` 作为解析上游。

`nameserver-policy` 继续表达：

- 哪些白名单域名使用哪个专用 DNS
- 哪些 group 域名绑定哪个 group 的 DNS

fake-ip 解决“后续连接如何进 TUN”，`nameserver-policy` 解决“域名应该用哪个 DNS 查”。两者不是替代关系。

### 5. Flush stale fake-ip mappings on acceleration policy changes

当 mode、direction、groups、默认出口、白名单域名、黑名单域名或控制面保护域名发生变化时，Host/Core 必须清理旧 fake-ip 映射，避免旧域名映射继续影响新策略。

## Capabilities

### New Capabilities

- `acceleration-dns-routing`: 规范 Windows/Host/Core 在 scoped TUN 下的域名白名单 DNS、fake-ip、route-address 和控制面保护语义

## Impact

- `UgreenConnectHost/ctrl_plane.go` - core YAML DNS、TUN route-address、route-exclude-address、rules 生成
- `UgreenConnectHost/acc_routing_rules_test.go` - DNS/fake-ip/route-address/rules 单元测试
- `UgreenConnectCore/*` - 依赖 mihomo fake-ip 映射、DNS cache flush/reload 行为
- Windows runtime diagnostics - 需要能观测当前 fake-ip 是否启用、fake-ip 域名集合、系统 DNS hijack 入口、控制面 real-ip 保护结果
