## 1. OpenSpec Baseline

- [x] 1.1 确认本 change 的目标是“选择性 fake-ip 支持”，不是恢复全局 fake-ip
- [x] 1.2 确认 `redir-host + nameserver-policy` 只能解决解析上游，不能单独解决 scoped TUN 下的域名入口
- [x] 1.3 将 `docs/spec-acceleration-routing.md` 中 fake-ip 与 2026-07-10 real-ip 修订的冲突点收敛到本 change 的最终决策

## 2. DNS Policy Generation

- [x] 2.1 从 `EDGE_ACC.groups[].whiteDomain`、runtime whiteDomain、HOSTNAME 加速域名构建 fake-ip 域名集合
- [x] 2.2 从控制面域名、管理面域名、黑名单域名、直连域名、内网/本地域名构建 real-ip 域名集合
- [x] 2.3 仅当 fake-ip 域名集合非空且 mode 为 Mode=1/Mode=2 时输出 `enhanced-mode: fake-ip`
- [x] 2.4 输出 `fake-ip-range: 198.18.0.1/16`
- [x] 2.5 输出 `fake-ip-filter-mode: rule`
- [x] 2.6 确保 fake-ip-filter 末尾默认返回 real-ip，而不是 fake-ip
- [x] 2.7 确保更具体白名单 fake-ip 规则先于父域/大域 real-ip 规则

## 3. White DNS Nameserver Policy

- [x] 3.1 保留 `whiteDomain -> whiteDns` 的 group 级 `nameserver-policy`
- [x] 3.2 避免把 `whiteDns`、`masterDns`、`standbyDns` 改写为全局 `dns.nameserver`
- [x] 3.3 为 suffix 域名和 exact 域名分别生成 mihomo 可识别的 policy key
- [x] 3.4 确保控制面域名不进入业务 `nameserver-policy` fake-ip 规则

## 4. TUN Route and DNS Hijack

- [x] 4.1 fake-ip 域名集合非空时，将 `198.18.0.0/16` 写入 `tun.route-address`
- [x] 4.2 fake-ip 域名集合为空时，不写 fake-ip CIDR
- [x] 4.3 Mode=2 且没有任何白名单 IP/CIDR/fake-ip 域名时关闭 auto-route
- [x] 4.4 Windows 启用 fake-ip 时，仅对当前系统 DNS/TUN DNS/dataplane DNS 的 `:53` 输出 scoped `dns-hijack`
- [x] 4.5 禁止默认输出 `dns-hijack: any:53`
- [x] 4.6 将 mihomo 内部 DNS upstream 写入 `route-exclude-address`
- [x] 4.7 避免把被 hijack 的系统 DNS 入口误当作唯一 upstream exclude，导致应用 DNS 绕开 Core
- [x] 4.8 配置渲染时预置当前 VNet/TUN 推导出的 Meta/TUN DNS 入口，避免系统 DNS 安装时序导致漏 hijack

## 5. Rules and Exit Selection

- [x] 5.1 白名单域名进入 Core 后继续按 `DOMAIN`/`DOMAIN-SUFFIX` 规则选择对应国家出口
- [x] 5.2 runtime 全局白名单域名走默认国家出口
- [x] 5.3 group 白名单域名走对应 `PROXY_<code>`
- [ ] 5.4 YAML 末尾规则不得用业务 `MATCH,DIRECT` 兜底 scoped TUN 的本地转发语义
- [x] 5.5 Mode=0 全转不启用业务 fake-ip，末尾走默认出口
- [x] 5.6 Core raw-ip 数据面在规则匹配前保留 fake-ip 到原始域名的 metadata 还原结果
- [x] 5.7 Mode=0 全转 DNS upstream 通过 `#RULES` 随默认出口出站，不再 route-exclude 到物理网卡国内 DNS
- [x] 5.8 Core raw-ip 出站前将 fake-ip 目的地址改写为真实目标 IP，并在入站 TUN 注入前按短 TTL 映射改回 fake-ip

## 6. Cache Flush and Hot Switch

- [x] 6.1 mode/direction/groups/default exit 变化时清理 fake-ip/DNS 映射
- [x] 6.2 白名单或黑名单域名集合变化时清理 fake-ip/DNS 映射
- [x] 6.3 控制面保护域名集合变化时清理 fake-ip/DNS 映射
- [ ] 6.4 模式热切换后验证旧 fake-ip 不再影响新策略

## 7. Observability and Diagnostics

- [ ] 7.1 runtime/status 或日志中暴露 fake-ip 是否启用
- [ ] 7.2 暴露 fake-ip 域名数量、real-ip 保护域名数量、fake-ip route CIDR 是否写入
- [ ] 7.3 暴露 Windows DNS hijack entrypoints 和 DNS upstream exclude 集合
- [ ] 7.4 诊断白名单域名时验证应用查询路径能拿到 fake-ip
- [ ] 7.5 诊断控制面域名时验证结果不是 fake-ip

## 8. Automated Tests

- [x] 8.1 Mode=2 白名单域名启用 fake-ip 并写入 `198.18.0.0/16`
- [x] 8.2 Mode=2 只有 whiteDns 但没有白名单域名时不启用 fake-ip
- [x] 8.3 Mode=1 白名单域名同样启用 fake-ip，不受 direction 影响
- [x] 8.4 Mode=0 不启用业务 fake-ip
- [x] 8.5 控制面域名输出 real-ip 且优先于业务规则
- [x] 8.6 黑名单域名输出 real-ip，普通未命中域名默认 real-ip
- [x] 8.7 更具体白名单优先于父域黑名单
- [x] 8.8 scoped DNS hijack 不输出 `any:53`
- [x] 8.9 fake-ip 策略变化触发 cache flush 或等价 reload
