# Message Pull `HOSTNAME` / `BLACK_WHITE` 落地修复方案

## 背景

当前 `UgreenConnectHost` 已经可以通过 `message pull` 被动收到服务端下发的多种消息。

从最新 Windows 运行日志可以确认：

- 收到过 `HOSTNAME`
- 收到过 `BLACK_WHITE`
- 也收到过 `EDGE_NODE_ACCELERATION`

但当前运行态里，这两类消息虽然已经从服务端拿到，最终却没有进入 `config.yaml`，导致：

- 域名类策略没有体现在 `rules`
- 黑白名单策略没有体现在 `rules`
- Core 只能使用当前已有的 `links + ACC whiteIp` 相关配置

本文定义一版最小可落地修复方案，使 `message pull` 拿到的 `HOSTNAME` / `BLACK_WHITE` 能进入 `Host` 运行态，并写入最终 `config.yaml`。

## 当前事实

### 运行态证据

从 `host.log` 可确认 `message pull` 已收到以下类型：

- `HOSTNAME`
- `BLACK_WHITE`

说明服务端确实通过 `/msg/v1/message/pull` 下发了这两类策略消息。

### 当前配置生成链路

当前 `config.yaml` 生成链路是：

1. `connectOrchestrate()`
2. `renderCoreConfigYAMLFromPayload()`
3. `applyRenderedCoreConfigAndMarkConnected()`

当前渲染函数主要消费两类输入：

- `linksPayload`
- `routeResolver` 中基于 ACC 计算出的路由数据

当前 `rules:` 段只生成：

- NC 端点直连
- loopback 直连
- 可选 `UDP/443 REJECT`
- 最终 `MATCH,PROXY`

也就是说，当前渲染器没有接入 `HOSTNAME` / `BLACK_WHITE` 消息内容。

## 根因分析

### 根因 1：消息泵当前会忽略 `BLACK_WHITE`

`message_pump.go` 中 `isKnownNonConnectType()` 明确把 `BLACK_WHITE` 判定为非 connect 类型。

一旦命中该分支：

- `extractPushConfigAdvanced()` 直接返回 `nil`
- `handlePulledMessage()` 将其按 `ignored` 处理
- 不会保存到运行态
- 不会触发重渲染

因此 `BLACK_WHITE` 虽然收到，但不会进入 Host 配置链路。

### 根因 2：`HOSTNAME` 没有专门处理分支

`HOSTNAME` 当前不在 `isKnownNonConnectType()` 中，但它通常不携带 `links`。

因此在 `extractPushConfigAdvanced()` 中会落到：

- `no-connect-links-found`

最终结果和 `BLACK_WHITE` 类似：

- 收到了
- 但没有被保存为独立策略状态
- 也没有进入 `config.yaml`

### 根因 3：渲染器当前不支持这两类规则输入

`renderCoreConfigYAMLFromPayload()` 当前只知道：

- `links`
- `ACC`
- `NEL`
- route label / raw-ip routes

它不知道：

- `HOSTNAME` 对应哪些域名规则
- `BLACK_WHITE` 对应哪些域名、IP、端口、策略模式

即使消息泵不忽略这两类消息，当前渲染器也无处可写。

### 根因 4：当前只有 `ACC whiteIp` 被实际消费

`routeResolver` 中虽然定义了：

- `WhiteIP`
- `WhiteDNS`
- `WhiteDomain`

但当前真正被消费的只有 `WhiteIP`，用于补充 IP 路由缓存。

因此：

- `whiteDns`
- `whiteDomain`

目前只是字段存在，并未进入 `config.yaml` 生成路径。

## 修复目标

本次修复目标只聚焦第一阶段最小实现：

1. 被动收到 `HOSTNAME` / `BLACK_WHITE` 后，不再忽略
2. 将其保存到 `Host` 运行态
3. 统一转换成可渲染规则
4. 重写 `config.yaml`
5. 热应用到当前 `Core`

本次不做的事情：

- 不改服务端消息格式
- 不改 Android 专属逻辑
- 不改 `dns.nameserver` 主配置来源
- 不引入新的独立规则文件下载协议

## 设计原则

### 原则 1：不把非 connect 消息硬塞进 `linksPayload`

`HOSTNAME` / `BLACK_WHITE` 与 `EDGE_NODE_CONNECTION` / `EDGE_NODE_ACCELERATION` 属于不同语义。

因此不建议：

- 伪造 `links`
- 强行合并进 connect payload

应将其作为独立运行态输入管理。

### 原则 2：消息保存与配置渲染解耦

建议先把收到的原始 payload 保存到 `supervisor` 中，再通过“标准化规则模型”统一喂给渲染器。

这样更利于：

- 调试
- 后续字段扩展
- 平台对齐

### 原则 3：第一阶段优先写入 `rules:`，不先改 `dns:`

当前 `HOSTNAME` 更接近“域名匹配规则”，不是“上游 DNS 服务器地址配置”。

因此第一阶段建议：

- 将 `HOSTNAME` / `BLACK_WHITE` 先映射到 `rules:`
- 不在第一阶段修改 `dns.nameserver` / `fallback`

## 建议的运行态模型

### 1. 在 `supervisor` 增加缓存字段

建议新增：

- `lastHostnamePayload map[string]any`
- `lastHostnamePayloadAt time.Time`
- `lastBlackWhitePayload map[string]any`
- `lastBlackWhitePayloadAt time.Time`

可选再加：

- `lastHostnameRules *runtimePolicyRules`
- `lastBlackWhiteRules *runtimePolicyRules`

### 2. 新增统一规则模型

建议新增一个只供 Host 内部使用的结构，例如：

```go
type runtimePolicyRules struct {
    DomainExact   []string
    DomainSuffix  []string
    DomainKeyword []string
    IPCIDRs       []string
    Ports         []int
    DirectDomains []string
    DirectCIDRs   []string
    ProxyDomains  []string
    ProxyCIDRs    []string
}
```

目的不是一次性覆盖所有服务端字段，而是先提供一个稳定的 Host 内部渲染模型。

## 消息处理改造方案

### 1. 在消息泵增加专门分支

在 `handlePulledMessage()` 最前面增加：

- `HOSTNAME` 专门处理
- `BLACK_WHITE` 专门处理

处理流程建议为：

1. 保存原始 payload
2. 解析为 `runtimePolicyRules`
3. 写入快照文件
4. 如果当前连接态允许，则触发重渲染

不要继续让这两类消息走：

- `extractPushConfigAdvanced()`
- `ignored`

### 2. 保留原 connect 消息链路不变

以下类型继续走原有逻辑：

- `EDGE_NODE_CONNECTION`
- `EDGE_NODE_ACCELERATION`
- `NODE_TUNNEL`
- `EDGE_NODE_EXPORT`

避免影响现有已验证稳定的连接链路。

## 配置渲染改造方案

### 当前问题

当前 `renderCoreConfigYAMLFromPayload()` 的 `rules:` 固定为：

1. NC endpoint 直连
2. loopback 直连
3. 可选 `UDP/443 REJECT`
4. `MATCH,PROXY`

这导致任何 `HOSTNAME` / `BLACK_WHITE` 规则都没有插入位点。

### 目标改法

在渲染器中新增规则注入步骤：

1. 保留现有 NC 直连规则
2. 保留 loopback 直连规则
3. 注入 `HOSTNAME` 派生规则
4. 注入 `BLACK_WHITE` 派生规则
5. 保留 `MATCH,PROXY` 兜底

### 推荐规则落点

推荐插入顺序：

1. `IP-CIDR,<nc-endpoint>,DIRECT,no-resolve`
2. `IP-CIDR,127.0.0.0/8,DIRECT,no-resolve`
3. `IP-CIDR6,::1/128,DIRECT,no-resolve`
4. `HOSTNAME/BLACK_WHITE` 生成的高优先级规则
5. `AND,((NETWORK,UDP),(DST-PORT,443)),REJECT` 可选
6. `MATCH,PROXY`

这样可以保证：

- 系统自保护规则优先
- 服务端域名/黑白名单规则次之
- 其余流量仍走 `PROXY`

### 规则映射建议

第一阶段映射建议：

- `HOSTNAME`
  - 精确域名 -> `DOMAIN,<value>,PROXY`
  - 域名后缀 -> `DOMAIN-SUFFIX,<value>,PROXY`
  - 关键字 -> `DOMAIN-KEYWORD,<value>,PROXY`

- `BLACK_WHITE`
  - 白名单域名 -> `DOMAIN* -> DIRECT`
  - 白名单 IP -> `IP-CIDR -> DIRECT`
  - 黑名单域名 -> `DOMAIN* -> PROXY`
  - 黑名单 IP -> `IP-CIDR -> PROXY`

这里的 `DIRECT/PROXY` 只是当前推荐默认映射，最终需要以服务端实际语义为准。

## 热更新方案

### 目标

收到 `HOSTNAME` / `BLACK_WHITE` 后，不要求用户手动断开重连。

### 建议触发条件

当连接态处于以下任一状态时，可触发重渲染：

- `CONNECTED`
- `CONNECTED_CONTROL`
- `ROUTE_TABLE_SYNCING`

### 建议复用路径

不要新写一套 Core 应用逻辑，直接复用当前已有链路：

1. 取当前有效 `linksPayload`
2. 读取当前缓存的 `HOSTNAME/BLACK_WHITE` 规则
3. 调用增强版 `renderCoreConfigYAMLFromPayload()`
4. 复用 `applyRenderedCoreConfigAndMarkConnected()`

这样可以最大限度减少风险。

## 建议代码落点

### `message_pump.go`

新增内容：

- `handleHostnameMessage()`
- `handleBlackWhiteMessage()`
- `decodeHostnameRules()`
- `decodeBlackWhiteRules()`

改动点：

- `handlePulledMessage()`
- `isKnownNonConnectType()` 不再简单导致 `BLACK_WHITE` 被忽略

### `main.go`

新增内容：

- `supervisor` 中新增缓存字段
- `setLastHostnamePayload()`
- `setLastBlackWhitePayload()`
- `triggerPolicyRuleReRenderIfNeeded()`

### `ctrl_plane.go`

新增内容：

- 扩展渲染上下文
- 新增 `appendRuntimePolicyRules()`
- 在 `rules:` 段中插入动态规则

## 验收标准

### 日志层

收到消息时，`host.log` 应出现：

- `message pull done ... type="HOSTNAME"`
- `message pull done ... type="BLACK_WHITE"`
- `hostname rules updated`
- `blackwhite rules updated`
- `policy rules trigger core config regenerate`

### 运行态文件层

建议新增快照文件：

- `runtime/hostname-policy.json`
- `runtime/blackwhite-policy.json`

要求：

- 能看到最新原始 payload
- 能看到标准化后的规则内容

### 配置文件层

`config.yaml` 中应新增：

- `DOMAIN`
- `DOMAIN-SUFFIX`
- `DOMAIN-KEYWORD`
- `IP-CIDR`

至少其中一部分来自 `HOSTNAME` / `BLACK_WHITE` 的动态规则。

### 行为层

在不重新登录的情况下：

1. `message pull` 收到新的 `HOSTNAME` / `BLACK_WHITE`
2. Host 自动重渲染 `config.yaml`
3. Core 热更新生效

## 风险点

### 风险 1：服务端字段结构未完全确认

当前已经确认了消息类型，但还没有固化：

- `HOSTNAME` 原始 JSON 字段名
- `BLACK_WHITE` 原始 JSON 字段名
- 黑白名单语义是 `DIRECT` 还是 `PROXY`

因此正式编码前建议先抓两份真实 payload 样本。

### 风险 2：规则优先级不当会改变现有流量路径

如果把新规则插入顺序放错，可能导致：

- 原本走 NC 的流量被意外直连
- 原本直连的系统流量被误代理

所以必须确保：

- NC 自保护规则在前
- 动态业务规则在中间
- `MATCH,PROXY` 在最后

### 风险 3：频繁重渲染导致 Core 抖动

如果服务端短时间重复下发相同规则，可能造成：

- 频繁重写 `config.yaml`
- 频繁热重载 Core

建议增加内容摘要比较：

- 规则内容未变化则跳过重渲染

## 最小实施顺序

第一步：

- 抓取并固化两份真实 payload 样本
- `HOSTNAME`
- `BLACK_WHITE`

第二步：

- 在 `message_pump.go` 中新增专门处理分支
- 不再让这两类消息被忽略

第三步：

- 在 `supervisor` 中缓存规则与原始 payload

第四步：

- 在 `ctrl_plane.go` 扩展 `rules:` 渲染逻辑

第五步：

- 增加重渲染与热应用触发逻辑

第六步：

- 补运行日志和快照

## 推荐第一阶段边界

建议第一阶段只落地：

- `HOSTNAME -> DOMAIN / DOMAIN-SUFFIX`
- `BLACK_WHITE -> IP-CIDR / DOMAIN*`

先不做：

- 端口级复杂组合规则
- 进程名规则
- `dns.nameserver` 动态切换
- Android 平台同步改造

这样最容易快速验证闭环。

## 总结

当前 `HOSTNAME` / `BLACK_WHITE` 没写进 `config.yaml` 的根因是：

1. 消息泵当前没有把它们作为独立策略状态保存
2. `BLACK_WHITE` 会被显式忽略
3. `HOSTNAME` 没有专门处理分支
4. 渲染器当前没有把这两类消息转换成 `rules:`

修复的最小正确方向不是修改“写文件动作”，而是补齐完整链路：

1. 收到消息
2. 保存 payload
3. 标准化规则
4. 渲染 `rules:`
5. 重写 `config.yaml`
6. 热应用 Core

这套方案改动集中、边界清晰、易于验证，适合作为当前项目的第一阶段修复实现。
