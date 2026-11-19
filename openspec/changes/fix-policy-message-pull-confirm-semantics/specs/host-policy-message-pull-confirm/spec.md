## Capability: host-policy-message-pull-confirm

### Summary

`UgreenConnectHost` 处理控制面策略消息时，必须把“拉取成功”“消息为空”“无变化”“真实失败”区分开，并向 `/msg/v1/message/confirm` 返回稳定且正确的语义。

### Requirements

#### R1. Long-poll empty response MUST NOT be treated as failure

当 `/msg/v1/message/pull` 返回空 `data`、`null` 或无 `uuid` 的空消息时：

- Host 必须将其视为 long-poll 成功
- Host 不得把该结果当作策略失败
- Host 不得发送失败态 confirm

#### R2. Empty policy payload with UUID MUST confirm success

当 Host 收到带 `uuid` 的策略类消息，且该消息本身表示空策略或最终生成的有效规则为空时：

- Host 必须将该消息视为成功处理
- Host 必须发送 `/msg/v1/message/confirm`
- confirm 必须满足：
  - `code=0`
  - `message=ok`

#### R3. Unchanged policy payload with UUID MUST confirm success

当 Host 收到带 `uuid` 的策略类消息，且该消息被成功识别，但最终对本地运行态不产生变化时：

- Host 必须将该消息视为成功处理
- Host 必须发送成功态 confirm
- confirm 必须满足：
  - `code=0`
  - `message=ok`

#### R4. Only real processing failures may confirm failure

只有以下情况才允许 Host 发送失败态 confirm：

- policy package 拉取失败
- archive / json 解码失败
- payload 结构非法且无法识别
- 规则应用或运行态更新发生真实错误

在这些场景下，confirm 才允许满足：

- `code=1`
- `message=<error reason>`

#### R5. Policy message result classification MUST be observable

Host 对策略类消息的处理结果必须可观测，至少能区分：

- `pull empty`
- `policy empty`
- `policy unchanged`
- `policy updated`
- `policy failed`

### Scenarios

#### Scenario: Long-poll returns no message

- **WHEN** `/msg/v1/message/pull` 返回空 `data` 或 `null`
- **THEN** Host MUST treat the pull as successful and MUST NOT send a failure confirm

#### Scenario: BLACK_WHITE payload is empty but valid

- **WHEN** Host receives a `BLACK_WHITE` message with `uuid`, and the decoded effective policy is empty but valid
- **THEN** Host MUST confirm success with `code=0` and `message=ok`

#### Scenario: Policy payload is unchanged

- **WHEN** Host receives a policy message with `uuid`, and applying it produces no runtime change
- **THEN** Host MUST confirm success with `code=0` and `message=ok`

#### Scenario: Policy package fetch fails

- **WHEN** Host receives a policy message with `uuid`, but fetching or decoding the package fails
- **THEN** Host MUST confirm failure with `code=1` and a real error message
