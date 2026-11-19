## Current State

Windows 版本号链路当前是：

1. `version.txt`
2. `package-windows-installer.ps1`
3. `installer\version.iss.inc`
4. `installer\UgreenConnect.iss`
5. Inno Setup `AppVersion/AppVerName/VersionInfoVersion`

这能让安装包文件名、安装器版本资源和 Windows 卸载列表显示版本保持一致。它不是一个 UgreenConnect 自有注册表契约，应用代码也没有读取该安装版本的稳定入口，安装器也还没有基于 UgreenConnect 自有注册表版本执行禁止降级判断。

Windows 环境链路当前是：

1. Host 支持通过 CLI flags 接收 `business-api-base-url`、`ctrl-api-base-url`、`mqtt-gateway-config`。
2. Inno 安装服务时硬编码生产环境参数。
3. UI 自动修复服务和 detached Host fallback 也硬编码生产环境参数。
4. release 目录中可能存在 `mqtt-gateway.test.json` / `mqtt-gateway.prod.json`，但安装包白名单没有把这两个文件作为正式配置打包。

因此，Host 底层具备“用参数运行不同环境”的能力，但 Windows 产品层没有“选择、持久化、展示、切换环境”的能力。

## Design

### 1. Registry ownership boundary

使用 UgreenConnect 自有键保存安装态元数据：

```text
HKLM\Software\UgreenConnect
  InstallVersion       REG_SZ
  InstallPath          REG_SZ
  InstallChannel       REG_SZ
  SelectedEnvironment  REG_SZ
  InstalledAtUtc       REG_SZ
  UpdatedAtUtc         REG_SZ
```

约束：

- 安装器负责写入 `InstallVersion`、`InstallPath`、`InstallChannel`、`InstalledAtUtc`、`UpdatedAtUtc`。
- 默认安装时，如果 `SelectedEnvironment` 不存在，写入 `test`。
- 升级时不得无条件覆盖已有 `SelectedEnvironment`，避免用户从 test 升级后被静默切回 production。
- 更新安装时必须更新 `InstallVersion` 和 `UpdatedAtUtc`。
- 卸载时删除 UgreenConnect 自有键；卸载项由 Inno Setup 自行管理。

### 2. Installer version gate

安装器必须在安装动作真正开始前读取注册表版本并做门禁。建议在 Inno `[Code]` 中实现：

1. 读取 `HKLM\Software\UgreenConnect\InstallVersion`。
2. 如果键或值不存在，视为未安装元数据，允许继续安装。
3. 解析当前安装包 `{#MyAppVersion}` 和注册表版本为四段整数。
4. 当前版本大于注册表版本：允许更新。
5. 当前版本小于注册表版本：阻止安装，并显示“当前安装包版本低于已安装版本，禁止降级”。
6. 当前版本等于注册表版本：允许修复/重装，但不能覆盖 `SelectedEnvironment`。

比较规则：

```text
1.0.0.10 > 1.0.0.9
1.2.0.0 > 1.1.99.99
1.0.0.0 == 1.0.0
```

任何无法解析的注册表版本都必须 fail closed 或显示需要人工修复的错误，不能静默当作可降级安装。

### 3. UI version source

设置页版本行必须读取 UgreenConnect 自有注册表：

```text
HKLM\Software\UgreenConnect\InstallVersion
```

行为：

- `SettingsPage` 每次加载或点击刷新版本时读取注册表。
- 读取成功：显示 `InstallVersion`。
- 读取失败、键不存在、值为空：显示本地化错误，例如“未找到安装版本”。
- 远端 `/api/version/{app}/{platform}` 可以继续用于登录上下文或兼容性检查，但不能作为“当前客户端安装版本”的 UI 展示来源。

如果 UI 进程无权读取 HKLM，必须展示明确错误并记录日志；不应 fallback 到硬编码 `1.0.0`。

### 4. Environment profile file

建议新增：

```text
config\windows-environments.json
```

示例结构：

```json
{
  "defaultEnvironment": "test",
  "profiles": {
    "production": {
      "label": "Production",
      "businessApiBaseUrl": "",
      "ctrlApiBaseUrl": "",
      "mqttGatewayConfig": "mqtt-gateway.prod.json"
    },
    "test": {
      "label": "Test",
      "businessApiBaseUrl": "http://app.v4.oceanbluecloud.com",
      "ctrlApiBaseUrl": "http://ctrl.v4.oceanbluecloud.com",
      "mqttGatewayConfig": "mqtt-gateway.test.json"
    }
  }
}
```

当前 `http://app.v4.oceanbluecloud.com`、`http://ctrl.v4.oceanbluecloud.com`、`http://127.0.0.1:19090`、`http://127.0.0.1:18092`、`tls://112.74.102.10:8883` 均按测试环境处理；生产环境地址必须由构建配置或后续产品/后端补齐。代码必须拒绝切换到 endpoint 为空的 profile。

实现约定：

- `build-all-release-x64.ps1` 会生成 `windows-environments.json`。
- test profile 使用当前测试地址。
- production profile 的业务/控制面 URL 从 `UGREENCONNECT_PROD_BUSINESS_API_BASE_URL` 和 `UGREENCONNECT_PROD_CTRL_API_BASE_URL` 读取。
- 如果构建时没有提供生产环境 URL，production profile 会保留为空 URL；Host resolver 必须拒绝切换到该不完整 profile。

### 5. Active MQTT config strategy

两种可接受实现：

- Host 服务参数直接指向 profile 的 `mqttGatewayConfig` 文件。
- 切换时把 profile 文件复制为 `config\mqtt-gateway.json`，服务参数继续指向 active 文件。

优先建议直接指向 profile 文件，因为服务参数、日志和诊断更容易说明当前环境。

无论选择哪种实现，`mqtt-gateway.json` 的含义必须被文档化：

- 如果保留为 active 文件，切换环境时必须原子更新。
- 如果不再作为 active 文件，安装器和 UI 不得继续假设它代表当前环境。

### 6. Shared resolver

新增一个 Windows 环境解析模块，供 UI 和 Host 复用或保持同构实现。

解析输出：

```text
EnvironmentName
BusinessApiBaseUrl
CtrlApiBaseUrl
MqttGatewayConfigPath
Source
Warnings
```

解析规则：

1. 命令行显式指定的环境优先，仅用于手工调试或非服务场景。
2. Windows 服务安装参数不得传入环境名；服务模式下 Host 进程启动时读取 `HKLM\Software\UgreenConnect\SelectedEnvironment`。
3. 读取 `windows-environments.json.defaultEnvironment`。
4. fallback 到 `test`。

校验规则：

- environment name 必须是已知 profile。
- business/ctrl URL 必须非空且可解析为 absolute HTTP(S) URL。
- MQTT 配置文件必须存在。
- 不能把 test profile 错误映射到 production MQTT config。

### 7. Service restart model

当前 Windows 服务通过 `UgreenConnectHost.exe -service install ...` 创建，并由 `buildServiceArgs(cfg)` 固化运行参数。环境名不得固化在 SCM service arguments 中，否则修改注册表后重启服务仍会被旧参数覆盖。

环境切换模型：

1. 外部管理动作修改 `HKLM\Software\UgreenConnect\SelectedEnvironment`。
2. 重启 Windows Host 服务。
3. 新 Host 进程启动时读取 HKLM `SelectedEnvironment`。
4. Host 解析 `windows-environments.json` 中对应 profile，并应用 endpoint / MQTT config。

### 8. Host API shape

Host 不提供环境查看或切换 API。Host 不写 `SelectedEnvironment`，不更新 SCM service arguments，不因为环境切换自重启。

### 9. UI behavior

设置页不增加当前环境行，也不提供生产/测试切换按钮：

- 当前版本：每次从 HKLM `InstallVersion` 读取
- 不展示当前环境
- 不写 `SelectedEnvironment`
- 不调用 Host API 切换环境

UI 不展示完整敏感配置；endpoint 可在诊断区以摘要形式展示。

### 10. Installer parameters

安装器可以支持可选 define：

```text
/DDefaultEnvironment=production
```

默认值必须是 `test`。静默安装如需生产环境，可以显式传入 production，但必须要求 production profile 完整存在。

## Risks

| Risk | Mitigation |
|---|---|
| 环境 profile 配置不完整 | Host 启动解析 profile 时失败并暴露明确配置错误 |
| 升级覆盖用户已选环境 | Inno 写注册表时仅在值不存在时写默认环境 |
| 降级安装覆盖新版本文件 | 安装前读取 HKLM `InstallVersion` 并按四段数字比较，低版本阻止 |
| UI 版本显示和安装版本漂移 | 设置页只读 HKLM `InstallVersion`，远端版本只用于业务兼容性 |
| UI 和安装器解析规则漂移 | 抽共享配置文件，并为 resolver 加单元测试 |
| 服务参数固化旧环境 | `buildServiceArgs` 不写入 `-environment`，重启服务时由新 Host 进程重新读取 HKLM |
| 切换后残留旧 MQTT 会话或 runtime cache | 切换依赖服务重启，按现有 service restart 清理边界验证 |

## Verification

- `dotnet build UgreenConnectUI\UgreenConnect.csproj -c Release -p:Platform=x64`
- `go test .` in `UgreenConnectHost`
- 打包安装后检查：
  - `HKLM\Software\UgreenConnect\InstallVersion`
  - `HKLM\Software\UgreenConnect\InstallPath`
  - `HKLM\Software\UgreenConnect\SelectedEnvironment`
- 安装器版本大于注册表版本时允许更新，并更新 `InstallVersion`。
- 安装器版本小于注册表版本时阻止安装。
- 注册表没有 `InstallVersion` 时允许安装。
- 设置页版本行每次从注册表读取并显示 `InstallVersion`。
- 默认安装后 Host 服务参数不包含 `-environment`，Host 进程启动时读取 HKLM 并指向 test profile。
- 手工修改 `SelectedEnvironment` 后重启 Host 服务，新 Host 进程读取注册表并应用对应 profile。
- 从 test 升级安装后 `SelectedEnvironment` 保持 test。
- 卸载后 UgreenConnect 自有注册表键被删除。
