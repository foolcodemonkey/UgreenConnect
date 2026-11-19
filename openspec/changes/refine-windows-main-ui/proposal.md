## Why

当前 Windows 主界面已经具备完整导航和核心页面，但从最近截图看，整体还停留在“可用”阶段，距离稳定、精致、统一的桌面客户端体验还有差距。

主要问题：

- 顶部导航选中态不够明显，用户不容易一眼确认当前页面。
- 密码管理页输入框仍偏默认浅色，和深色主界面割裂。
- 联系我们、密码管理、设置页内容较少，但放在大窗口中显得空，缺少统一内容容器和垂直节奏。
- 网络连接页深色面板视觉重量过大，主按钮内部文字偏小，连接状态表达可以更清楚。
- 设置页存在信息不完整和语义不清的问题，例如版本行右侧为空、语言开关只有单字状态。

目标不是重做视觉系统，而是在现有设计方向上做一轮有边界的 UI polish，让主界面和登录页一样保持克制、统一、可交付。

## Assumptions

- 本 change 只覆盖 Windows `UgreenConnectUI` 主窗口和主界面页面。
- 登录页已有的尺寸和布局优化不纳入本 change，除非发现共享样式需要最小同步。
- 不改变网络连接、密码修改、语言切换、设置跳转等业务行为。
- 不引入新的 UI 框架、第三方控件库或图片资源。
- 仍以当前 800x548 左右窗口尺寸为主要视觉目标，同时避免固定布局在高 DPI 下明显溢出。
- 中英文资源需要保持可用，但本 change 的视觉验收以中文界面截图为主。

## What Changes

### 1. Make navigation state explicit

顶部导航必须提供清晰的 active 状态，使用户能立即识别当前页面。

优化方向：

- 当前页导航项使用更明确的背景、前景色或下划线状态。
- hover / pressed / active 状态保持一致的视觉语言。
- 顶部 Logo、导航、用户区仍保留在同一顶栏，但减少拥挤感。

### 2. Normalize page content layout

主内容页需要共享一致的内容宽度、标题位置、行距和控件节奏。

目标页面：

- 网络连接页
- 密码管理页
- 联系我们页
- 设置页

优化方向：

- 页面标题与内容区对齐规则一致。
- 内容较少的页面使用稳定内容容器或固定内容宽度，避免漂浮在空白中。
- 页面之间的上边距、行间距和控件高度使用统一尺度。

### 3. Align password management with the dark theme

密码管理页目前最割裂，必须优先统一输入框和按钮风格。

要求：

- 输入框背景、圆角、文字色、placeholder 色与登录页/设置页深色体系一致。
- 输入框不应使用浅灰默认外观。
- 提交按钮保持主操作风格，并与输入框宽度一致。
- 错误、成功、加载状态不得破坏布局稳定性。

### 4. Improve network connection visual hierarchy

网络连接页应让“连接状态”和“主操作”更明确。

优化方向：

- 降低大深色面板的压迫感，或让内容在面板内更有结构。
- 放大连接按钮内部文字，确保主操作可读。
- 连接状态、时长、方向信息之间形成清楚层级。
- 保持现有圆形连接按钮作为品牌化主控件，不重做交互模型。

### 5. Complete settings information states

设置页应避免看起来像未加载完成。

要求：

- 版本行右侧必须显示版本值、加载中、或失败提示。
- 语言切换状态必须更明确，不只依赖单字“中”。
- 协议、隐私、关于我们等可点击项仍保持清楚的右箭头导航语义。

## Impact

- `UgreenConnectUI/MainWindow.xaml`
- `UgreenConnectUI/MainWindow.xaml.cs`
- `UgreenConnectUI/Pages/ConnectionPage.xaml`
- `UgreenConnectUI/Pages/PasswordPage.xaml`
- `UgreenConnectUI/Pages/PasswordPage.xaml.cs`
- `UgreenConnectUI/Pages/ContactPage.xaml`
- `UgreenConnectUI/Pages/SettingsPage.xaml`
- `UgreenConnectUI/Pages/SettingsPage.xaml.cs`
- `UgreenConnectUI/Strings/zh-CN/Resources.resw`
- `UgreenConnectUI/Strings/en-US/Resources.resw`
- UI Release build and screenshot/manual verification

## Non-goals

- 不修改 Host API、连接协议、密码修改接口或设置持久化模型。
- 不重做应用导航架构。
- 不改变主窗口整体尺寸策略，除非现有尺寸无法承载优化后的布局。
- 不新增营销式介绍页、帮助文案或大段功能说明。
- 不引入新的品牌色系统，继续使用当前蓝色深色视觉基调。
