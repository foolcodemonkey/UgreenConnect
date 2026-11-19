# Android APK 打包说明

## 目的

这份文档记录本次会话里实际使用过的 Android APK 打包方式，分为两种：

1. 正常完整打包
2. 当前回退代码后的临时打包方式

之所以要区分，是因为当前回退后的代码基线里，Gradle 的 `syncUgreenConnectAndroidArtifacts` 任务执行失败，不能直接一条命令完成完整打包。

## 相关文件

- Android Gradle 配置：`android_ugreenconnect/app/build.gradle.kts`
- Android Host/Core 产物准备脚本：`build-android-arm64.ps1`
- APK 输出目录：`android_ugreenconnect/app/build/outputs/apk/debug/`
- Host/Core 输出目录：`output/release/android/`

## 正常完整打包方式

这是理论上的标准路径，也是没有同步任务异常时应该优先使用的方式。

### 命令

在目录 `d:\workspace\20260522\UgreenConnect\src\android_ugreenconnect` 下执行：

```powershell
.\gradlew.bat :app:assembleDebug
```

### 发生了什么

这条命令会先触发 `preBuild`，而 `preBuild` 依赖：

```kotlin
tasks.named("preBuild") {
    dependsOn(syncUgreenConnectAndroidArtifacts)
}
```

也就是说，完整链路实际包含两步：

1. 执行 `syncUgreenConnectAndroidArtifacts`
2. 再执行 Android `debug` 包装配

### `syncUgreenConnectAndroidArtifacts` 实际做的事

在 Windows 上，它会调用：

```powershell
powershell -ExecutionPolicy Bypass -File build-android-arm64.ps1 -PrepareOnly -OutputDir <output dir>
```

这个脚本会：

1. 编译 `UgreenConnectCore`
2. 编译 `UgreenConnectHost`
3. 复制 Android 运行时需要的 assets
4. 生成 `jniLibs/arm64-v8a/libugreenconnect_core.so`
5. 生成 `jniLibs/arm64-v8a/libugreenconnect_host.so`
6. 输出到 `output/release/android/`

随后 Gradle 再把这些产物打进 APK。

## 当前回退代码后的实际打包方式

这次你执行了 `git` 回退后，直接执行：

```powershell
.\gradlew.bat :app:assembleDebug
```

会失败，失败点是：

```text
Task :app:syncUgreenConnectAndroidArtifacts FAILED
Execution failed for task ':app:syncUgreenConnectAndroidArtifacts'.
Process 'command 'powershell'' finished with non-zero exit value 268435659
```

但我单独执行脚本时确认：

```powershell
powershell -ExecutionPolicy Bypass -File "D:\workspace\20260522\UgreenConnect\src\build-android-arm64.ps1" -PrepareOnly -OutputDir "D:\workspace\20260522\UgreenConnect\src\output\release\android"
```

是可以成功的。

所以本次实际采用的是“两段式打包”。

### 第 1 步：先手工准备 Host/Core Android 产物

在目录 `d:\workspace\20260522\UgreenConnect\src` 下执行：

```powershell
powershell -ExecutionPolicy Bypass -File "D:\workspace\20260522\UgreenConnect\src\build-android-arm64.ps1" -PrepareOnly -OutputDir "D:\workspace\20260522\UgreenConnect\src\output\release\android"
```

这一步成功后，会得到：

- `output/release/android/bin/UgreenConnectCore`
- `output/release/android/bin/UgreenConnectHost`
- `output/release/android/jniLibs/arm64-v8a/libugreenconnect_core.so`
- `output/release/android/jniLibs/arm64-v8a/libugreenconnect_host.so`
- `output/release/android/assets/...`

### 第 2 步：跳过同步任务，直接装配 APK

在目录 `d:\workspace\20260522\UgreenConnect\src\android_ugreenconnect` 下执行：

```powershell
.\gradlew.bat --no-daemon "-Dkotlin.compiler.execution.strategy=in-process" :app:assembleDebug -x syncUgreenConnectAndroidArtifacts
```

这里之所以加 `-x syncUgreenConnectAndroidArtifacts`，是因为第 1 步已经手工把所需产物准备好了，这一步只需要使用现成产物装配 APK。

这里之所以加：

```powershell
--no-daemon "-Dkotlin.compiler.execution.strategy=in-process"
```

是为了尽量规避 Windows 上偶发的 Kotlin daemon 权限或连接问题。

## 本次实际使用的完整命令顺序

### 1. 手工准备 Android Host/Core 产物

```powershell
powershell -ExecutionPolicy Bypass -File "D:\workspace\20260522\UgreenConnect\src\build-android-arm64.ps1" -PrepareOnly -OutputDir "D:\workspace\20260522\UgreenConnect\src\output\release\android"
```

### 2. 打 `debug` APK

```powershell
.\gradlew.bat --no-daemon "-Dkotlin.compiler.execution.strategy=in-process" :app:assembleDebug -x syncUgreenConnectAndroidArtifacts
```

### 3. 安装到手机

在目录 `d:\workspace\20260522\UgreenConnect\src` 下执行：

```powershell
adb install -r "D:\workspace\20260522\UgreenConnect\src\android_ugreenconnect\app\build\outputs\apk\debug\app-debug.apk"
```

### 4. 清空日志

```powershell
adb logcat -c
```

### 5. 采集日志

```powershell
adb logcat > "D:\workspace\20260522\UgreenConnect\src\debug-android-rollback-baseline-logcat.txt"
```

## APK 输出路径

最终 APK 路径：

```text
d:\workspace\20260522\UgreenConnect\src\android_ugreenconnect\app\build\outputs\apk\debug\app-debug.apk
```

metadata 路径：

```text
d:\workspace\20260522\UgreenConnect\src\android_ugreenconnect\app\build\outputs\apk\debug\output-metadata.json
```

## 建议

- 如果后面 `syncUgreenConnectAndroidArtifacts` 恢复正常，优先回到“一条命令完整打包”。
- 如果仍然复现当前这个同步任务异常，就继续使用这次的“两段式打包”。
- 如果要做真机验证，建议每次打包后都执行：
  - `adb install -r`
  - `adb logcat -c`
  - 新开一个独立的日志文件

## 一句话总结

本次我不是直接一条 `assembleDebug` 打出来的，而是：

1. 先手工执行 `build-android-arm64.ps1 -PrepareOnly`
2. 再执行 `assembleDebug -x syncUgreenConnectAndroidArtifacts`

这样得到的就是你这次回退后代码基线对应的 Android `debug` APK。
