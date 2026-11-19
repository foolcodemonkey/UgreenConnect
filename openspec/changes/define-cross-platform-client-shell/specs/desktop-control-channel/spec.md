# Spec Delta

## Purpose

规定 Windows、macOS、Linux 上窗口与 Go 服务如何分开运行，谁可以连上控制通道，以及 Core 控制器为什么不能交给窗口。

## ADDED Requirements

### Requirement: Desktop shell and service are separate processes

在 Windows、macOS、Linux 上，窗口与 Go 服务 MUST 是两个进程。窗口 MUST NOT 持有 TUN 设备，也 MUST NOT 修改系统路由。

#### Scenario: User connects on desktop

- **WHEN** 用户在桌面请求连接
- **THEN** 窗口把连接命令交给 Go 服务
- **AND** 由 Go 服务安装网络设备并修改路由

### Requirement: Windows pipe is local and user-scoped

Windows 控制通道 MUST 使用命名管道。管道访问权 MUST 只授予当前用户和 SYSTEM，并且 MUST 拒绝远程客户端。

#### Scenario: Remote client opens the pipe

- **WHEN** 另一台计算机上的客户端尝试打开该管道
- **THEN** 连接被拒绝

#### Scenario: Different local user opens the pipe

- **WHEN** 本机另一个用户尝试打开该管道
- **THEN** 连接被拒绝

### Requirement: Unix socket is private to the user

macOS 和 Linux 的控制通道 MUST 使用同一个 Unix socket 传输。套接字文件模式 MUST 为 `0600`。对端 UID 不是当前用户时，服务 MUST 在接受任何命令之前关闭连接。

#### Scenario: Different UID connects

- **WHEN** 另一个 UID 的进程连上该套接字
- **THEN** 服务关闭连接
- **AND** 不执行该进程随后发送的命令

### Requirement: First message is an authenticated hello

桌面控制连接上的第一条消息 MUST 是版本为 1 的 hello，并携带本次启动口令。服务 MUST 把口令写到只有当前用户可以读取的文件。第一条消息不是合法 hello，或口令不匹配时，服务 MUST 关闭连接且不执行其中的命令。

#### Scenario: Hello carries the current token

- **WHEN** 第一条消息是版本 1 的 hello，且口令与该文件一致
- **THEN** 服务接受这条连接上的后续命令

#### Scenario: Client sends a command before hello

- **WHEN** 第一条消息是连接命令
- **THEN** 服务关闭连接
- **AND** 不执行该连接命令

### Requirement: Core controller stays inside the service

窗口 MUST NOT 获得可调用的 Core 控制器地址。只有 Go 服务可以打开 Core 的命名管道、Unix socket 或 TCP 控制器。

#### Scenario: Accepted session reports status

- **WHEN** 窗口在已通过 hello 的会话里查询状态
- **THEN** 响应不包含可供窗口直接调用的 Core 控制器地址

### Requirement: Dropped calls fail and reconnect repeats hello

控制连接断开时，尚未完成的命令 MUST 失败。重新连上之后，客户端 MUST 再次发送 hello。连接和断开命令 MUST 携带客户端请求号；服务对同一请求号的重复投递 MUST NOT 再启动一次连接或断开。

#### Scenario: Connection drops during connect

- **WHEN** 连接命令尚未返回时管道或套接字关闭
- **THEN** 窗口得到失败
- **AND** 重连并 hello 之后，用同一请求号再次投递不会启动第二次连接

### Requirement: Existing host API stays during the first channel

在桌面窗口改用本控制通道完成状态、连接和断开之前，现有 Host 管理 API MUST 继续服务。第一段通道上线本身 MUST NOT 关闭该 API。

#### Scenario: Windows channel accepts hello

- **WHEN** Windows 控制通道已经接受 hello、状态、连接和断开
- **THEN** 现有 Host 管理 API 仍然可访问
