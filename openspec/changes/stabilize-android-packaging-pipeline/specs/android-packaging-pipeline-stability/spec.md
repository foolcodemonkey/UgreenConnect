## Capability: android-packaging-pipeline-stability

### Summary

在 Windows 开发环境下，Android App 的打包必须具备可复现性与可定位性：

- 默认执行 Host/Core 产物同步并装配 APK
- 当同步失败时能够提供脚本 stdout/stderr 证据
- 可通过显式开关进行本地故障隔离，但不得默认开启

### Requirements

#### R1. Default full build

`android_ugreenconnect` 的 `:app:assembleDebug` 必须默认包含 Host/Core Android 产物同步步骤。

#### R2. Deterministic PowerShell invocation on Windows

Windows 上执行同步任务时必须满足：

- 使用确定的 PowerShell 可执行文件选择策略（优先 `pwsh.exe`，fallback 到系统 `powershell.exe`）
- 固定 `-NoProfile -NonInteractive -ExecutionPolicy Bypass`

#### R3. Build failure must be diagnosable

当同步任务失败时必须满足：

- Gradle 输出包含同步脚本的 stdout/stderr（直接输出或指向落盘日志文件路径）
- 错误信息包含：退出码、脚本路径、输出目录

#### R4. Explicit escape hatch

必须支持通过显式 Gradle property 进行本地故障隔离：

- `-Pugreenconnect.skipAndroidArtifactsSync=true`

约束：

- 默认不得跳过同步任务
- 仅用于临时验证与故障隔离
