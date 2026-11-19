## Goals

- Windows 环境下 `:app:assembleDebug` 默认走“完整同步 + 装配”，且可稳定成功
- 当同步失败时，能够直接从 Gradle 输出中获取到脚本 stdout/stderr，并定位到失败点
- 提供显式的“跳过同步”开关用于本地故障隔离，但默认不开启，避免产物漂移
- 降低 Kotlin daemon/Gradle daemon 的偶发失败对打包链的影响

## Non-Goals

- 不改变 Host/Core Android 架构（仍是 Host + Core，产物由 `build-android-arm64.ps1` 生成）
- 不引入新的外部构建系统或 CI 服务
- 不改变业务 API 或连接状态机语义

## Design

### 1) Gradle-side sync task hardening

`syncUgreenConnectAndroidArtifacts` 的职责是：

- 在 APK 装配前生成 `output/release/android` 下的 `jniLibs/` 与 `assets/`
- 让 Android 模块将其作为 `sourceSets.main` 的来源

Windows 上执行时需要满足：

- 可用的 PowerShell 执行器（优先 `pwsh.exe`，fallback `powershell.exe`）
- 稳定的运行模式：`-NoProfile -NonInteractive -ExecutionPolicy Bypass`
- 可定位的日志：stdout/stderr 写入 `app/build/` 内的固定文件路径

### 2) Explicit skip flag

引入 Gradle property：

- `ugreenconnect.skipAndroidArtifactsSync=true`

语义：

- 当该 property 为 `true` 时，`preBuild` 不依赖 `syncUgreenConnectAndroidArtifacts`
- 仅用于本地故障隔离或临时验证

### 3) Kotlin compilation stability

在 Windows 上为 Kotlin 编译固化更稳定的策略，目标是减少 daemon 带来的权限/连接偶发失败：

- 禁用 Gradle daemon（或至少对当前仓库默认关闭）
- Kotlin 编译改为 in-process
- 禁用 Kotlin daemon

### 4) Runbook integration

将以下两条路径文档化并保持一致：

- 标准路径：`assembleDebug`（完整同步）
- 故障隔离路径：`PrepareOnly` + `assembleDebug -x syncUgreenConnectAndroidArtifacts`

并明确每一步验证点：

- `output/release/android/jniLibs/arm64-v8a/libugreenconnect_*.so` 是否存在
- `output/release/android/assets/ugreenconnect/runtime/*` 是否存在
- `android_ugreenconnect/app/build/outputs/apk/debug/app-debug.apk` 是否存在

## Risks

- “跳过同步”的开关若被滥用会导致产物漂移。通过默认关闭、并要求明确传参来缓解
- 禁用 daemon 可能降低本地构建速度，但换取稳定性与可复现性
