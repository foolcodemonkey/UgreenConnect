# Design

## Context

见 `proposal.md`。当前 Windows 窗口通过 `127.0.0.1:19090` 调用 `UgreenConnectHost`。Host 再按平台把 Core 控制器设成命名管道、Unix socket 或 TCP。Android 把 Core 嵌在 App 里，并用 LocalSocket 传递 TUN fd。仓库里没有 iOS 客户端，也没有 Tauri 壳。

本设计只决定控制面怎么分。流量面继续走现有 Core。

## Goals / Non-Goals

**Goals:**

- 把共用命令和三套传输的边界写成可实现的契约。
- 第一段只在现有 Windows Host 进程上增加控制通道，旧管理 API 继续可用。
- 让后续 Tauri 壳只依赖 Rust 客户端，不依赖 `19090`。

**Non-Goals:**

- 本设计不替换 `UgreenConnectUI`，不关闭 `19090`，不改 Core 帧格式。
- 不把 Host 改写成 Rust，不把 Core 的 REST 搬进控制通道。
- 不在第一段实现 macOS、Linux、Android、iOS 传输。
- 不引入 ugxpc、gRPC、tarpc、nng 或共享内存。

## Decisions

### 1. 控制消息用长度前缀加 JSON-RPC 2.0

一帧是 4 字节大端长度，后跟一个 JSON-RPC 2.0 对象，单帧上限 1 MiB。业务载荷沿用现有 Host API 的 JSON 字段，不另做 protobuf。

命令名：

| 命令 | 方法 |
|---|---|
| 会话状态 | `v1.session.status` |
| 登录 / 登出 | `v1.session.login` / `v1.session.logout` |
| 连接 / 断开 / 链路状态 | `v1.link.connect` / `v1.link.disconnect` / `v1.link.status` |
| 选路 / 设备列表 | `v1.route.select` / `v1.route.devices` |
| 状态与流量通知 | `v1.event.status` / `v1.event.traffic` |

`v1.link.connect` 和 `v1.link.disconnect` 的参数里带客户端请求号。服务记住已完成的请求号，重复投递直接返回上一次的结果。

考虑过的做法：继续让窗口打 HTTP；用 ugxpc；用只支持 Rust 的 tarpc。HTTP 换系统就要改地址和鉴权，ugxpc 的 Windows 进程通道还没接通，tarpc 会把 Go 服务绑死。控制命令数量少，长度前缀 JSON 足够。

### 2. 传输按系统分成四份，命令名只有一份

| 范围 | 传输 | 代码怎么放 |
|---|---|---|
| Windows | 命名管道 `\\.\pipe\ugreenconnect-control` | Go 服务端单独实现。DACL 只含当前用户和 SYSTEM，并拒绝远程客户端 |
| macOS、Linux | `{runtimeDir}/control.sock`，模式 `0600` | 一份 Unix 监听。接受连接后核对 peer UID |
| Android | 进程内调用 | 不监听桌面端点。LocalSocket 只负责把 fd 交给 Core |
| iOS | App 共享区里的同一组 JSON 命令 | 主 App 与网络扩展各一份适配。扩展持有隧道 |

Rust 客户端第一段只实现 Windows 管道。macOS 和 Linux 以后走同一套帧解析，只换拨号。

### 3. hello 用启动口令，而不是把 19090 的 Bearer 原样搬过来

Host 启动时生成口令，写到 `{runtimeDir}/control.token`，文件模式 `0600`。连接上的第一个请求必须是：

```json
{"jsonrpc":"2.0","id":1,"method":"hello","params":{"v":1,"token":"<token>"}}
```

成功之后这条连接才能调用上表里的方法。通知不带 id。连接断开后，未完成的调用失败；下次连接重新 hello。

桌面端点不监听 TCP。Core 现有的 `-ext-ctl-pipe` / `-ext-ctl-unix` 仍只由 Host 拨号，状态响应里不把该地址返回给窗口。

### 4. 第一段挂在现有 Host 进程上

不新开 Windows 服务。现有 `UgreenConnectHost` 在继续听 `19090` 的同时听命名管道。管道里的状态、连接、断开直接调用现在的 Host 处理函数。登录、选路、事件通知留到窗口要接的时候再暴露到管道上；在那之前这些方法返回 JSON-RPC method not found，调用方仍走 `19090`。

Rust 客户端放在 `crates/ipc-client`。它负责拨号、读口令、hello、三个方法、断线失败。契约测试用一个临时管道对打 Go 服务端和 Rust 客户端。

Tauri 窗口排在这组测试通过之后。第一扇窗口只显示状态，并提供连接和断开。

### 5. 手机不提前抽象成桌面客户端

Android 继续嵌入 Core。以后的页面调用进程内适配器，适配器再进现在的 Host/Core 入口。iOS 要等网络扩展的进程模型单独开 change，本设计不假定 Go Core 能链进扩展。

## Risks / Trade-offs

- [JSON 没有独立 schema 编译] → 第一段用 Go 与 Rust 对打的契约测试锁住 hello 和三个方法的字段。
- [管道和 `19090` 同时能下连接命令] → 两个入口调用同一套 Host 状态机；请求号只约束管道上的重复投递。窗口切换完成前不关闭 `19090`。
- [Unix 控制器今天不校验 secret，且模式过宽] → 本段不改 Core 控制器。收成服务私有并改为 `0600` 加 secret 时单独验收。
- [iOS 扩展可能放不下现有 Go Core] → 命令名先固定。扩展里跑什么实现，到 iOS change 再定。

## Migration Plan

1. Windows Host 增加管道监听和 `control.token`。`19090` 保持原样。
2. Rust 客户端与 Go 服务端用契约测试证明 hello、状态、连接、断开、错误口令和断线。
3. 增加只含状态和两个按钮的 Tauri 窗口，窗口只链接 Rust 客户端。
4. 页面补齐登录、选路和事件后，再让窗口脱离 `19090`，然后关闭该 API。
5. macOS 与 Linux 复用帧和 Unix 传输。Android 接进程内适配器。iOS 另开 change。

回退：停用管道监听即可。`19090` 和现有 .NET 窗口在第 4 步之前仍然是可用入口。

## Open Questions

无。管道名、口令文件位置、第一段方法范围和进程模型已在上面定死。iOS 扩展内部用哪一种语言实现隧道，不改变本规格和任务顺序。
