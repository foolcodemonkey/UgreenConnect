# Spec Delta

## Purpose

固定五个客户端共用的控制动作。窗口只提交这些命令和展示这些事件，不关心命令是从管道、套接字、进程内调用还是 App 共享区送出去的。

## ADDED Requirements

### Requirement: Shared command set

每个客户端 MUST 提供同一组命令：会话状态、登录、登出、连接、断开、链路状态、选路、设备列表。这些命令的名字在 Windows、macOS、Linux、Android、iOS 上 MUST 相同。

#### Scenario: User connects on any platform

- **WHEN** 用户在任一平台请求连接
- **THEN** 客户端提交链路连接命令
- **AND** 该命令名与其他平台相同

#### Scenario: User requests status on any platform

- **WHEN** 用户在任一平台请求状态
- **THEN** 客户端提交会话状态命令
- **AND** 该命令名与其他平台相同

### Requirement: Shell hides the transport

客户端页面 MUST 只展示命令结果和事件。页面 MUST NOT 显示管道名、套接字路径、端口或文件描述符。

#### Scenario: Status event arrives

- **WHEN** 客户端收到状态事件
- **THEN** 页面更新连接状态
- **AND** 页面不展示控制通道地址

### Requirement: Account and route work stays in the service

登录、账号、选路和运行配置生成 MUST 由 Go 服务完成。客户端 MUST NOT 自行完成这些动作。

#### Scenario: User logs in

- **WHEN** 用户提交登录
- **THEN** 客户端只发送登录命令
- **AND** 账号校验在 Go 服务内完成

### Requirement: Packets stay out of the command surface

控制命令和事件 MUST NOT 承载 TUN 数据包或 GLX 载荷。用户流量的转发 MUST 留在 UgreenConnectCore。

#### Scenario: Link is connected

- **WHEN** 链路处于已连接
- **THEN** 用户数据包由 Core 转发
- **AND** 这些数据包不是控制命令的帧
