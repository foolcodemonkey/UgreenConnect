## Why

当前 `UgreenConnectHost` 对 `message pull` 的处理把三种语义混在了一起：

- 控制面拉取是否成功
- 策略包/配置包是否成功解码
- 解码后的有效规则是否为空

这会导致一个明显的协议语义错误：

- 当服务端成功下发带 `uuid` 的 `BLACK_WHITE`、`HOSTNAME`、`IP_GROUP`、`PORT_GROUP` 等策略消息
- 但该消息本身为空策略、无增量，或最终对本地运行态不产生变化时
- Host 可能仍然回 `/msg/v1/message/confirm`
  - `code=1`
  - `message=black_white-policy-empty`

这会把“成功收到并成功处理，只是结果为空/无变化”的正常情况误报为失败。

该问题会直接带来以下风险：

- 服务端把正常空策略误判为客户端处理失败
- 控制面重试、告警、统计口径被污染
- Host 日志无法区分“拉取失败”和“拉取成功但为空”
- 后续配置拉取链路无法建立稳定的成功/失败语义

## What Changes

本 change 统一收敛 `message pull -> policy decode -> confirm` 的结果语义。

### 1. Separate pull success from payload effect

`UgreenConnectHost` 必须明确区分：

- 拉取失败
- 拉取成功但无消息
- 拉取成功且消息为空策略/无变化
- 拉取成功但策略包抓取、解码或应用失败

### 2. Treat empty/no-op policy messages as successful confirms

对带 `uuid` 的策略消息：

- 如果消息本身为空策略
- 或者规则集为空但这符合服务端下发内容
- 或者消息被成功识别但对本地运行态没有产生变化

则 `Host` 必须把它们视为“成功处理”，并回成功态 confirm，而不是失败态。

### 3. Normalize confirm semantics for policy pull

`/msg/v1/message/confirm` 的确认语义必须收敛为：

- 成功处理：`code=0`
- 真正失败：`code=1`

其中“空”“无变化”“已是最新状态”不得再被归类为失败。

### 4. Tighten config pull failure boundaries

只有以下情况才允许回失败态 confirm：

- policy package 拉取失败
- package/tar/json 解码失败
- payload 结构非法到无法识别
- 本地应用规则或运行态更新发生真实错误

### 5. Improve observability for policy pull outcomes

日志和运行态必须能够区分：

- `pull empty`
- `policy empty`
- `policy unchanged`
- `policy updated`
- `policy fetch/decode/apply failed`

避免继续用单一失败消息覆盖所有情况。

## Impact

- `UgreenConnectHost/message_pump.go`
- `UgreenConnectHost/policy_rules.go`
- 控制面 `message pull` / `message confirm` 日志
- 与策略消息相关的测试与运行态可观测性
