# Tasks

## 1. Control frame and hello

- [ ] 1.1 在 `UgreenConnectHost` 实现 4 字节大端长度加 JSON-RPC 2.0 帧，单帧上限 1 MiB。用单元测试验证超限帧、截断帧和合法请求被拒绝或解析。
- [ ] 1.2 启动时生成口令并写入 `{runtimeDir}/control.token`，文件模式 `0600`。用测试验证其他用户不可读，且服务重启会更换口令。
- [ ] 1.3 实现 `hello`：只有 `v=1` 且口令匹配的第一条请求可以打开会话。用测试验证错误口令、非首条 hello、首条就是 `v1.link.connect` 都会关闭连接且不执行命令。

## 2. Windows pipe on the existing Host

- [ ] 2.1 让现有 Host 进程监听 `\\.\pipe\ugreenconnect-control`，DACL 只含当前用户和 SYSTEM，并拒绝远程客户端。用测试或管道安全描述符检查验证远程打开失败、其他本地用户打开失败。
- [ ] 2.2 在已 hello 的会话上实现 `v1.session.status`、`v1.link.connect`、`v1.link.disconnect`，直接调用现有 Host 处理函数。用测试验证状态字段与 `19090` 的对应结果一致，且响应里没有可供窗口调用的 Core 控制器地址。
- [ ] 2.3 为连接和断开保存客户端请求号，同一请求号的重复投递返回上一次结果。用测试连续投递两次相同请求号，确认只产生一次连接或断开。
- [ ] 2.4 连接中途关闭时，未完成调用返回失败。用测试在命令返回前断开管道并观察失败。
- [ ] 2.5 确认 `127.0.0.1:19090` 仍可完成状态、连接和断开。用现有 Host API 测试或一次实请求验证未被管道监听移除。

## 3. Rust client

- [ ] 3.1 新增 `crates/ipc-client`，只实现 Windows 管道拨号、读取 `control.token`、hello 和上述三个方法。用 `cargo test` 验证错误口令失败、断线后调用失败。
- [ ] 3.2 增加 Go 服务端与 Rust 客户端的对打测试，覆盖 hello 成功、状态、连接、断开、重复请求号和断线。两端测试都通过才算完成。

## 4. Thin desktop shell

- [ ] 4.1 在第 3 组测试通过后新增 Tauri 窗口，只显示状态并提供连接、断开。窗口只调用 `crates/ipc-client`。手动打开窗口，确认页面上看不到管道名、套接字路径和端口。
- [ ] 4.2 登录、选路和流量通知仍走 `19090`，管道上的这些方法保持 method not found。用一次管道调用验证返回 method not found，并用 `19090` 验证登录入口仍在。

## 5. macOS and Linux socket

- [ ] 5.1 在 Host 上监听 `{runtimeDir}/control.sock`，模式 `0600`，接受后核对 peer UID。用测试验证其他 UID 的连接在任何命令之前被关闭。
- [ ] 5.2 Rust 客户端复用第 3 组的帧解析，只替换为 Unix 拨号。用与第 3.2 相同的对打用例在 macOS 或 Linux 上跑通。

## 6. Android in-process binding

- [ ] 6.1 在 Android App 内增加命令适配器，提交与桌面相同的命令名，不创建 `ugreenconnect-control` 管道或 `control.sock`。用测试或日志验证连接命令留在 App 进程内。
- [ ] 6.2 保持 VpnService 持有隧道，TUN fd 仍经现有 LocalSocket 在 App 内交给 Core。用现有 fd 传递测试验证命令载荷里没有文件描述符。

## Workflow follow-up

- 窗口改走控制通道并覆盖登录、选路、事件之后，再关闭 `127.0.0.1:19090` 并移除 `UgreenConnectUI`。
- iOS 网络扩展另开 change。命令名使用 `client-command-surface`，主 App 与扩展经 App 共享区通信，扩展持有隧道。
- 上述桌面切换完成并经过项目评审后，再 archive 本 change。
