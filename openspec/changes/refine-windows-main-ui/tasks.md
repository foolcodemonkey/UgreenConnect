## 1. Baseline Audit

- [x] 1.1 对照当前截图和 XAML，记录主窗口、顶栏、内容区、各页面主要控件尺寸
- [x] 1.2 确认 `MainWindow.ApplyNavButtonState(...)` 当前 active/hover/pressed 实现
- [x] 1.3 确认 `PasswordPage` 当前输入框是否使用默认主题样式
- [x] 1.4 确认 `SettingsPage` 版本和语言状态的数据来源

## 2. Navigation Polish

- [x] 2.1 增强当前页面导航项 active 状态
- [x] 2.2 保持 inactive / hover / pressed 状态不造成布局跳动
- [x] 2.3 验证网络连接、密码管理、联系我们、设置之间切换时 active 状态正确同步

## 3. Password Management Theme Alignment

- [x] 3.1 为 `PasswordPage` 定义深色主题输入框样式
- [x] 3.2 统一三个密码输入框的宽度、高度、圆角、背景和前景
- [x] 3.3 统一提交按钮与主界面主操作按钮风格
- [x] 3.4 固定错误/成功/loading 消息区高度，避免状态变化导致页面跳动
- [x] 3.5 验证字段为空、新密码不一致、接口失败、接口成功的提示状态

## 4. Secondary Page Rhythm

- [x] 4.1 统一 `ContactPage` 标题、内容宽度和联系项行高
- [x] 4.2 统一 `SettingsPage` 标题、内容宽度和列表项行高
- [x] 4.3 确保联系项、设置项的 label/value 对齐稳定
- [x] 4.4 保持内容少的页面不出现明显漂浮感或大片无组织空白

## 5. Settings Completion

- [x] 5.1 版本行右侧展示版本值、加载中或失败提示
- [x] 5.2 语言开关显示明确状态文案，例如中文 / English
- [x] 5.3 协议、隐私、关于我们行保持统一箭头和可点击反馈
- [x] 5.4 同步更新 `zh-CN` 与 `en-US` 资源

## 6. Connection Page Hierarchy

- [x] 6.1 调整连接页主面板或内部布局，降低空旷感
- [x] 6.2 放大连接按钮内部文字或改成更稳定的两行排版
- [x] 6.3 明确连接状态、方向、计时器、主按钮之间的视觉层级
- [x] 6.4 验证未连接、连接中、已连接、断开失败等状态不发生控件重叠

## 7. Validation

- [x] 7.1 `dotnet build UgreenConnectUI\UgreenConnect.csproj -c Release -p:Platform=x64`
- [ ] 7.2 手动截图验证网络连接页
- [ ] 7.3 手动截图验证密码管理页
- [ ] 7.4 手动截图验证联系我们页
- [ ] 7.5 手动截图验证设置页
- [ ] 7.6 手动验证中文界面无明显溢出、重叠、默认控件样式残留
- [ ] 7.7 手动验证英文界面关键文案无明显溢出

## Notes

- 2026-07-09: 本 OpenSpec 基于当前四张主界面截图和现有 `UgreenConnectUI` 页面结构创建。
- 2026-07-09: 已完成首轮 Windows 主界面 UI polish，Release x64 构建通过；截图与英文界面手动验收仍待执行。
