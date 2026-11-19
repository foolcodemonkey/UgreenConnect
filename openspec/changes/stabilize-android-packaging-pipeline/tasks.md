# Tasks

- [ ] 1. 将 `syncUgreenConnectAndroidArtifacts` 的 Windows PowerShell 调用稳定化（优先 pwsh、固定参数、捕获输出）
- [ ] 2. 为 sync task 增加失败日志落盘与错误可读性（stdout/stderr 写文件，Gradle 失败时输出路径）
- [ ] 3. 增加显式开关 `-Pugreenconnect.skipAndroidArtifactsSync=true`（仅本地故障隔离，默认不跳过）
- [ ] 4. 固化 Kotlin/Gradle 编译策略，减少 Windows Kotlin daemon 偶发失败
- [ ] 5. 更新/引用打包 runbook（见 `docs/android-apk-packaging-runbook.md`），补充故障排查与验证点
- [ ] 6. 验证：`.\gradlew.bat :app:assembleDebug` 可在 Windows 稳定通过并产出 APK

