## Why

当前 Android 打包链路存在反复、不可预测的失败点，导致“同一套代码”在同一台 Windows 机器上出现：

- `:app:syncUgreenConnectAndroidArtifacts` 偶发失败，且 Gradle 输出缺少脚本的标准输出，无法定位根因
- Kotlin compile daemon 在 Windows 上偶发权限/连接问题，迫使每次手动追加 `--no-daemon` 与 `-Dkotlin.compiler.execution.strategy=in-process`
- 产物同步任务与 APK 装配耦合过紧：一旦同步失败，`assembleDebug` 直接失败；开发者不得不使用“手工 prepare + 跳过 sync task”的临时路径

这些问题带来的实际影响是：

- 真机验证与 spec 验收被构建问题反复打断
- Host/Core 与 App 版本可能出现“打进 APK 的产物不一致”的风险
- 出现故障时缺少稳定的证据采集与可复现 runbook

## What Changes

### 1) Stabilize `syncUgreenConnectAndroidArtifacts` execution on Windows

在 Android Gradle 任务中对 PowerShell 执行方式做稳定化：

- 选择更确定的 PowerShell 可执行文件（优先 `pwsh.exe`，fallback 到系统 `powershell.exe`）
- 固定 `-NoProfile -NonInteractive -ExecutionPolicy Bypass`，减少环境差异
- 捕获脚本 stdout/stderr 并写入 build 日志文件，失败时直接把日志路径与关键内容抛出

### 2) Add an explicit escape hatch for local builds

提供显式开关允许在本地调试时跳过同步任务（例如：已手工 `PrepareOnly` 或只想验证 UI 改动）：

- `-Pugreenconnect.skipAndroidArtifactsSync=true`

该开关用于开发效率与故障隔离，默认仍执行完整同步，避免产物漂移。

### 3) Normalize Kotlin compilation behavior for Windows packaging stability

在 `android_ugreenconnect/gradle.properties` 固化一组更稳定的 Kotlin 编译策略，降低 Kotlin daemon 相关偶发失败。

### 4) Document a reproducible packaging runbook

将“正常完整打包”和“临时两段式打包”都固化为可复现的 runbook，并明确每一步的产物路径与验证点。

## Capabilities

### New Capabilities

- `android-packaging-pipeline-stability`: 在 Windows 环境下可稳定执行的 Android Host/Core 产物同步与 APK 打包流程，且失败时具备可定位的日志证据

### Modified Capabilities

_None._

## Impact

- `android_ugreenconnect/app/build.gradle.kts`：同步任务执行方式、日志与开关
- `android_ugreenconnect/gradle.properties`：Kotlin/Gradle 稳定性配置
- `docs/android-apk-packaging-runbook.md`：runbook 与故障排查
- `openspec/changes/stabilize-android-packaging-pipeline/*`：本变更的 spec/design/tasks
