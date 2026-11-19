## Why

当前 Windows 安装和启动链路已经完成，安装器能把版本号写入安装包元数据，并以生产环境参数启动 Host 服务。现在需要补齐的是 Windows 安装态契约：安装元数据必须写入 HKLM 注册表，UI 版本显示必须从注册表读取，安装更新必须根据注册表版本做升级/降级判断，同时支持生产/测试环境切换。

现状分析：

- `package-windows-installer.ps1` 从 `version.txt` 递增版本并写入 `installer\version.iss.inc`。
- `installer\UgreenConnect.iss` 使用 `AppVersion/AppVerName/VersionInfoVersion` 生成安装包版本。Inno Setup 会基于这些字段维护 Windows 卸载项中的显示版本，但项目还没有显式 `[Registry]` 段，也没有自有 `UgreenConnect` 注册表键来记录当前安装版本、安装路径或环境。
- `installer\UgreenConnect.iss` 的服务安装参数硬编码生产环境：
  - `-business-api-base-url http://app.v4.oceanbluecloud.com`
  - `-ctrl-api-base-url http://ctrl.v4.oceanbluecloud.com`
  - `-mqtt-gateway-config "{app}\config\mqtt-gateway.json"`
- `UgreenConnectUI\Services\HostBootstrapService.cs` 在服务重装和 detached Host fallback 两条路径中也硬编码同一组生产环境参数。
- `build-all-release-x64.ps1` 会把 `mqtt-gateway.test.json` 和 `mqtt-gateway.prod.json` 放入 release config，但 `package-windows-installer.ps1` 的安装包白名单只拷贝 `mqtt-gateway.json`，测试/生产 profile 没有作为安装态能力暴露。
- Windows UI 设置页不应暴露生产/测试环境切换入口；Host 也不应提供面向 UI 的环境切换 API。

因此，Windows 端需要把环境选择收敛到 HKLM `SelectedEnvironment`：安装器写入默认值，Host 进程启动时读取它。切换由外部修改注册表并重启服务完成，而不是在普通 UI 中暴露按钮。版本显示也必须以 UgreenConnect 自有注册表记录作为唯一安装态来源；安装更新也缺少“禁止降级”的注册表版本门禁。

## Assumptions

- 本 change 只覆盖 Windows 安装元数据、安装更新门禁、Windows UI、Windows Host 服务注册和 Host 本地 API；Android 环境切换不纳入本 change。
- “当前版本号”需要有 UgreenConnect 自有注册表契约，而不只依赖 Inno Setup 的卸载项显示版本。
- UI 设置页显示的版本号必须每次从 UgreenConnect 自有 HKLM 注册表读取，不能继续只依赖远端版本接口或程序集版本。
- 测试环境是默认环境；生产环境只能由显式选择启用，且生产 endpoint 需要单独配置。
- 切换环境需要修改 HKLM `SelectedEnvironment` 后重启 Windows Host 服务；SCM 服务参数不得固化环境名。
- 不在注册表保存 token、密码、MQTT 密码或其他账号级敏感信息。

## What Changes

### 1. Add a Windows install metadata registry contract

安装器必须写入 UgreenConnect 自有注册表键，用于机器级安装状态查询。

建议键：

- `HKLM\Software\UgreenConnect`

建议值：

- `InstallVersion`: 当前安装版本，来自 `{#MyAppVersion}`
- `InstallPath`: 安装目录 `{app}`
- `InstallChannel`: 默认 `stable`，预留后续渠道
- `SelectedEnvironment`: 当前环境，默认 `test`
- `InstalledAtUtc` 或 `UpdatedAtUtc`: 安装/升级写入时间

卸载时应清理 UgreenConnect 自有键；Windows 标准卸载项仍由 Inno Setup 管理。

### 2. Add installer version gate based on HKLM

安装器启动安装或更新前必须读取 `HKLM\Software\UgreenConnect\InstallVersion`。

规则：

- 注册表不存在或 `InstallVersion` 不存在/为空：允许安装。
- 当前安装包版本大于注册表 `InstallVersion`：允许安装/更新。
- 当前安装包版本小于注册表 `InstallVersion`：禁止安装，并提示不能降级。
- 当前安装包版本等于注册表 `InstallVersion`：允许同版本修复/重装，但不得当作升级覆盖用户环境选择。
- 版本比较必须按四段数字语义比较，例如 `1.0.0.10` 大于 `1.0.0.9`，不能按字符串比较。

### 3. UI version display reads registry every time

Windows UI 设置页版本行必须从 `HKLM\Software\UgreenConnect\InstallVersion` 读取当前安装版本。

要求：

- 每次打开设置页或刷新版本行时都重新读取注册表。
- 读取成功时显示注册表版本。
- 注册表缺失或版本值为空时显示明确失败/未安装元数据状态。
- 不再把远端 `/api/version/{app}/{platform}` 的返回值作为“当前客户端安装版本”显示来源。

### 4. Define Windows environment profiles

Windows 端必须有明确的环境 profile 模型，至少包含：

- `production`
- `test`

每个 profile 至少包含：

- `businessApiBaseUrl`
- `ctrlApiBaseUrl`
- `mqttGatewayConfig`
- 可选 `label` / `description` 供 UI 展示

测试环境默认值使用当前地址：`http://app.v4.oceanbluecloud.com`、`http://ctrl.v4.oceanbluecloud.com`、`http://127.0.0.1:18092`，以及 MQTT broker `tls://112.74.102.10:8883`。生产环境地址需要由配置文件或构建参数提供，不能把测试地址标记为生产环境。

### 5. Package profile config files

安装包必须包含切换环境所需的配置：

- `config\mqtt-gateway.prod.json`
- `config\mqtt-gateway.test.json`
- 一个被 Host/UI 共同读取的环境 profile 文件，例如 `config\windows-environments.json`

`config\mqtt-gateway.json` 可以继续作为当前 active MQTT 配置，但必须由选中的 profile 明确生成或选择，避免不清楚它代表生产还是测试。

### 6. Centralize environment resolution

Windows UI 的服务重装路径、detached Host fallback 路径，以及 Inno 安装后的服务安装路径，必须使用同一套环境解析规则，并且不能把环境名固化到服务参数中。

优先级建议：

1. 显式命令行参数或安装器参数，仅用于手工调试或非服务场景
2. UgreenConnect 自有注册表 `SelectedEnvironment`
3. `config\windows-environments.json` 的默认 profile
4. 内置 test fallback

### 7. Do not expose UI or Host API environment switching

设置页不展示当前环境，也不提供生产/测试切换入口。

切换流程只允许通过外部管理动作完成：

- 外部动作写入注册表 `SelectedEnvironment`。
- 重启当前 Host 服务。
- 新 Host 进程启动时读取注册表。
- Host 使用所选 profile 解析 endpoint 和 MQTT 配置。

Host 本地 API 不提供环境查看或切换能力，不得写入 `SelectedEnvironment`、更新服务参数或触发环境切换重启。

### 8. Preserve production safety

默认安装、静默安装、升级安装都必须保持 test，除非用户或安装命令显式选择 production。

切换环境不得影响：

- 用户登录态清理语义
- Host API secret
- Core 配置安全 idle 启动
- 卸载时服务停止与运行态清理
- 安装更新时的版本门禁与降级保护

## Impact

- `installer\UgreenConnect.iss`
- `package-windows-installer.ps1`
- `build-all-release-x64.ps1`
- `UgreenConnectUI\Services\HostBootstrapService.cs`
- `UgreenConnectUI\Pages\SettingsPage.xaml`
- `UgreenConnectUI\Pages\SettingsPage.xaml.cs`
- `UgreenConnectUI\Strings\zh-CN\Resources.resw`
- `UgreenConnectUI\Strings\en-US\Resources.resw`
- `UgreenConnectHost\main.go`
- `UgreenConnectHost\service_windows.go`
- Host/UI Windows tests
- Windows installer manual validation

## Non-goals

- 不实现多租户、任意自定义 endpoint 编辑器或远程下发环境列表。
- 不把账号 token、密码、MQTT credential 写入注册表。
- 不改变 Android 的 bootstrap/env override 模型。
- 不把当前测试地址继续标记为生产环境默认地址。
- 不要求无感热切换；允许通过服务重装和重启完成切换。
