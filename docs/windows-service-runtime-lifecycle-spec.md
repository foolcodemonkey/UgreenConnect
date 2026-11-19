# Windows 服务运行时与三进程生命周期规范

## 1. 文档目标

本文定义 Windows 端以下三类进程的最终运行规则：

- `UgreenConnectUI`
- `UgreenConnectHost`
- `UgreenConnectCore`

本文解决的问题不是“某个按钮点了以后顺手关哪个进程”，而是彻底定义：

- 安装成功后后台服务如何存在
- UI 打开时如何查找和恢复 Host 服务
- UI 关闭时是否应影响后台
- 登录、登出、连接、断开各自应该如何影响 `Host/Core`
- 卸载时如何彻底清理服务和后台残留

本文是 Windows 端运行时规范。Android 不适用本规范。

## 2. 设计结论

Windows 端采用如下固定模型：

- `UgreenConnectHost` 是长期后台 Windows Service
- `UgreenConnectUI` 是纯客户端
- `UgreenConnectCore` 是 Host 管理的数据面子进程

三者的关系必须是：

- `UI` 不拥有 `Host`
- `Host` 拥有 `Core`
- `Core` 不直接暴露给 `UI`

因此：

- 关闭 UI，不应该默认关闭 Host
- 登录态，不应该绑定 UI 窗口生命周期
- 数据面生命周期，应绑定连接态，而不是绑定 UI

## 3. 三进程职责

### 3.1 UgreenConnectUI

`UgreenConnectUI` 只负责：

- 展示登录页、主页、设置页
- 调用 Host API
- 展示 Host/Core/连接状态

`UgreenConnectUI` 不负责：

- 直接拉起普通 Host 进程
- 直接 kill Host/Core
- 直接读 `host.lock` / `host-runtime.json` 作为主判据
- 推断“Host 应不应该存在”

### 3.2 UgreenConnectHost

`UgreenConnectHost` 是后台服务控制面，负责：

- 本地 API
- 登录态/session
- MQTT、message pull、ACC、route resolver
- Core 配置生成与应用
- Core 启动、停止、重启
- 运行时状态和日志

### 3.3 UgreenConnectCore

`UgreenConnectCore` 是数据面，负责：

- 代理
- tun
- dns
- tunnel
- traffic forwarding

`Core` 只由 `Host` 管理。

## 4. 服务优先与自恢复规则

### 4.1 核心原则

Windows 生产安装态必须是：

- 服务优先
- 服务自恢复
- 禁止退回旧的 UI 唤醒普通后台进程模型

### 4.2 UI 打开时的检查顺序

UI 启动后，必须按以下顺序处理：

1. 请求本地 `GET /health`
2. 如果健康，直接进入 UI
3. 如果不健康，查询 `UgreenConnectHost` 服务
4. 如果服务存在但未运行，则启动服务
5. 如果服务不存在，则重新注册服务，再启动服务
6. 启动后轮询 `/health`
7. 若仍失败，再显示“后台服务启动失败”

### 4.3 服务不存在时的硬规则

新增硬规则：

- **如果 UI 打开时查找服务找不到，不能直接 fallback 拉起普通 Host 进程**
- **必须先重新注册 `UgreenConnectHost` 服务，再通过服务方式唤醒 Host**

也就是说：

- `service missing` 的语义是“安装态/注册态损坏”
- 处理动作必须是“修复服务注册”
- 不能用 `Process.Start(UgreenConnectHost.exe)` 假装修复

### 4.4 detached fallback 的边界

仅允许以下场景使用 detached fallback：

- 本地开发调试
- 未安装的源码运行态
- 明确启用开发标志

生产安装态下：

- **服务缺失 -> 重新注册服务**
- **服务异常 -> 修复并启动服务**
- 不允许默认退回 detached Host

## 5. 安装与卸载规则

### 5.1 安装成功后的状态

安装成功后必须满足：

1. 文件已拷贝
2. `UgreenConnectHost` 服务已注册
3. 服务已启动
4. `/health` 已可访问

也就是说，用户首次打开 UI 时，理想情况应是：

- Host 服务已存在
- Host 服务已运行
- UI 只是连接服务

### 5.2 卸载规则

卸载时必须执行：

1. 停止 `UgreenConnectHost` 服务
2. 由 Host 优雅停止 `UgreenConnectCore`
3. 若超时，卸载器强制清理残留 `Host/Core`
4. 删除 Windows Service 注册
5. 删除运行时文件
6. 删除安装目录

至少清理：

- `host.lock`
- `host-runtime.json`
- Host/Core 进程残留

## 6. UI 生命周期规则

### 6.1 打开 UI

打开 UI：

- 只启动 `UI`
- 不决定 `Host` 生命周期
- 不决定 `Core` 生命周期

若 Host 服务不健康，UI 只负责触发服务恢复流程。

### 6.2 关闭 UI 窗口

关闭 UI 窗口时：

- 只关闭 `UgreenConnectUI`
- 不关闭 `UgreenConnectHost`
- 不关闭 `UgreenConnectCore`

原因：

- UI 不是后台拥有者
- 关闭窗口只是退出控制台
- 后台代理能力不应依赖窗口是否打开

### 6.3 退出 UI 应用

如果只是退出 UI 应用本身：

- 仍然只退出 UI
- Host 保持
- Core 保持当前状态

## 7. 登录态规则

### 7.1 登录成功

登录成功后：

- Host 持有 session
- UI 进入已登录界面
- 不要求立即启动 Core

只有点击连接时，才按需启动 Core。

### 7.2 退出登录

退出登录时：

1. 若已连接，先断开连接
2. 停止 `Core`
3. 清理 session/token/用户态缓存
4. `Host` 保持运行
5. UI 回登录页

也就是说：

- `logout` 不等于停 Host
- `logout` 等于“结束当前用户会话并停掉数据面”

### 7.3 为什么 logout 不停 Host

因为：

- Host 是后台服务
- Host 持有控制能力
- logout 只影响用户会话，不影响服务存在性

否则会退回旧问题：

- 每次重新打开 UI 都需要重新唤醒 Host
- 服务化失去意义

## 8. 连接与断开规则

### 8.1 点击连接

点击连接时：

1. Host 校验 session
2. 若 Core 未启动，则启动 Core
3. Host 驱动连接状态机
4. 建立控制面与数据面

### 8.2 点击断开连接

点击断开连接时，规范行为应为：

1. 停止当前连接
2. 停止数据面链路
3. 停止 `Core`
4. `Host` 保持运行
5. 状态切回 `DISCONNECTED`

也就是说：

- `disconnect` 后不应保留空转 Core
- `disconnect` 只影响数据面，不影响 Host 服务

### 8.3 为什么 disconnect 后建议停 Core

原因：

- Core 是数据面进程
- 断开后继续空转 Core，资源占用更高
- 状态语义不干净

更合理的是：

- 有连接时启动 Core
- 断开后停止 Core

## 9. Host 停止规则

### 9.1 允许停止 Host 的场景

只允许以下场景停止 Host：

1. 用户显式点击“停止后台服务”
2. 卸载程序
3. Windows SCM 停止服务
4. 系统关机/重启

### 9.2 停止 Host 时的动作

停止 Host 时必须按顺序：

1. 停止接收新的 UI 控制请求
2. 停止连接状态机
3. 停止 `Core`
4. 停止 MQTT/message pull/后台任务
5. 清理运行态
6. Host 自身退出

## 10. 推荐的按钮语义

为了避免 UI 文案和运行时行为再次混乱，建议产品语义固定如下：

### 10.1 关闭窗口

- 只关闭 UI

### 10.2 断开连接

- 断开连接
- 停 Core
- Host 保持

### 10.3 退出登录

- 断开连接
- 停 Core
- 清 session
- Host 保持
- UI 回登录页

### 10.4 停止后台服务

- 停 Host
- 停 Core
- 后台全部退出

## 11. Windows 与 Android 边界

本规范只适用于 Windows。

不得把以下内容扩散到 Android：

- Windows Service
- SCM 安装/删除逻辑
- `sc.exe` 服务恢复
- Windows 安装器/卸载器行为

Android 继续沿用 Android 自己的前后台进程模型与组件模型。

## 12. 最终硬规则摘要

最终必须固定的硬规则如下：

1. `Host` 是后台服务，不是 UI 子进程
2. `UI` 关闭不影响 `Host`
3. `logout` 停 Core，不停 Host
4. `disconnect` 停 Core，不停 Host
5. 安装成功后服务必须已注册并已启动
6. 卸载时必须停服务、删服务、清理残留
7. **UI 打开时如果服务找不到，必须重新注册服务并启动 Host**
8. **生产安装态不允许服务缺失时直接 fallback 到 detached Host**

