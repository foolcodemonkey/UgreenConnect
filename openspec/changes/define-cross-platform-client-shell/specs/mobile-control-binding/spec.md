# Spec Delta

## Purpose

规定 Android 和 iOS 如何提交同一组控制命令。这两端不使用桌面的命名管道或 Unix socket，并且由系统指定的组件持有 VPN 设备。

## ADDED Requirements

### Requirement: Android delivers commands in process

Android 客户端 MUST 在 App 进程内提交 `client-command-surface` 中的命令。Android MUST NOT 创建或连接桌面控制管道或 Unix 控制套接字。

#### Scenario: User connects on Android

- **WHEN** 用户在 Android 上请求连接
- **THEN** App 在本进程内提交链路连接命令
- **AND** 不创建桌面控制管道或套接字

### Requirement: Android VpnService owns the tunnel

Android 的 VPN 设备 MUST 由 App 进程内的 VpnService 持有。把 TUN 文件描述符交给 Core 的动作 MUST 留在平台驱动内部，MUST NOT 出现在命令载荷或页面上。

#### Scenario: Tunnel file descriptor is handed off

- **WHEN** VpnService 建立隧道
- **THEN** 文件描述符在 App 内部交给 Core
- **AND** 连接命令的载荷里没有文件描述符

### Requirement: iOS tunnel runs in a network extension

iOS 的数据包隧道 MUST 运行在与主 App 分开的网络扩展进程中。主 App 与扩展之间的控制命令 MUST 通过 App 共享区传递。iOS MUST NOT 使用 Windows 命名管道。

#### Scenario: User connects on iOS

- **WHEN** 用户在主 App 中请求连接
- **THEN** 主 App 经 App 共享区把链路连接命令交给扩展
- **AND** 扩展持有数据包隧道

### Requirement: Mobile uses the shared command names

Android 和 iOS MUST 使用 `client-command-surface` 规定的命令名，不得为手机另起一套命令名。

#### Scenario: Mobile status uses the desktop command name

- **WHEN** Android 或 iOS 请求状态
- **THEN** 命令名与桌面会话状态命令相同
