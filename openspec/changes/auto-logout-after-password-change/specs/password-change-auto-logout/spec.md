### Summary

Windows UgreenConnect 在密码修改成功后，必须立即结束当前登录态并回到登录页，要求用户使用新密码重新登录。

### Requirements

#### R1. Password change success MUST trigger re-authentication

当 `PasswordPage` 调用 `/api/password` 且返回业务 `code == 0` 时：

- UI MUST treat the current session as no longer usable
- UI MUST leave the password management page
- UI MUST return to the login shell
- UI MUST require the user to login again before accessing main pages

#### R2. Password change failure MUST NOT logout

当 `/api/password` 返回非 0、请求失败、字段为空、或两次新密码不一致时：

- UI MUST stay on the password management page
- UI MUST display the validation/API error
- UI MUST NOT clear the current session solely because of that failed attempt

#### R3. Post-change logout MUST reuse logout cleanup

密码修改成功后的退出登录 MUST reuse the same cleanup responsibilities as normal logout:

- call Host logout when possible
- clear local logged-in state
- clear current account data
- disconnect active connection on a best-effort basis
- navigate to the login shell

#### R4. Cleanup failure MUST NOT block login redirection

如果密码修改已经成功，但后续 logout 或 disconnect cleanup 失败：

- UI MUST still return to the login shell
- UI MUST leave `AppState.IsLoggedIn == false`
- UI SHOULD log cleanup failure for diagnostics
- UI MUST NOT keep the user in the main shell because cleanup failed

#### R5. Login page MUST explain why re-login is required

改密成功并自动回到登录页后，登录页 MUST show a visible one-shot notice explaining that the password was changed and the user must login again.

该提示：

- MUST NOT be stored as a generic host error
- SHOULD clear when the user starts a new login attempt or after it has been consumed

#### R6. Password inputs MUST be cleared after successful change

密码修改成功后，UI MUST clear old/new/confirm password inputs before leaving the password page or disposing the page state.

### Scenarios

#### Scenario: Password change succeeds

- **GIVEN** the user is logged in and opens Password Management
- **WHEN** the user submits valid old/new/confirm passwords
- **AND** `/api/password` returns `code == 0`
- **THEN** UI MUST clear the password fields
- **AND** UI MUST perform password-change logout cleanup
- **AND** UI MUST navigate to the login page
- **AND** the login page MUST show a re-login notice

#### Scenario: Password change fails with API error

- **GIVEN** the user is logged in and opens Password Management
- **WHEN** `/api/password` returns non-zero business code
- **THEN** UI MUST display the API message or default failure message
- **AND** UI MUST remain logged in
- **AND** UI MUST stay on Password Management

#### Scenario: Logout cleanup fails after password change success

- **GIVEN** `/api/password` has already returned `code == 0`
- **WHEN** `/api/logout` or disconnect cleanup fails
- **THEN** UI MUST log the cleanup failure
- **AND** UI MUST still clear local logged-in state
- **AND** UI MUST still navigate to the login page

#### Scenario: User manually logs out

- **WHEN** the user clicks the existing logout button
- **THEN** the existing confirmation dialog behavior MUST remain unchanged
