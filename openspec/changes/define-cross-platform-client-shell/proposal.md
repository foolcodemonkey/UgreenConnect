# Proposal

## Why

各平台客户端现在各自接在本机 HTTP 上：Windows 窗口打 `127.0.0.1:19090`，Host 再按系统用命名管道或 Unix socket 去管 Core。页面、命令和进程边界没有一份跨平台契约，换壳或换系统都要重接一遍。现在要把窗口收成同一套 Tauri 页面，并先固定「哪些共用、哪些按系统单独做」，再动代码。

## What Changes

- 五端共用同一套页面和同一批控制命令：状态、登录、登出、连接、断开、选路，以及状态和流量通知。
- 登录、账号、选路、生成配置留在现有 Go Host。流量转发留在现有 UgreenConnectCore。窗口不持有网卡。
- 桌面（Windows、macOS、Linux）拆成两个进程：Tauri 窗口和 Go 服务。窗口只通过本地控制通道发命令。
- Windows 控制通道用命名管道，只给当前用户和 SYSTEM。macOS 与 Linux 共用 Unix socket，权限 `0600`，并核对 peer UID。
- 连接后的第一条消息必须是带启动口令的 `hello`。口令由服务写到只有当前用户能读的文件。
- Core 自己的控制器留在服务进程内部，不对窗口开放。数据包不进入控制通道。
- Android 不建这根管子。命令在 App 进程内调用，`VpnService` 持有网卡；传 fd 的 LocalSocket 留在平台驱动内部。
- iOS 使用主 App 与网络扩展。命令走 App 共享区。仓库里还没有 iOS 客户端，这一端排在最后。
- 第一段实现只在 Windows 上把 `hello`、状态、连接、断开接到现有 Host 旁边，旧的 `19090` 先保留。整套页面和整套平台驱动都不在这一段。
- **BREAKING**（后续，不在第一段）：Tauri 窗口替换 `UgreenConnectUI` 后，关闭 `127.0.0.1:19090`。

## Capabilities

### New Capabilities

- `client-command-surface`: 五端共用的页面动作和命令名。窗口只认识这些命令，不认识管子。
- `desktop-control-channel`: Windows、macOS、Linux 的双进程控制通道、口令、以及 Core 控制器的私有边界。
- `mobile-control-binding`: Android 进程内调用与 iOS 主 App / 网络扩展的命令绑定。

### Modified Capabilities

- 无。主规格库 `openspec/specs` 目前为空，本次只新增能力。

## Impact

- `UgreenConnectHost`: 在现有管理 API 旁边增加 Windows 控制通道服务端。
- `UgreenConnectUI`: 后一阶段由 Tauri 窗口替换，本 change 的第一段不删除它。
- `UgreenConnectCore`: 继续由 Host 启动。控制器稍后收成服务私有，本 change 的第一段不改 Core 协议。
- `android_ugreenconnect`: 继续用 `VpnService` 与 LocalSocket 传 fd，不新增桌面那根控制管子。
- 新增 Rust 控制通道客户端，供后续 Tauri 壳使用。
- 不引入 ugxpc、gRPC、tarpc 或共享内存 IPC。不把 Host 改写成 Rust。
