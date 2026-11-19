## 1. Baseline Confirmation

- [x] 1.1 确认 Inno Setup 当前卸载项显示版本由 `AppVersion` 自动生成
- [x] 1.2 确认当前没有 UgreenConnect 自有 `[Registry]` 写入
- [x] 1.3 确认 UI 服务重装和 detached fallback 均硬编码 production endpoint
- [x] 1.4 确认安装包当前未正式包含 `mqtt-gateway.test.json` / `mqtt-gateway.prod.json`

## 2. Registry Contract

- [x] 2.1 在 `installer\UgreenConnect.iss` 增加 UgreenConnect 自有注册表键写入
- [x] 2.2 写入 `InstallVersion`、`InstallPath`、`InstallChannel`、`InstalledAtUtc`、`UpdatedAtUtc`
- [x] 2.3 首次安装默认写入 `SelectedEnvironment=test`
- [x] 2.4 升级安装不得覆盖已存在的 `SelectedEnvironment`
- [x] 2.5 卸载时清理 UgreenConnect 自有注册表键
- [x] 2.6 更新安装时更新 `InstallVersion` 和 `UpdatedAtUtc`

## 3. Installer Version Gate

- [x] 3.1 安装开始前读取 `HKLM\Software\UgreenConnect\InstallVersion`
- [x] 3.2 注册表键或 `InstallVersion` 不存在时允许安装
- [x] 3.3 当前安装包版本大于注册表版本时允许更新
- [x] 3.4 当前安装包版本小于注册表版本时阻止安装并显示禁止降级提示
- [x] 3.5 当前安装包版本等于注册表版本时允许修复/重装，但不覆盖 `SelectedEnvironment`
- [x] 3.6 版本比较按四段数字语义实现，覆盖 `1.0.0.10 > 1.0.0.9`

## 4. UI Version Display

- [x] 4.1 设置页版本行每次加载时读取 `HKLM\Software\UgreenConnect\InstallVersion`
- [x] 4.2 点击刷新版本时重新读取注册表
- [x] 4.3 注册表缺失或版本为空时显示本地化错误
- [x] 4.4 不再用远端 `/api/version/{app}/{platform}` 作为当前客户端安装版本展示来源
- [x] 4.5 为中英文资源补齐版本读取失败文案

## 5. Environment Profiles

- [x] 5.1 定义 `config\windows-environments.json` 结构
- [x] 5.2 补齐 production profile
- [x] 5.3 补齐 test profile endpoint 和 MQTT 配置路径
- [x] 5.4 更新打包白名单，包含环境 profile 和 prod/test MQTT 配置
- [x] 5.5 明确 `mqtt-gateway.json` 是否继续作为 active 文件

## 6. Host Resolution and Service Arguments

- [x] 6.1 增加 Windows 环境 resolver
- [x] 6.2 Host parse config 支持按 environment 解析 endpoint 和 MQTT config
- [x] 6.3 `buildServiceArgs(cfg)` 不固化 `-environment`，由 Host 进程启动时读取 HKLM `SelectedEnvironment`
- [x] 6.4 为 profile 缺失、URL 为空、MQTT config 缺失补单元测试
- [x] 6.5 为 test/prod service args 差异补单元测试

## 7. UI Integration

- [x] 7.1 `HostBootstrapService` 服务重装路径使用环境 resolver
- [x] 7.2 `HostBootstrapService` detached fallback 使用环境 resolver
- [x] 7.3 设置页不展示当前环境
- [x] 7.4 设置页不提供生产/测试切换入口
- [x] 7.5 同步更新中英文资源

## 8. Host API

- [x] 8.1 不提供 `GET /api/windows/environment`
- [x] 8.2 不提供 `POST /api/windows/environment`
- [x] 8.3 Host 不写入注册表 `SelectedEnvironment`
- [x] 8.4 Host 不为环境切换停止、更新或重装、启动 Host 服务
- [x] 8.5 切换由外部修改 HKLM 后重启服务触发，新 Host 进程启动时读取注册表

## 9. Validation

- [x] 9.1 `go test .` in `UgreenConnectHost`
- [x] 9.2 `dotnet build UgreenConnectUI\UgreenConnect.csproj -c Release -p:Platform=x64`
- [ ] 9.3 打包安装验证默认 test
- [ ] 9.4 注册表无 `InstallVersion` 时验证安装允许继续
- [ ] 9.5 安装包版本大于注册表版本时验证安装允许继续
- [ ] 9.6 安装包版本小于注册表版本时验证安装被阻止
- [ ] 9.7 设置页版本显示验证每次从 HKLM 注册表读取
- [ ] 9.8 修改 HKLM `SelectedEnvironment` 后重启服务，验证新 Host 进程读取注册表并切换 MQTT config 路径
- [ ] 9.9 test 环境升级安装后验证环境选择不被覆盖
- [ ] 9.10 卸载后验证 UgreenConnect 自有注册表键被清理

## Notes

- 2026-07-09: 代码实现已完成；Inno Setup 脚本通过 `ISCC.exe` 编译验证。
- 2026-07-09: 用户确认 `http://app.v4.oceanbluecloud.com`、`http://ctrl.v4.oceanbluecloud.com`、`http://127.0.0.1:19090`、`http://127.0.0.1:18092`、`tls://112.74.102.10:8883` 均属于测试环境；`windows-environments.json` 默认生成 test profile，production profile 通过 `UGREENCONNECT_PROD_BUSINESS_API_BASE_URL` 和 `UGREENCONNECT_PROD_CTRL_API_BASE_URL` 注入，未配置时 Host 会拒绝切换到不完整 production profile。
- 2026-07-09: 用户明确不需要 Settings UI 运行环境按钮，也不需要 Host API 执行切换；环境切换只通过外部修改 HKLM `SelectedEnvironment` 后重启 Windows Host 服务完成，Host 进程启动时自行读取注册表。
