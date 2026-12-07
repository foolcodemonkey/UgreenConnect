# Gateway Agent Specification

## ADDED Requirements

### Requirement: 统一二进制支持双角色一键注册
网关代理 `gateway-agent` SHALL 作为单一 Linux Go 二进制交付，通过 `-role=nc` 或 `-role=exit` 启动；首次启动时 MUST 主动通过 HTTPS 携带一次性 `enroll_token` 向控制中心调用 `POST /api/agent/enroll` 完成注册，生成本机 WireGuard 公私钥上报并保存长期 `node_token`（文件权限 `0600`）。

#### Scenario: 国内 NC 节点一键注册上线
- **WHEN** 运维在客户国内 Linux 云主机执行一键脚本启动 `gateway-agent -role=nc -enroll-token=<token>`
- **THEN** Agent SHALL 自动初始化本地内核 WireGuard 接口 `wg0`、生成密钥并向控制中心完成注册，随后进入周期心跳与同步循环

### Requirement: 国内 NC 零断流热更新与 1 对 N 策略路由
国内 NC 角色 MUST 使用 Linux 内核原生 WireGuard（`wg0`）与静态子网段策略路由（`ip rule from 10.100.<exitId>.0/24 table <exitTable>`）将不同店铺出口的流量精准转发至对应的海外出口隧道（`wg-exit-<id>`），并通过 `wg set` 增量 Diff 同步 Peer。

#### Scenario: 新增或踢出员工不影响其他在线直播流
- **WHEN** 控制中心下发的期望 Peer 列表新增员工 B 或移除离职员工 C
- **THEN** NC Agent SHALL 仅对差异项执行 `wg set wg0 peer <pubkey> ...` 或 `wg set wg0 peer <pubkey> remove`，MUST NOT 重启 `wg0` 接口或影响员工 A 正在进行的 TCP/UDP 流量

### Requirement: 国内 NC 内核态限速与直播 QoS
国内 NC 角色 SHALL 支持通过 Linux 内核 `tc`（HTB + FQ-CoDel）按员工 `/32` 虚拟 IP 限制单人带宽上限，并按店铺 `/24` 网段配置保底带宽，热更新限速规则时 MUST NOT 造成现有连接断流。

#### Scenario: 单人限速拦截超速流量在出境之前
- **WHEN** 控制中心下发某员工 `/32` 的限速配置（如 `5Mbps`）
- **THEN** NC Agent SHALL 在国内入口处应用对应的 `tc` 限速规则，防止该员工占满国内 NC 至海外出口的跨境链路

### Requirement: 海外出口纯内核 NAT、安全拦截与 IP 漂移巡检
海外出口角色（`-role=exit`）MUST NOT 依赖部署 `sing-box`；其 SHALL 使用 Linux 内核 WireGuard + `iptables/nftables` 完成 NAT 上公网，强制拦截私有内网段、云元数据地址（`169.254.169.254`）及 `TCP 25` 端口，并定时检测自身公网出口 IP 上报控制中心。

#### Scenario: 出口公网 IP 发生漂移时触发上报
- **WHEN** 海外出口 Agent 定时探测到的当前公网 IP 与注册时绑定的 `expectedExitIp` 不一致
- **THEN** Agent SHALL 在心跳中立即标记 IP 漂移告警并上报最新 IP，由控制中心触发熔断通知

#### Scenario: 出口防火墙屏蔽非 NC 源 IP 与内网探测
- **WHEN** 公网未知 IP 扫描海外出口 WireGuard 端口，或隧道内客户端尝试访问 `169.254.169.254` / `10.0.0.0/8` / `TCP 25`
- **THEN** 海外出口防火墙 MUST 直接丢弃（`DROP/REJECT`）该流量

### Requirement: 控制面失联离线容灾
网关 Agent SHALL 将最近一次合法的期望状态缓存在本地（如 `/etc/ugreen-agent/state.json`）；当控制中心不可达或返回 `5xx` 时，Agent MUST 保持现有 WireGuard Peer、策略路由与 `tc` 规则继续运行，不得清空已生效数据面。

#### Scenario: 控制中心重启期间业务不断流
- **WHEN** 控制中心重启导致连续多次心跳超时
- **THEN** NC 与海外出口上的现有隧道 MUST 保持连通，待控制中心恢复后自动续上版本号同步
