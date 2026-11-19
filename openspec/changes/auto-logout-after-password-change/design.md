## Current State

Windows 当前链路：

1. `PasswordPage.Submit_Click`
2. 调用 `HostApi.ChangePasswordAsync()`
3. 如果 `response.Code == 0`，只设置 `MessageBlock.Text = Password.Success`

退出登录当前链路：

1. `MainWindow.ConfirmAndLogoutAsync()`
2. 弹确认框
3. `AuthService.LogoutAsync()`
4. `HostApi.DisconnectAsync()` best-effort
5. `NavigateTo("login")`

登录 shell 切换当前由 `AppState.IsLoggedIn` 驱动；当变为 `false` 时，`MainWindow` 会应用登录界面。

## Design

### 1. Add a no-confirm logout path for system-driven logout

在 `MainWindow` 中抽出一个可复用的登出编排方法，例如：

```csharp
public async Task LogoutAndNavigateToLoginAsync(
    bool requireConfirmation,
    string? loginNotice = null,
    bool forceLocalLogout = false)
```

手动退出继续传 `requireConfirmation: true`。

密码修改成功传：

- `requireConfirmation: false`
- `loginNotice: LocalizedStrings.Get("Password.ChangeSucceededLoginRequired")`
- `forceLocalLogout: true`

名称不强制，但语义必须清晰：密码修改成功后的退出登录不再走确认框。

### 2. Keep logout cleanup best-effort after password change success

密码已经修改成功后：

- SHOULD call `AuthService.LogoutAsync()` so Host 和云端有机会正常清 session
- SHOULD call `HostApi.DisconnectAsync()` 清理当前连接
- MUST set local UI auth state to logged out even if cleanup returns an error
- MUST navigate to login shell
- SHOULD log cleanup failure for diagnostics

这样用户体验以“必须重新登录”为准，清理失败不把用户卡在密码页。

### 3. Use a one-shot login notice, not `LastError`

`AppState.LastError` 当前同时服务 Host 启动/错误展示，并且 `LoginPage.RefreshServiceStartupMessage()` 在 `HostReady == true` 时会优先清空消息。

因此不要把“密码已修改，请重新登录”塞进 `LastError`。

建议增加一个一次性登录页提示，例如：

```csharp
AppState.LoginNotice
```

登录页加载或状态刷新时优先显示该 notice；用户开始登录或 notice 被展示后可以清空。

### 4. PasswordPage should delegate shell navigation to MainWindow

`PasswordPage` 不应直接拼装主窗口状态。成功后应调用：

```csharp
var mainWindow = App.CurrentApp.GetMainWindow();
await mainWindow.LogoutAndNavigateToLoginAsync(...);
```

如果 `MainWindow` 不存在，页面仍应至少：

- 清本地登录态
- 记录可诊断错误日志

### 5. Clear password inputs after success

改密成功后离开页面前，应清空三个 `PasswordBox`，避免页面对象残留明文输入。

## Failure Semantics

| 场景 | 预期 |
|---|---|
| `/api/password` 返回 `code == 0` | 自动退出并回登录页 |
| `/api/password` 返回非 0 | 停留密码页，显示接口 message 或默认失败 |
| `/api/logout` 失败 | 记录日志，仍回登录页 |
| `DisconnectAsync()` 失败 | 记录日志，仍回登录页 |
| `MainWindow` 获取失败 | 清本地登录态并记录错误，避免继续误导用户 |

## Verification

- 改密成功后，窗口切回登录尺寸与登录页。
- 登录页显示“密码已修改，请使用新密码重新登录”。
- 改密成功后 `AppState.IsLoggedIn == false`，`AppState.Account == null`。
- 如果改密前处于连接状态，退出后连接清理至少被调用一次；失败只记录 warning。
- 改密失败不触发退出登录。
