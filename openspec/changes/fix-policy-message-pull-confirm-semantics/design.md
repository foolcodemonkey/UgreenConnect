## Context

当前 `UgreenConnectHost` 的 `messagePumpLoop()` 通过 `handlePulledMessage()` 的 `(bool, string)` 返回值决定是否向 `/msg/v1/message/confirm` 回：

- `code=0`
- 或 `code=1`

这套接口过于粗糙，存在两个问题：

1. 它把“消息处理失败”和“消息处理成功但结果为空/无变化”混成了同一个 `false`
2. 它把 `policy rules empty` 直接映射成失败态 confirm

在策略类消息中，这会造成错误语义：

- 服务端成功下发空策略
- 客户端成功拉取、成功解析、成功识别
- 但因为最终规则数为 0，就回 `code=1`

这不符合控制面协议的自然语义。

## Goals / Non-Goals

**Goals**

- 为 `message pull` 结果建立清晰分类
- 明确空策略与 no-op 的 confirm 成功语义
- 收敛策略消息的失败边界，只在真实错误时回失败态
- 为后续日志、测试和服务端统计提供稳定语义

**Non-Goals**

- 本 change 不修改服务端接口字段定义
- 本 change 不要求新增额外 confirm endpoint
- 本 change 不改变 long-poll 无消息时“跳过 confirm”的现有策略
- 本 change 不在第一阶段重做所有 policy 解码器，只先收敛结果语义

## Decisions

### 1. Introduce an explicit policy message outcome model

`handlePulledMessage()` 不应继续只返回 `(bool, string)`，而应改为表达明确结果分类的语义对象，例如：

```go
type ctrlMessageOutcome struct {
    Confirm    bool
    Success    bool
    Code       string
    Message    string
    ResultType string
}
```

第一阶段不强制字段名必须与上例完全一致，但实现必须具备以下能力：

- 区分是否需要 confirm
- 区分成功/失败
- 区分成功但为空、成功但无变化、成功且已更新
- 生成明确的 confirm message

### 2. Long-poll empty remains a non-confirm path

当 `/msg/v1/message/pull` 返回空 `data` 或 `null` 时：

- Host 继续视为 long-poll 成功
- 因为没有 `uuid`，不发送 confirm
- 该路径记为 `pull empty`

这条路径保持现有行为，不属于错误。

### 3. UUID-bearing empty policy messages MUST confirm success

对于带 `uuid` 的策略类消息：

- `BLACK_WHITE`
- `HOSTNAME`
- `IP_GROUP`
- `PORT_GROUP`

如果满足以下任一条件：

- payload 本身为空策略
- 解码后规则集为空，但这与原始 payload 语义一致
- 本地状态已是最新，因此应用结果为 no-op

则 Host 必须回成功态 confirm：

- `code=0`
- `message=ok`

第一阶段统一使用 `ok` 作为默认成功消息，避免继续把空策略误解释为失败。

### 4. Only real processing errors may confirm failure

只有以下情况允许回失败态 confirm：

- 从消息中的 `pkg` 拉取策略包失败
- 包体解压、解析、JSON 解码失败
- payload 非法且无法识别
- 本地应用策略、写运行态、触发重渲染等步骤发生真实错误

这些场景下才允许：

- `code=1`
- `message=<真实错误原因>`

### 5. Empty and unchanged are both successful no-op outcomes

以下两类都归为成功：

- `policy empty`
- `policy unchanged`

差异只体现在本地日志/调试分类，不体现在 confirm 失败码上。

建议运行态日志新增或规范以下分类：

- `policy pull outcome: empty`
- `policy pull outcome: unchanged`
- `policy pull outcome: updated`
- `policy pull outcome: failed`

### 6. Config pull semantics must follow the same rule

策略消息的配置拉取链路，包括：

- 直接从 `message.content.body.json` 解包
- 从 `pkg.path` 下载并解压 package
- 从 archive 中提取 manifest 和引用文件

都必须遵循同一语义：

- “抓到了但为空”是成功
- “抓到了但无变化”是成功
- “没抓到/解不开/应用失败”才是失败

不能再把“没有可生成规则”直接提升为协议失败。

## Result Mapping

建议第一阶段把结果统一映射为：

- `pull empty`
  - 不 confirm
- `policy empty`
  - confirm `code=0, message=ok`
- `policy unchanged`
  - confirm `code=0, message=ok`
- `policy updated`
  - confirm `code=0, message=ok`
- `policy fetch/decode/apply failed`
  - confirm `code=1, message=<error>`

## Implementation Notes

### `message_pump.go`

- 将 `handlePulledMessage()` 的结果从 `(bool, string)` 收敛为显式 outcome
- 调整 `messagePumpLoop()` 中 `confirm` 生成逻辑，改为按 outcome 决定 `code/message`
- 清理 `policy-empty -> false` 的现有逻辑

### `policy_rules.go`

- 保持现有规则解码器主体不变
- 明确 `rules.empty()` 的语义仅表示“没有规则生成”，不再默认表示失败
- 若 `accApplyResult`、`dnsChanged`、`policyChanged` 任一成功，也应归入成功态

### Logging

- 为策略类消息补结果分类日志
- 日志必须能看出：
  - 拉取是否成功
  - payload 是否为空
  - 是否只是 unchanged
  - 是否发生真实错误

## Risks

### 1. Service-side assumptions may already rely on the wrong failure signal

如果服务端当前已经把 `black_white-policy-empty` 当成某种特殊信号，本 change 会改变其观测结果。

但从协议语义上，这种依赖本身就是建立在错误口径上，应被修正。

### 2. Existing logs may lose coarse failure visibility

把空策略从失败改为成功后，表面上的失败计数会下降。

因此必须补结果分类日志，避免“成功”掩盖真实无变化场景。

### 3. Other policy message types may have the same bug

`BLACK_WHITE` 不是唯一风险点，`HOSTNAME`、`IP_GROUP`、`PORT_GROUP` 也可能出现空/no-op 语义。

因此本 change 明确覆盖所有策略类消息，而不是只修单个分支。
