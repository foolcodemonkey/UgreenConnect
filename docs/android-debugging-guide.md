# Android 真机调试指南

适用工程：

- Android App：`D:\workspace\andorid\android_ugreenconnect`
- Host/Core 仓库：`D:\workspace\mihomo\src`

本文目标：

- 给出当前工程可直接执行的 Android 真机调试路径
- 明确应该打断点的文件
- 明确应该观察的日志
- 明确如何判断问题卡在 `VpnService`、fd 传递、Host attach，还是 core 数据面

## 1. 结论先行

对你这套工程，最有效的调试方式不是只看 UI，而是按 4 段拆开：

1. `VpnService` 是否成功 `establish()`
2. TUN fd 是否成功发给 Host
3. Host 是否成功 `/api/host/tun/attach`
4. core 数据面是否真正跑起来

你当前已有真机和 Android App 源码，所以完全可以在 Windows + Android Studio + adb 下把这 4 段串着调。

## 2. 当前工程的关键入口

### 2.1 VPN 授权入口

文件：

- [MainActivity.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/MainActivity.kt>)

作用：

- 通过 `registerForActivityResult` 接系统 VPN 授权结果
- 在 `onCreate()` 中调用 `UgreenConnectVpn.bindPrepareLauncher(...)`

这说明：

- 你调 VPN 授权问题时，先看这里有没有正确收到结果

### 2.2 Android TUN 建立入口

文件：

- [UgreenConnectVpnService.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/service/UgreenConnectVpnService.kt>)

关键逻辑：

- `establishVpn()`
- `Builder.addAddress(...)`
- `Builder.addRoute(...)`
- `Builder.addDnsServer(...)`
- `builder.establish()`

这是 Android 系统侧 TUN 创建的核心入口。

### 2.3 fd 传递入口

文件：

- [UgreenConnectTunFdTransfer.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/vpn/UgreenConnectTunFdTransfer.kt>)

关键逻辑：

- 通过 Unix socket 把 TUN fd 发到 `ugreenconnect/runtime/tun-fd.sock`
- 使用 `SCM_RIGHTS` 传 fd

### 2.4 Host attach 入口

文件：

- [HostTunApi.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/network/api/HostTunApi.kt>)

关键路径：

- `POST /api/host/tun/attach`

### 2.5 UI 一键连接主流程

文件：

- [AppRootScreen.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/ui/AppRootScreen.kt>)

关键位置：

- `HostConnectApi.connect()`
- `retryAndroidDataplane(...)`
- `UgreenConnectVpn.startTunnel(context)`
- `UgreenConnectTunFdTransfer.sendTunFd(...)`
- `HostTunApi.attach()`

这就是你点“连接”后最核心的一条链路。

### 2.6 Host 本地日志入口

文件：

- [UgreenConnectHostLog.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/UgreenConnectHostLog.kt>)
- [UgreenConnectRuntimeDiagnostics.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/runtime/UgreenConnectRuntimeDiagnostics.kt>)

日志目录：

- `files/ugreenconnect/log`

运行时目录：

- `files/ugreenconnect/runtime`

本地 Host API：

- `http://127.0.0.1:19090`

本地 controller：

- `127.0.0.1:19091`

## 3. 调试前准备

## 3.1 Android Studio

直接打开：

- `D:\workspace\andorid\android_ugreenconnect`

确认：

- Gradle sync 成功
- 设备能被 Android Studio 识别

## 3.2 真机准备

在手机上开启：

- 开发者模式
- USB 调试

连接后先执行：

```bash
adb devices
```

看到设备序列号再继续。

## 3.3 包名确认

当前 `applicationId` 是：

- `com.oceanbluecloud.ugreenconnect`

见 [build.gradle.kts](</d:/workspace/andorid/android_ugreenconnect/app/build.gradle.kts>)

## 4. 最推荐的调试顺序

## 4.1 第一阶段：先确认 Host 进程和本地 API 是否起来

目标：

- 不先看 VPN
- 先确认 App 内嵌的 Host/Core 是否能正常跑

### 看 Logcat

优先过滤这些 tag：

- `UgreenConnectHostProcess`
- `UgreenConnectHostLog`
- `UgreenConnectRuntimeDiag`

### 重点观察

是否出现类似信息：

- Host process started
- `/health` 成功
- manifest 中有 `hostPid`、`corePid`

### adb 辅助命令

```bash
adb shell run-as com.oceanbluecloud.ugreenconnect ls files/ugreenconnect/runtime
adb shell run-as com.oceanbluecloud.ugreenconnect ls files/ugreenconnect/log
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/runtime/host-runtime.json
```

如果这些都不存在，先不要调 VPN，先修 Host 运行时。

## 4.2 第二阶段：只调 `VpnService.establish()`

目标：

- 确认 Android 系统 TUN 建立本身没问题

### 断点位置

在 [UgreenConnectVpnService.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/service/UgreenConnectVpnService.kt>) 的 `establishVpn()` 里打断点：

1. `Builder()` 创建后
2. `builder.addRoute(...)`
3. `builder.addDnsServer(...)`
4. `builder.establish()`
5. `val fd = tunInterface.fd`

### 你要确认什么

1. 是否成功走到 `builder.establish()`
2. `establish()` 是否返回非空
3. `fd` 是否大于等于 0
4. Logcat 是否打印：
   - `TUN established: fd=...`

### 如果失败

优先考虑：

- VPN 授权没拿到
- 另一 VPN App 已占用
- 路由/DNS 参数非法

## 4.3 第三阶段：调 fd 传递

目标：

- 确认 TUN fd 不是只在 App 进程里建立了，而是真的送到了 Host

### 断点位置

文件：

- [UgreenConnectTunFdTransfer.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/vpn/UgreenConnectTunFdTransfer.kt>)

断点放在：

1. `val tunFd = UgreenConnectVpn.getTunFd()`
2. `socket.connect(...)`
3. `setFileDescriptorsForSend(...)`
4. `val ack = socket.inputStream.read()`

### 你要确认什么

1. `tunFd >= 0`
2. `socketPath` 真实存在
3. `ack == 0`
4. Logcat 是否打印：
   - `tun fd sent to host via ...`

### adb 辅助命令

```bash
adb shell run-as com.oceanbluecloud.ugreenconnect ls files/ugreenconnect/runtime
```

看是否存在：

- `tun-fd.sock`

如果没有这个 socket，说明 Host 没有正确监听。

## 4.4 第四阶段：调 Host attach

目标：

- 确认 Host 接到 fd 后，真的把 inherited fd 注入 core

### 断点位置

文件：

- [HostTunApi.kt](</d:/workspace/andorid/android_ugreenconnect/app/src/main/java/com/oceanbluecloud/ugreenconnect/network/api/HostTunApi.kt>)

### 你要确认什么

1. `attach()` HTTP 请求是否真的发出
2. 返回 body 的 `code` 是否为 0
3. 如果失败，失败消息是什么

### 重点日志

App 侧：

- `UgreenConnectTunAttach`

Host 侧日志里你要找这些关键字：

- `tun-fd listener on`
- `tun-fd received fd=`
- `apply android tun config`
- `android-tun-stub`
- `no GLX data plane`

如果 Host attach 失败，绝大多数时候已经不是 Android `VpnService` 的问题，而是 Host/Core 侧的数据面条件没凑齐。

## 4.5 第五阶段：调数据面实际可用性

目标：

- attach 成功后，判断到底是 DNS 不通、路由不通，还是 outbound 不通

### 先看系统 VPN 状态

```bash
adb shell dumpsys connectivity
adb shell dumpsys activity services | findstr -i vpn
```

重点看：

- 系统是否认为 VPN 已建立
- 当前 VPN 是否就是你的 App

### 再看 Host 本地状态

如果 App 里有触发 `UgreenConnectRuntimeDiagnostics.report(...)` 的入口，优先用它。  
没有的话，就直接查看：

```bash
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/runtime/host-runtime.json
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/log/host.log
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/log/core.log
```

## 5. 如何判断卡在哪一层

## 5.1 卡在 `VpnService`

现象：

- `builder.establish()` 返回 null 或抛错
- 没有 `TUN established: fd=...`

结论：

- Android 系统 VPN 建立失败

## 5.2 卡在 fd 传递

现象：

- `establish()` 成功
- 但 `sendTunFd()` 返回 false
- 或 `tun-fd.sock` 不存在

结论：

- Host 没监听 socket，或 socket 路径不对，或 fd 传输失败

## 5.3 卡在 Host attach

现象：

- `sendTunFd()` 成功
- 但 `/api/host/tun/attach` 失败

结论：

- Host/Core 侧未满足 Android TUN 数据面条件
- 优先看 GLX / Links / NEL / route table 状态

## 5.4 卡在数据面

现象：

- `attach()` 成功
- 系统 VPN 已建立
- 但网页还是打不开

结论：

- 问题转到 DNS、IPv6、规则、outbound、链路可达性

## 6. 我建议你第一轮先这样调

不要一上来就全量看，按这个顺序来：

1. `adb devices`
2. Android Studio Debug 启动 App
3. 点击连接按钮
4. 断在 `UgreenConnectVpnService.establishVpn()`
5. 确认 `fd` 拿到了
6. 断在 `UgreenConnectTunFdTransfer.sendTunFd()`
7. 确认 `ack == 0`
8. 看 `HostTunApi.attach()` 返回是否成功
9. 失败时立即拉：
   - `host-runtime.json`
   - `host.log`
   - `core.log`

## 7. 当前工程最值得关注的日志标签

Logcat 建议过滤：

- `UgreenConnectVpnService`
- `UgreenConnectVpn`
- `UgreenConnectTunFd`
- `UgreenConnectTunAttach`
- `UgreenConnectHostProcess`
- `UgreenConnectHostLog`
- `UgreenConnectRuntimeDiag`

## 8. 最后的建议

第一轮调试先不要同时追 UI、网络、动画、业务提示文案。

先只回答这 4 个问题：

1. `establish()` 成功了吗？
2. fd 传到 Host 了吗？
3. `/tun/attach` 成功了吗？
4. attach 成功后 Host/core 真在跑吗？

这 4 个问题一旦回答清楚，Android TUN 问题就基本能快速收敛。
