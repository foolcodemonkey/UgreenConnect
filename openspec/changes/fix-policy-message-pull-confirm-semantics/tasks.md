## 1. OpenSpec Baseline

- [ ] 1.1 确认本 change 只覆盖 `message pull -> policy decode -> confirm` 结果语义，不扩大到其他业务 API
- [ ] 1.2 明确策略类消息范围：`BLACK_WHITE`、`HOSTNAME`、`IP_GROUP`、`PORT_GROUP`
- [ ] 1.3 记录 long-poll 空消息与带 `uuid` 空策略消息的不同处理口径

## 2. Outcome Semantics

- [ ] 2.1 将 `handlePulledMessage()` 的结果语义从二值成功/失败改为显式 outcome 分类
- [ ] 2.2 定义 `pull empty`、`policy empty`、`policy unchanged`、`policy updated`、`policy failed` 五类结果
- [ ] 2.3 规定 `policy empty` 与 `policy unchanged` 都必须映射为 confirm 成功态
- [ ] 2.4 规定仅真实抓取、解码、应用失败才允许回 confirm 失败态

## 3. Confirm Mapping

- [ ] 3.1 收敛 `/msg/v1/message/confirm` 成功态：`code=0`
- [ ] 3.2 收敛策略类 no-op/empty/updated 的默认成功消息：`message=ok`
- [ ] 3.3 保持 long-poll 空消息无 `uuid` 时不 confirm
- [ ] 3.4 清理当前 `black_white-policy-empty -> code=1` 的错误语义

## 4. Config Pull Path

- [ ] 4.1 审查 `fetchPolicyPayloadFromMessage()` 直接 payload、package 下载、tar 解包三条路径的结果分类
- [ ] 4.2 确认“抓取成功但无有效规则”不再被提升为协议失败
- [ ] 4.3 确认“payload 非法/抓包失败/应用失败”仍然回失败态 confirm

## 5. Observability

- [ ] 5.1 为策略消息补结果分类日志，至少覆盖 empty/unchanged/updated/failed
- [ ] 5.2 确保日志能区分 pull success 与 apply success，避免继续误报

## 6. Validation

- [ ] 6.1 为带 `uuid` 的空 `BLACK_WHITE` 消息补单元测试，确认回 `code=0, message=ok`
- [ ] 6.2 为带 `uuid` 的 unchanged 策略消息补单元测试，确认回 `code=0, message=ok`
- [ ] 6.3 为 package fetch/decode/apply failure 补单元测试，确认回 `code=1`
- [ ] 6.4 为 long-poll 空消息补测试，确认不发送 confirm
