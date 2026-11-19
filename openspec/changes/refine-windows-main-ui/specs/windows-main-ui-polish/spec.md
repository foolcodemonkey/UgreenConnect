### Summary

Windows UgreenConnect 主界面需要完成一轮有边界的 UI polish，使网络连接、密码管理、联系我们和设置页面在顶栏导航、内容布局、控件主题、信息状态和视觉层级上保持一致、清晰、可交付。

### Requirements

#### R1. Main navigation MUST show a clear active state

当用户位于任一主界面页面时：

- 当前页面对应的导航项 MUST 有明确 active 状态
- active 状态 MUST 比 inactive 和 hover 状态更醒目
- active 状态 MUST NOT 改变导航项尺寸或导致顶栏布局跳动

#### R2. Page layout rhythm MUST be consistent across main pages

网络连接、密码管理、联系我们和设置页面：

- MUST 使用一致的内容宽度规则或明确的页面级宽度规则
- MUST 使用一致的标题和内容垂直节奏
- MUST NOT 让少量内容无组织地漂浮在大面积空白中
- MUST NOT 出现控件重叠、文本截断到不可理解、或按钮文字溢出

#### R3. Password management MUST match the dark theme

密码管理页：

- MUST NOT 使用浅灰默认输入框外观
- MUST 使用与主界面一致的深色输入框背景、浅色文字和合理 placeholder 颜色
- MUST 保持三个密码输入框尺寸一致
- MUST 保持提交按钮为清晰主操作
- MUST 为错误、成功、加载状态保留稳定展示空间

#### R4. Connection page MUST emphasize status and primary action

网络连接页：

- MUST 保持连接按钮作为主要操作入口
- MUST 保证连接按钮内文字可读
- MUST 清楚表达连接状态、连接时长和方向信息
- MUST NOT 因状态变化导致主按钮、计时器或状态文本位置明显跳动

#### R5. Settings page MUST avoid incomplete-looking rows

设置页：

- Version row MUST show a version value, loading state, or failure message
- Language row MUST convey the selected language clearly
- Navigable rows MUST keep consistent right-arrow affordance
- Settings rows MUST keep consistent height, padding, and text alignment

#### R6. Contact page MUST present contact data as a coherent content group

联系我们页：

- MUST keep phone and email rows visually grouped under the page title
- MUST align labels and values consistently
- MUST keep row backgrounds, height, and corner radius consistent with the main UI list style

#### R7. Localization MUST remain complete for visible text changes

如果本 change 增加或修改任何可见文案：

- `zh-CN` resource MUST be updated
- `en-US` resource MUST be updated
- UI MUST remain understandable in both languages

### Scenarios

#### Scenario: User switches between main pages

- **GIVEN** the user is logged in and viewing the main shell
- **WHEN** the user opens Network, Password, Contact, or Settings
- **THEN** the matching navigation item MUST be visibly active
- **AND** the previous navigation item MUST return to inactive state
- **AND** the top bar MUST not resize or shift

#### Scenario: User opens Password Management

- **GIVEN** the user opens Password Management
- **THEN** all password inputs MUST use the dark themed input style
- **AND** the submit button MUST align with the input width
- **AND** validation or API messages MUST appear without moving the form unexpectedly

#### Scenario: User opens Settings

- **GIVEN** the user opens Settings
- **THEN** the version row MUST not appear blank
- **AND** the language state MUST be clear
- **AND** navigable rows MUST show consistent arrow affordances

#### Scenario: User opens Network Connection

- **GIVEN** the user opens Network Connection
- **THEN** the current connection state and timer MUST be legible
- **AND** the circular connection button MUST remain visually dominant
- **AND** the button label MUST be readable at the target window size

#### Scenario: User opens Contact Us

- **GIVEN** the user opens Contact Us
- **THEN** phone and email MUST appear as a stable grouped block
- **AND** labels and values MUST be aligned consistently

#### Scenario: App runs in English

- **GIVEN** the app language is English
- **WHEN** the user opens the polished main pages
- **THEN** visible labels MUST not obviously overflow their controls
- **AND** page meaning MUST remain equivalent to the Chinese UI
