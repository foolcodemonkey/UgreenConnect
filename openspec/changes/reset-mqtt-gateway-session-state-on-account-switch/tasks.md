## 1. OpenSpec Baseline

- [ ] 1.1 确认本 change 聚焦账号切换 / logout 后 MQTT identity 与 subscription 残留
- [ ] 1.2 明确 supervisor state reset 与 gateway session-state reset 的职责边界
- [ ] 1.3 明确 embedded 与 HTTP gateway 都必须遵循同一 reset 语义

## 2. Gateway Reset Contract

- [ ] 2.1 为 `MqttGateway` 新增显式 `ResetSessionState(ctx)` 能力
- [ ] 2.2 为 embedded gateway 实现 session-state reset
- [ ] 2.3 为 HTTP gateway 实现对应 reset 调用
- [ ] 2.4 为 MQTT compat 暴露 `POST /v1/resetSessionState`

## 3. Logout Wiring

- [ ] 3.1 在 `clearConnectionRuntimeCachesOnLogout()` 中接入 gateway reset
- [ ] 3.2 确保 reset 失败只记录告警，不阻断 logout 主链
- [ ] 3.3 确保 auth session 失效后旧账号 MQTT 状态不再残留到下一次 login

## 4. Reset Scope

- [ ] 4.1 清空 `activeDeviceID` 与 `deviceIDLocked`
- [ ] 4.2 清空 `extraDeviceSubs` 与已订阅 topic 列表
- [ ] 4.3 将 route 状态重置到配置基线
- [ ] 4.4 清空旧账号 session-bound query/device/return-path 缓存

## 5. Validation

- [ ] 5.1 为 logout 后 gateway reset 补单元测试
- [ ] 5.2 为 reset 后重新 `SetIdentity()` / `resubscribe()` 补测试
- [ ] 5.3 验证 `UgreenConnectHost` 测试通过
- [ ] 5.4 检查相关文件诊断错误
