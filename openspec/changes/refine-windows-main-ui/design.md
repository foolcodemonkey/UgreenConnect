## Current State

根据截图和当前 XAML 结构，Windows 主界面由 `MainWindow` 提供顶部导航与用户区，通过 `Frame` 承载以下页面：

- `ConnectionPage`: 网络连接主操作页
- `PasswordPage`: 密码管理页
- `ContactPage`: 联系我们页
- `SettingsPage`: 设置页

现有实现已经有基本色彩和布局，但页面之间缺少一套共享的视觉规则：

- 顶栏导航按钮状态依赖轻微颜色变化，active 状态不够强。
- `PasswordPage` 控件外观和深色应用主题不一致。
- `ContactPage` 与 `SettingsPage` 都使用小宽度内容，但标题和内容节奏不完全统一。
- `ConnectionPage` 的主内容面板过大，内部内容集中，周围留白显得重。
- 设置页部分信息状态不完整，降低完成度。

## Design

### 1. Define a main shell visual baseline

主界面继续保持深蓝桌面客户端风格，但需要建立最小共享规则：

- 页面主内容最大宽度：优先使用 292px / 320px / 360px 等现有尺度，不引入零散宽度。
- 行高：表单输入、设置项、联系项优先使用 36px 或 40px。
- 圆角：输入框、列表项、按钮保持 8px 左右，不继续扩大圆角。
- 主色：主操作继续使用蓝色；普通容器使用半透明深蓝。
- 文本层级：标题 16-28px 按页面场景使用；表单内文字避免过大。

这些规则可以先通过局部 `Page.Resources` 实现；如果后续重复明显，再抽到共享资源。

### 2. Navigation active state

`MainWindow` 当前已经有 `ApplyNavButtonState(...)`。本 change 应在该路径上增强视觉，不改变导航逻辑。

建议：

- Active: 背景使用半透明蓝色块或细下划线，文字更亮。
- Inactive: 保持透明或弱背景。
- Hover: 使用比 inactive 更亮、比 active 更弱的背景。
- Pressed: 与 active 接近但不要造成位置跳动。

约束：

- 不新增可点击区域之外的装饰元素。
- 不改变导航项顺序。
- 不让 Logo 或用户区被 active 状态挤压。

### 3. Password management page

密码管理页应成为第一优先级，因为它和当前主题割裂最明显。

实现方向：

- 在 `PasswordPage.xaml` 添加页面级 PasswordBox / Button 样式，或复用已有局部样式模式。
- 三个 PasswordBox 宽度统一，背景改为深色半透明，文字与 placeholder 采用浅色。
- 保持 `PasswordRevealMode` 与输入体验合理。
- 消息区固定高度，成功、错误、loading 都不改变页面整体高度。
- 提交按钮维持主蓝色，但高度、圆角、字号与登录页/设置页保持一致。

### 4. Contact and settings page layout

这两个页面内容较少，优化重点是“统一和完成度”，不是增加无意义内容。

Contact:

- 标题与两条联系信息形成一组明确内容块。
- 联系项宽度、高度、背景与设置页列表项一致或接近。
- 电话、邮箱的 label/value 对齐应稳定，避免 value 看起来漂浮。

Settings:

- 保持当前列表式结构。
- 版本行右侧必须有可见状态。
- 语言切换建议显示明确文案，例如中文/English，而不是只显示“中”。
- 可点击项右侧箭头保持统一位置和颜色。

### 5. Connection page visual hierarchy

连接页是主操作页，应优先让状态和按钮可读。

实现方向：

- 保留圆形连接按钮。
- 连接按钮内部文字字号不应小到难读；优先放大到 12-13px 或使用两行稳定排版。
- 时长数字保持主视觉，但和顶部方向/状态信息拉开层级。
- 如果保留大面板，面板内内容应更紧凑且居中，避免四周空旷。
- 如果调整面板尺寸，必须保证不同连接状态下无跳动。

### 6. Resource and localization handling

若增加或调整可见文案：

- `zh-CN` 和 `en-US` 资源必须同步。
- 不要把状态语义硬编码在 XAML/C# 中，除非现有页面已经采用硬编码且本 change 不扩大范围。
- 版本加载失败等状态保留既有本地化键或新增清晰键。

## Implementation Order

1. Baseline audit: 截图与 XAML 对照，记录每页关键尺寸。
2. Navigation active state: 先统一顶部状态，确保页面切换识别清楚。
3. Password page theme alignment: 修复最明显的主题割裂。
4. Shared page rhythm: 调整 Contact / Settings 的宽度、行距、标题位置。
5. Connection page hierarchy: 微调面板、主按钮文字和状态层级。
6. Resource completion: 补齐版本、语言状态等必要文案。
7. Build and manual screenshot verification.

## Risks

| Risk | Mitigation |
|---|---|
| 视觉优化改动过散，影响范围失控 | 按页面分批提交，先导航和密码页，再其他页面 |
| XAML 样式重复增加维护成本 | 先局部复用现有模式；重复稳定后再抽共享资源 |
| 高 DPI 或英文文案导致溢出 | 固定关键控件高度，给文本设置合理宽度和截断/换行策略 |
| active/hover 状态影响点击区域 | 只改视觉属性，不改导航事件与布局尺寸 |
| 版本/语言状态涉及运行时数据 | 保持 best-effort 展示，不改变设置持久化行为 |

## Verification

- `dotnet build UgreenConnectUI\UgreenConnect.csproj -c Release -p:Platform=x64`
- 手动打开 Windows 客户端，逐页截图：
  - 网络连接
  - 密码管理
  - 联系我们
  - 设置
- 验证顶部导航 active 状态随页面切换同步变化。
- 验证密码管理页输入框不再出现浅灰默认样式。
- 验证设置页版本行不为空白。
- 验证中文和英文界面无明显文本溢出。
