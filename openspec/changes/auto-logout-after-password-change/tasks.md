## 1. Baseline Audit

- [x] 1.1 确认 Windows `PasswordPage` 当前成功后只显示 `Password.Success`
- [x] 1.2 确认 `MainWindow.ConfirmAndLogoutAsync()` 的 logout + disconnect + navigate 现有行为
- [x] 1.3 确认 `LoginPage` 当前不能可靠通过 `LastError` 展示改密成功后的重新登录提示

## 2. Logout Orchestration

- [x] 2.1 从 `ConfirmAndLogoutAsync()` 抽出可复用的 logout 编排方法
- [x] 2.2 保留手动退出登录确认弹窗行为不变
- [x] 2.3 增加无需确认的系统驱动 logout 路径，用于改密成功
- [x] 2.4 确保 password-change logout 在 cleanup 失败时仍切回登录页
- [x] 2.5 cleanup 失败时记录 warning，不覆盖“密码已修改，请重新登录”的主提示

## 3. Login Notice

- [x] 3.1 增加一次性登录页提示状态或等价机制
- [x] 3.2 登录页优先展示改密成功后的重新登录提示
- [x] 3.3 用户开始下一次登录时清空该提示
- [x] 3.4 补中英文资源 key

## 4. Password Page Wiring

- [x] 4.1 `PasswordPage` 在 `response.Code == 0` 后清空三个密码框
- [x] 4.2 调用系统驱动 logout 路径并跳转登录页
- [x] 4.3 改密失败、字段为空、新密码不一致时保持原行为
- [x] 4.4 提交期间保持 BusyRing / submit 状态一致，避免重复提交

## 5. Validation

- [x] 5.1 `dotnet build UgreenConnectUI\UgreenConnect.sln --no-restore -p:Platform=x64 -c Release`
- [ ] 5.2 手动验证：改密成功后自动回登录页
- [ ] 5.3 手动验证：登录页显示“密码已修改，请使用新密码重新登录”
- [ ] 5.4 手动验证：改密失败不会退出登录
- [ ] 5.5 手动验证：连接状态下改密成功会触发退出/断开清理

## Notes

- 2026-07-06: UI Release build passed. Remaining validation items require a real logged-in app session and password-change API response.
