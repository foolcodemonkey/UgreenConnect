## Why

当前 Windows `PasswordPage` 在 `/api/password` 返回 `code == 0` 后，只在当前页显示“密码修改成功，建议重新登录。”，用户仍停留在已登录主界面。

这和新的产品要求不一致：密码修改成功后，当前登录态应立即失效，用户必须回到登录页并使用新密码重新登录。

现状风险：

- 用户改密成功后仍能继续停留在主界面，容易误以为旧 session 仍是长期有效状态。
- 如果用户当时处于连接状态，只做页面提示不会触发退出登录清理链，连接/账号状态容易不一致。
- 下次心跳或 token 刷新才发现 session 变化，反馈滞后。

## Assumptions

- 本 change 先覆盖 Windows `UgreenConnectUI` 的密码管理页。
- 成功判定只以本地 Host `/api/password` 返回业务 `code == 0` 为准。
- 改密成功后的退出登录不需要二次确认。
- 改密失败、字段缺失、新密码不一致等场景仍停留在密码页并显示原有错误。
- 登录密码加密、记住密码、登录页 PasswordBox 不属于本 change。

## What Changes

### 1. Password change success becomes a forced re-authentication event

当密码修改接口返回 `code == 0` 后，UI 必须立即进入“需要重新登录”的流程，而不是继续停留在密码页。

用户可见结果：

- 当前主界面退出
- 回到登录页
- 登录页显示“密码已修改，请使用新密码重新登录”或等价提示

### 2. Reuse logout cleanup instead of only toggling UI state

密码修改成功后必须复用现有退出登录清理链：

- 调用 Host `/api/logout` 或等价本地登出入口
- 清空 `AppState.IsLoggedIn` 与当前账号信息
- best-effort 断开当前连接
- 切回 login shell

不得只调用 `NavigateTo("login")`，也不得只隐藏密码页。

### 3. Logout cleanup failure must not keep the user in the main shell

改密已经成功时，后续 logout / disconnect 清理如果失败，不应阻止用户回到登录页。

要求：

- UI MUST return to login shell after password change success
- cleanup failure SHOULD be logged
- 用户提示可以保留为“密码已修改，请重新登录”，不要用 cleanup warning 覆盖主结果

### 4. Do not apply manual logout confirmation

手动退出登录保留确认弹窗。

密码修改成功后的退出登录是安全收敛流程，不弹二次确认，不让用户选择继续保持登录。

## Impact

- `UgreenConnectUI/Pages/PasswordPage.xaml.cs`
- `UgreenConnectUI/MainWindow.xaml.cs`
- `UgreenConnectUI/Infrastructure/AppState.cs` 或等价的一次性登录页提示机制
- `UgreenConnectUI/Pages/LoginPage.xaml.cs`
- `UgreenConnectUI/Strings/zh-CN/Resources.resw`
- `UgreenConnectUI/Strings/en-US/Resources.resw`
- UI build / manual smoke test

## Non-goals

- 不修改 `/api/password` 的字段、加密方式或 Host 转发逻辑。
- 不修改登录页密码保存/记住密码逻辑。
- 不要求 Android 端同步实现，除非后续确认 Android 也存在同等改密入口。
- 不改变普通手动退出登录的确认弹窗交互。
