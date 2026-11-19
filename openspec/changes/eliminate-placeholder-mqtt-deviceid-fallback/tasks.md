## 1. Baseline Analysis

- [ ] 1.1 记录 `E123456` 在 Windows/Android 产物中的来源
- [ ] 1.2 记录 `currentDeviceID()` / `cfg.DeviceID` 回退如何把占位值带入运行时
- [ ] 1.3 记录 `inferCloudDeviceID()` 如何在未锁定状态下把旧 clients map 推断成旧 cloud device

## 2. Packaging

- [ ] 2.1 移除 Windows 打包脚本中 `mqtt-gateway.json` 的 `E123456` 默认值
- [ ] 2.2 同步移除 Android 资产中的同类占位 `deviceId`
- [ ] 2.3 确认发布产物不再携带可订阅的 placeholder device ID

## 3. Runtime Identity Semantics

- [ ] 3.1 为 gateway 引入“无 active device identity”的合法状态
- [ ] 3.2 调整 `currentDeviceID()` 语义，避免未锁定时回退到 placeholder
- [ ] 3.3 调整 logout/reset，使其回到中性 no-device 状态

## 4. Subscription and Query Guardrails

- [ ] 4.1 调整 `resubscribe()`，未锁定时不得订阅 `devices/<id>_*`
- [ ] 4.2 调整 `query devices`，未锁定或 placeholder 时不得发送 device-scoped query
- [ ] 4.3 保留公共 topic 订阅能力，但与 device topic 解耦

## 5. Cloud Inference Guardrails

- [ ] 5.1 限制 `inferCloudDeviceID()` 的触发边界，仅允许在有效 session/identity sync 上下文中使用
- [ ] 5.2 确认 logout 后旧 clients map 不会重新激活旧 cloud device

## 6. Validation

- [ ] 6.1 为 logout 后 reconnect 场景补测试，确认不再出现 `devices/E123456_*`
- [ ] 6.2 为 logout 后 stale clients map 场景补测试，确认不再重新订阅旧 cloud device
- [ ] 6.3 为正常 login 后 identity lock 场景补测试，确认仍可订阅正确的新账号 device topic
- [ ] 6.4 验证 Windows 打包产物与 Android 资产都不再含 `E123456`
