# Windows 安装包生成方案

## 1. 目标

本方案的目标是：

- 保持 `D:\workspace\mihomo\src\build-all-release-x64.ps1` 作为唯一主入口。
- 点击或执行 `build-all-release-x64` 后，除了生成当前的发布目录外，还要**自动生成 Windows 安装包**。
- 安装包最终输出到：

`D:\workspace\mihomo\src\output\release\windows`

也就是与当前发布产物目录保持一致，安装包直接出现在该目录下，便于测试、分发和归档。

## 2. 参考实现结论

参考项目：

- `D:\workspace\20260331\ObeInspect\package_release_output.cmd`
- `D:\workspace\20260331\ObeInspect\ObeInspect.iss`

`ObeInspect` 当前采用的是一套比较清晰的方案：

1. 先构建 Release|x64 产物。
2. 校验安装包所需输入文件是否齐全。
3. 清空安装包输出目录。
4. 通过 `Inno Setup` 的 `ISCC.exe` 编译 `.iss` 脚本。
5. 生成最终 `Setup.exe`。

这个方案适合当前 `mihomo`，原因是：

- 现有 Windows 产物已经是非 MSIX 的 unpackaged 目录结构。
- 当前程序包含多个 exe 和大量依赖 dll，比较适合传统安装包。
- `UgreenConnectHost.exe` 已经具备 Windows Service 的 `install|uninstall|start|stop` 能力，适合在安装器中直接接入。
- 目标是“点击脚本就出安装包”，`Inno Setup` 对这种脚本化打包最直接。

## 3. 当前 `mihomo` 的现状

当前主脚本：

- `D:\workspace\mihomo\src\build-all-release-x64.ps1`

它已经能完成：

- 编译 `UgreenConnectCore.exe`
- 编译 `UgreenConnectHost.exe`
- 发布 `UgreenConnectUI.exe`
- 把产物整理到：

`D:\workspace\mihomo\src\output\release\windows`

当前发布目录已经基本具备“安装包输入目录”的条件，包含：

- `UgreenConnectUI.exe`
- `UgreenConnectHost.exe`
- `UgreenConnectCore.exe`
- UI 运行时 dll
- `config\config.yaml`
- `config\geoip.metadb`
- `Assets\...`

但是当前目录也混入了一些**不适合直接打进安装包**的运行时文件，例如：

- `config\auth-session.json`
- `config\edge-acc-config.json`
- `config\host.lock`
- `logs\*.log`
- 其他运行过程中生成的状态文件

因此，不能简单把整个 `output\release\windows` 原样打进安装包，必须增加一层**安装包输入清洗**。

## 4. 推荐方案

### 4.1 安装包技术选型

推荐采用：

- `Inno Setup 6`

不建议首期直接上：

- `MSIX`
- `WiX`

原因：

- `Inno Setup` 与 `ObeInspect` 的落地方式一致，可直接复用经验。
- 对 exe/dll/config/assets 目录式分发很友好。
- 支持安装后启动程序、注册服务、桌面快捷方式、升级卸载逻辑。
- 学习和维护成本低，适合当前项目快速落地。

## 5. 总体实现思路

### 5.1 主入口不变

保留：

- `src/build-all-release-x64.ps1`

改造方式：

- 在现有“构建并整理发布目录”成功后，新增“生成安装包”步骤。
- 默认行为改为：**构建发布目录 + 生成安装包**。

为了保留灵活性，建议增加两个可选参数：

- `-SkipInstaller`
- `-InstallerOnly`

建议行为：

- 不带参数：构建并打安装包。
- `-SkipInstaller`：只构建发布目录，不打包。
- `-InstallerOnly`：基于已有发布目录只生成安装包。

这样既满足“点击脚本直接出安装包”，又保留调试打包链路的能力。

### 5.2 增加独立打包脚本

虽然用户入口仍然是 `build-all-release-x64.ps1`，但为了可维护性，建议新增一个内部调用脚本：

- `src/package-windows-installer.ps1`

职责拆分如下：

- `build-all-release-x64.ps1`
  - 负责编译、发布、准备 `output\release\windows`
  - 最后调用 `package-windows-installer.ps1`

- `package-windows-installer.ps1`
  - 负责校验安装包输入
  - 负责清洗 staging 目录
  - 负责调用 `ISCC.exe`
  - 负责把安装包输出到 `output\release\windows`

这样后续如果只调整安装包逻辑，不会污染主构建脚本。

## 6. 目录与文件设计

建议新增以下文件：

- `src\installer\UgreenConnect.iss`
- `src\installer\version.iss.inc`
- `src\version.txt`
- `src\package-windows-installer.ps1`

建议保留以下现有文件作为输入：

- `src\build-all-release-x64.ps1`
- `src\UgreenConnectUI\Assets\AppIcon.ico`
- `src\output\release\windows`

建议约定的安装包输出文件名：

- `UgreenConnect_Setup_<version>.exe`

示例：

- `D:\workspace\mihomo\src\output\release\windows\UgreenConnect_Setup_1.0.0.5.exe`

## 7. 版本号方案

当前仓库没有看到统一的安装包版本文件，因此建议参考 `ObeInspect` 增加：

- `src\version.txt`

格式统一为四段版本号：

- `1.0.0.0`

推荐规则：

1. 每次执行“正式打包”时自动递增最后一段。
2. 同时生成：
   - `installer\version.iss.inc`
3. 安装包版本号、卸载显示版本号、文件版本说明统一使用该版本。

推荐原因：

- 安装包升级逻辑需要稳定的版本号来源。
- 比从多个 csproj/go 文件里临时拼版本更稳定。
- 与 `ObeInspect` 的做法一致，便于维护。

## 8. 安装包输入清洗方案

这是当前方案里最重要的一步。

### 8.1 不建议直接把 `output\release\windows` 全量打包

原因：

- 当前目录可能含运行时日志。
- 当前目录可能含会话态文件。
- 当前目录可能含锁文件、缓存文件、上次运行遗留状态。

如果这些文件被打进安装包，会带来：

- 用户安装后自带脏状态。
- 升级后把测试环境数据带给正式用户。
- 安装包内容不可预测。

### 8.2 推荐增加临时 staging 目录

建议在打包时临时生成：

- `D:\workspace\mihomo\src\output\release\windows\.installer-staging`

打包逻辑：

1. 先清空 `.installer-staging`
2. 从 `output\release\windows` 中**按白名单复制**安装所需文件
3. 用 `.installer-staging` 作为 `Inno Setup` 的 `ReleaseDir`
4. 打包完成后保留或清理 staging

### 8.3 白名单策略

建议打包白名单按以下规则：

- 根目录下所有运行所需 exe
- 根目录下所有运行所需 dll
- 根目录下所有 `.json`、`.pri`、`.winmd`、`.deps.json`、`.runtimeconfig.json`
- `Assets\**`
- `Microsoft.UI.Xaml\**`
- 多语言资源目录
- `config\config.yaml`
- `config\geoip.metadb`
- `config\mqtt-gateway.json`
- `config\ugreenconnect-logging.json`

建议排除：

- `logs\**`
- `config\host.lock`
- `config\auth-session.json`
- `config\edge-acc-config.json`
- `config\core-config.generated.yaml`
- `config\core-config.last-good.yaml`
- `config\cache.db`
- 任何 `*.log`
- 任何 `*.tmp`

如果某些文件是“首启必须生成”，建议由程序在首次运行时自动创建，而不是预打包。

## 9. 安装器行为设计

### 9.1 安装目录

建议默认安装目录：

- `{pf}\UgreenConnect`

### 9.2 安装内容

安装器需要复制：

- `UgreenConnectUI.exe`
- `UgreenConnectHost.exe`
- `UgreenConnectCore.exe`
- 所有运行依赖 dll / pri / winmd / assets / config

### 9.3 快捷方式

建议创建：

- 开始菜单快捷方式
- 可选桌面快捷方式

快捷方式目标：

- `UgreenConnectUI.exe`

### 9.4 安装后动作

建议安装成功后执行：

1. 注册 Host 服务
2. 启动 Host 服务
3. 可选启动 UI

当前代码已支持的服务命令为：

- `UgreenConnectHost.exe -service install`
- `UgreenConnectHost.exe -service start`
- `UgreenConnectHost.exe -service stop`
- `UgreenConnectHost.exe -service uninstall`

因此安装器的 `[Run]` 段可以直接接入这个能力。

## 10. 升级与卸载策略

建议首期就支持“覆盖升级”。

### 10.1 升级

参考 `ObeInspect`，安装前建议执行：

1. 检查是否已安装旧版本
2. 如已安装，则静默卸载旧版本
3. 卸载前停止 UI 和 Host 服务
4. 卸载完成后继续安装新版本

### 10.2 卸载

卸载时建议执行：

1. 关闭 `UgreenConnectUI.exe`
2. 停止 `UgreenConnectHost` 服务
3. 卸载 `UgreenConnectHost` 服务
4. 删除安装目录
5. 是否保留用户配置可作为二期能力

首期建议：

- 默认删除程序目录
- 不额外清理用户自定义数据目录，避免误删用户配置

## 11. 对 `build-all-release-x64.ps1` 的改造建议

建议在当前脚本后半段新增如下流程：

1. 保留现有构建逻辑不变
2. 在构建完成后执行“发布目录净化检查”
3. 生成或更新 `version.txt`
4. 调用 `package-windows-installer.ps1`
5. 最后在控制台打印安装包路径

建议新增的关键输出日志：

- `Using ReleaseDir: ...`
- `Using StagingDir: ...`
- `Using ISCC: ...`
- `Installer Output: ...`

如果 `ISCC.exe` 不存在，建议明确报错：

- 提示安装 `Inno Setup 6`
- 或提示把 `ISCC.exe` 加到 `PATH`

## 12. Inno Setup 脚本设计建议

建议新增：

- `src\installer\UgreenConnect.iss`

核心内容建议包括：

### 12.1 `[Setup]`

- `AppName=UgreenConnect`
- `AppId` 使用固定 GUID
- `AppVersion` 来自 `version.iss.inc`
- `OutputDir` 通过命令行传入，目标为 `src\output\release\windows`
- `OutputBaseFilename=UgreenConnect_Setup_<version>`
- `ArchitecturesAllowed=x64`
- `ArchitecturesInstallIn64BitMode=x64`
- `PrivilegesRequired=admin`

### 12.2 `[Files]`

从 `.installer-staging` 复制所有必要文件到 `{app}`。

建议写法：

- 根目录文件按通配符复制
- `Assets\*` 递归复制
- `config\*` 递归复制
- `Microsoft.UI.Xaml\*` 递归复制
- 语言资源目录递归复制

### 12.3 `[Icons]`

创建：

- 开始菜单
- 桌面快捷方式

### 12.4 `[Run]`

建议执行：

- `UgreenConnectHost.exe -service install`
- `UgreenConnectHost.exe -service start`
- `UgreenConnectUI.exe`

其中 UI 启动建议设置为：

- 仅非静默安装时默认勾选

### 12.5 `[UninstallRun]`

建议执行：

- `taskkill /F /IM UgreenConnectUI.exe /T`
- `UgreenConnectHost.exe -service stop`
- `UgreenConnectHost.exe -service uninstall`

## 13. 输出目录方案

用户要求最终安装包放到：

`D:\workspace\mihomo\src\output\release\windows`

推荐最终目录结构如下：

- `D:\workspace\mihomo\src\output\release\windows\UgreenConnect_Setup_<version>.exe`
- `D:\workspace\mihomo\src\output\release\windows\UgreenConnectUI.exe`
- `D:\workspace\mihomo\src\output\release\windows\UgreenConnectHost.exe`
- `D:\workspace\mihomo\src\output\release\windows\UgreenConnectCore.exe`
- `D:\workspace\mihomo\src\output\release\windows\config\...`

也就是说：

- 发布产物目录和安装包目录共用同一路径
- 安装包 exe 直接与发布产物并列

这样最符合你当前“点一下就直接在固定目录看到安装包”的诉求。

## 14. 风险点与规避措施

### 14.1 风险：把脏运行时文件打进安装包

规避：

- 必须使用 `.installer-staging`
- 必须采用白名单复制

### 14.2 风险：服务已安装导致升级失败

规避：

- 安装前先执行旧版本卸载或停止服务
- 安装器中加入 stop/uninstall 逻辑

### 14.3 风险：目标机缺少依赖

规避：

- 继续使用当前 UI 的 self-contained 发布方式
- 安装包只打来自发布目录的完整依赖，不自行猜测依赖列表

### 14.4 风险：版本号不稳定导致无法升级

规避：

- 增加统一 `version.txt`
- 安装包版本只从一个源生成

### 14.5 风险：双击 `.ps1` 执行策略受限

规避：

- 主体仍保留 `build-all-release-x64.ps1`
- 可选增加一个 `build-all-release-x64.cmd` 作为双击启动器

这个是增强项，不是首期必需项。

## 15. 分阶段落地建议

### 第一阶段：可出安装包

目标：

- `build-all-release-x64.ps1` 执行后生成安装包
- 安装包可安装、可启动 UI、可注册 Host 服务

本阶段新增：

- `version.txt`
- `package-windows-installer.ps1`
- `installer\UgreenConnect.iss`

### 第二阶段：升级与卸载增强

目标：

- 支持平滑升级旧版本
- 安装/卸载日志更清晰
- 异常场景更可排查

本阶段增强：

- 旧版本检测
- 静默卸载
- 安装器日志
- 卸载后清理增强

### 第三阶段：体验增强

目标：

- 提供双击即可运行的 `.cmd`
- 增加签名、发布归档、CI 自动化

## 16. 最终推荐结论

我建议采用下面这套最终方案：

1. 继续使用 `src/build-all-release-x64.ps1` 作为唯一构建入口。
2. 参考 `ObeInspect`，引入 `Inno Setup` 生成传统 Windows 安装包。
3. 新增 `src/package-windows-installer.ps1`，由主脚本在构建完成后自动调用。
4. 新增 `src/installer/UgreenConnect.iss`，专门定义安装、升级、卸载行为。
5. 新增 `src/version.txt` 作为统一安装包版本源。
6. 使用 `src/output/release/windows/.installer-staging` 做白名单清洗，避免把日志和运行态文件打进安装包。
7. 最终把安装包直接输出到：

`D:\workspace\mihomo\src\output\release\windows`

## 17. 验收标准

方案落地后，应满足以下验收标准：

1. 执行或点击 `build-all-release-x64` 后，能看到：
   - `D:\workspace\mihomo\src\output\release\windows\UgreenConnect_Setup_<version>.exe`
2. 安装包在全新机器上可正常安装。
3. 安装完成后可正常启动 `UgreenConnectUI.exe`。
4. `UgreenConnectHost` 服务可成功安装并启动。
5. 安装包中不包含日志、锁文件、会话文件等脏数据。
6. 再次执行更高版本安装包时，支持升级安装。

## 18. 下一步建议

如果你确认这个方案方向没问题，下一步我可以继续帮你做两件事：

- 先把这个方案拆成“具体改动清单”
- 再直接开始落地第一阶段代码和安装脚本
