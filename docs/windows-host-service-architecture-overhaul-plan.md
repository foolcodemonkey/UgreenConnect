# Windows Host 服务化彻底改造方案

## 1. 目标

本文定义一版一步到位的 Windows 架构改造方案。

改造目标不是继续修补当前 `UI 唤醒 Host` 链路，而是直接把 Windows 端改造成：

- `UgreenConnectHost` 为长期驻留的 Windows 后台服务进程
- `UgreenConnectUI` 为纯客户端
- `UgreenConnectCore` 继续由 Host 管理
- 安装完成后自动创建并启动 Host 服务
- 卸载时自动停止并删除 Host 服务，同时清理其运行时遗留
- 该改造严格限定在 Windows 端，不影响 Android 端现有架构

## 2. 当前架构问题

当前 Windows 端的问题不是一个点，而是生命周期模型本身不稳定。

当前模型大致是：

- UI 负责唤醒 Host
- UI 负责判断 Host 是否还活着
- UI 某些场景还会尝试带走 Host
- Host 又自己持有 API、Core、MQTT、消息泵、登录态和连接态

这种半耦合模型会反复制造下面这些故障：

- UI 无法唤醒 Host
- Host 已运行但 UI 误判为未运行
- `host.lock` / `host-runtime.json` 脏状态导致判断错误
- UI 启动、关闭、崩溃、升级会扰动后台控制面
- Host 启动慢一点，UI 就先超时，再误判失败
- Host 和 UI 的责任边界不清，排障很难收敛

当前这类故障不是“再补一个兜底”能从根解决的。

## 3. 根本设计判断

对于当前产品，Host 天然属于后台控制面，而不是 UI 的子进程。

原因很简单：

- Host 维护登录态
- Host 维护 MQTT 连接
- Host 维护 message pull
- Host 维护路由收敛和 ACC 状态
- Host 管理 Core 生命周期

这些都不是窗口进程应拥有的职责。

因此 Windows 端最合理的最终模型是：

- Host 服务化
- UI 客户端化
- Core 继续作为 Host 的受控子进程

这和 Clash 类产品的“后台守护进程 + 前台控制台”模型是一致的。

## 4. 改造后的目标架构

### 4.1 进程职责

#### Host 服务进程

`UgreenConnectHost` 改造成 Windows Service，负责：

- 暴露本地控制 API，例如 `127.0.0.1:19090`
- 管理登录态与鉴权 session
- 管理 MQTT gateway / message pull / ACC / route resolver
- 生成和应用 Core 配置
- 启动、停止、重载 `UgreenConnectCore`
- 持久化运行状态、日志、故障快照

#### Core 进程

`UgreenConnectCore` 继续作为数据面进程，由 Host 负责：

- 启动
- 停止
- 重启
- 配置热更新
- 健康检查

Core 不直接暴露给 UI。

#### UI 进程

`UgreenConnectUI` 改造成纯客户端，只负责：

- 登录页
- 连接页
- 节点/状态展示
- 用户交互与配置修改
- 调用本地 Host API

UI 不再负责：

- 拉起 Host
- 杀掉 Host
- 读 `host.lock`
- 读 `host-runtime.json`
- 判断 Host 是否“应该存在”

### 4.2 生命周期关系

改造后生命周期关系应当是：

- Windows 启动服务管理器
- 服务管理器启动 `UgreenConnectHost`
- Host 自己初始化 API / MQTT / Core 控制面
- UI 打开时只连接本地 Host API
- UI 关闭时 Host 不退出
- 用户显式选择“退出并停止服务”时，才由 UI 请求 Host 停服务

## 5. 服务模式设计

### 5.1 服务类型

Windows 端采用标准 Windows Service。

推荐：

- 服务名：`UgreenConnectHost`
- 显示名：`UgreenConnect Host`
- 启动类型：`Automatic` 或 `Automatic (Delayed Start)`

不建议继续依赖：

- 登录项拉起
- UI 自己 `Process.Start`
- 计划任务模拟服务

### 5.2 服务入口

`UgreenConnectHost.exe` 本身支持双模式：

- 控制台模式
- 服务模式

建议保留：

- `-service install`
- `-service uninstall`
- `-service start`
- `-service stop`
- `-service status`
- `-service run`

其中：

- 安装程序调用 `-service install`
- Windows SCM 调用 `-service run`
- 开发态仍可直接前台运行 `UgreenConnectHost.exe`

### 5.3 服务启动后的行为

服务启动成功后，Host 应立即完成：

1. 创建并监听本地 API
2. 加载本地配置和会话
3. 初始化 MQTT gateway
4. 初始化 message pump
5. 初始化 route resolver
6. 准备 Core 控制能力
7. 进入长期服务状态

注意：

- API 可先于全部后台依赖 ready
- 但 `/runtime/status` 必须能反映真实 bootstrap 进度

## 6. 安装与卸载方案

### 6.1 安装成功后的行为

安装程序应在文件拷贝完成后执行以下流程：

1. 写入程序文件
2. 写入默认配置
3. 注册 `UgreenConnectHost` 服务
4. 设置服务启动类型
5. 启动服务
6. 等待服务进入 `Running`
7. 验证本地 `/health`
8. 再允许 UI 首次打开

也就是说：

- 安装完成后应是“服务已运行”
- UI 不再承担“首次唤醒服务”的职责

### 6.2 升级安装

升级安装流程应明确：

1. 停止旧服务
2. 停止旧 Host 管理的 Core
3. 替换文件
4. 如有需要迁移配置
5. 重启服务
6. 校验 `/health`

升级过程中不得依赖：

- UI 是否正在运行
- UI 是否能辅助关闭 Host

### 6.3 卸载行为

卸载时必须显式处理服务生命周期。

卸载流程：

1. 请求停止 `UgreenConnectHost` 服务
2. 等待 Host 自己停止 Core
3. 若超时，则由卸载器强制终止残留 Host/Core
4. 删除 Windows Service 注册
5. 删除程序目录
6. 删除运行时文件

建议清理内容包括：

- `host.lock`
- `host-runtime.json`
- 日志目录
- 本地缓存与快照

若产品有“保留用户配置”选项，则需明确哪些配置保留、哪些运行态删除。

## 7. UI 改造方案

### 7.1 UI 职责收缩

UI 启动流程改成：

1. 调用本地 `/health`
2. 若成功：
   - 继续调用 `/runtime/status`
   - 进入主页面
3. 若失败：
   - 提示“后台服务未启动”或“后台服务异常”
   - 可提供“尝试启动服务”按钮

UI 不再做：

- `Process.Start(UgreenConnectHost.exe)`
- 读 `host.lock`
- 读 `host-runtime.json`
- 猜测哪个 PID 是 Host

### 7.2 UI 关闭行为

关闭 UI 只关闭 UI。

不再：

- 自动调 `/host/shutdown`
- 自动杀 Host 进程
- 自动清理 runtime 文件

如产品需要，可单独提供：

- `退出 UI`
- `停止后台服务`
- `退出并停止代理`

这三者语义必须分开。

### 7.3 UI 错误文案重构

必须拆分以下状态：

#### 本地服务不可达

文案：

- `后台服务未启动`
- `后台服务不可用`

#### 本地服务启动中

文案：

- `后台服务初始化中`

#### 上游控制面不可达

文案：

- `网络异常，控制服务不可达`

不能再把所有问题都显示成：

- `服务暂未就绪，正在重新连接`

## 8. Host 改造方案

### 8.1 删除 UI 拥有关系

Windows 端 Host 需要移除对 UI 的拥有假设。

需要删除或降级的逻辑包括：

- `parent-pid watchdog`
- “父进程退出则 Host 自杀”
- “UI 关闭时顺手停 Host”

这些逻辑在服务架构下不再成立。

### 8.2 单实例机制

服务化后，单实例的主判据应为：

- SCM 保证单服务实例
- Host API 监听端口唯一

`host.lock` / `host-runtime.json` 不应再承担实例仲裁职责。

它们最多保留为：

- 调试信息
- 崩溃现场辅助信息

### 8.3 状态模型

Host 需要对外暴露更清晰的服务状态：

- `HOST_API_READY`
- `MQTT_READY`
- `MQTT_DEGRADED`
- `CORE_READY`
- `READY`
- `DEGRADED`

以及连接状态：

- `DISCONNECTED`
- `REGISTERING_DEVICE`
- `FETCHING_LINKS`
- `CONNECTED_CONTROL`
- `ROUTE_TABLE_SYNCING`
- `CONNECTED`
- `DEGRADED`

UI 只消费这些状态，不再推断后台行为。

### 8.4 会话与心跳

Host 服务化后，登录态模型也应收敛：

- 本地 session 由 Host 持有
- heartbeat 失败不应直接等价于“UI 必须回登录页”
- 会话是否失效，必须由明确的 auth 语义判断

这是服务化后最应该顺手修正的一块。

## 9. Core 管理模型

### 9.1 Host 对 Core 的职责

Host 服务化后，对 Core 的职责更明确：

- 开机后不一定立即拉起 Core
- 当需要代理能力时启动 Core
- Core 异常退出时由 Host 决定是否拉起
- Core 配置统一由 Host 下发

### 9.2 Core 生命周期不再由 UI 干预

UI 不再：

- 直接决定 Core 是否启动
- 直接触碰 Core 配置文件
- 直接调用 Core 控制接口

UI 只能通过 Host 的 API 请求：

- connect
- disconnect
- reload
- stop data plane

## 10. Android 不受影响的隔离策略

这是本方案的硬约束。

### 10.1 仅 Windows 服务化

Windows 服务化必须只在 Windows 端生效。

具体要求：

- 服务安装/卸载逻辑只放在 `service_windows.go`
- Windows SCM 相关逻辑使用 Windows build tag 隔离
- Android 不引入任何 Service Manager 语义

### 10.2 Android 保持现有宿主模型

Android 当前 Host / UI / tun / bridge 的关系不能被这次改造污染。

禁止：

- 在公共逻辑中默认依赖 Windows 服务存在
- 把 Android 端也改成“常驻系统服务”思路
- 让 Android 去消费 Windows 专用状态码

### 10.3 共享代码边界

建议划分：

#### 平台无关层

- 登录态
- route resolver
- ACC
- message pump
- Core 配置生成
- connect 状态机

#### Windows 专属层

- Windows Service 安装/启动/停止/删除
- SCM 交互
- 安装器联动
- UI 与服务的连接方式

#### Android 专属层

- tun fd bridge
- Android attach/detach
- Android lifecycle integration

### 10.4 代码组织要求

建议新增：

- `service_windows.go`
- `service_windows_install.go`
- `service_windows_runtime.go`
- `service_common.go`

避免把 Windows 服务逻辑继续塞进平台无关主流程。

## 11. 安装器改造要求

安装器必须从“拷贝应用 + 打开 UI”升级为“部署后台服务 + 可选打开 UI”。

建议安装器职责：

1. 检测旧版本服务
2. 停止旧服务
3. 部署新文件
4. 注册服务
5. 启动服务
6. 等待服务 ready
7. 可选启动 UI

建议卸载器职责：

1. 停止服务
2. 删除服务
3. 清理进程残留
4. 删除程序文件
5. 删除运行时残留

## 12. 迁移风险

### 12.1 用户认知变化

用户会从：

- “打开 UI 就启动代理”

切换到：

- “代理后台一直存在，UI 只是控制台”

这需要产品文案和交互跟上。

### 12.2 升级兼容

需要兼容：

- 老版本没有服务
- 机器上可能存在孤儿 Host
- 旧版 lock/runtime 文件脏数据

所以首次升级时要有一次性清理迁移逻辑。

### 12.3 权限与签名

Windows Service 安装、删除、启动、停止通常涉及管理员权限。

安装器必须明确：

- 需要管理员权限
- UI 不再承担权限提升职责

## 13. 一步到位实施清单

### 13.1 Host

1. 完整切换到 Windows Service 模式
2. 移除 `parent-pid` 生命周期依赖
3. API 成为唯一控制面入口
4. lock/manifest 降级为诊断信息

### 13.2 UI

1. 删除 Host 启动/关闭职责
2. 删除 PID/manifest/lock 判断逻辑
3. 只通过 `/health` 和 `/runtime/status` 判定服务状态
4. 拆分本地服务问题与上游服务问题文案

### 13.3 安装器

1. 安装即注册并启动服务
2. 卸载即停止并删除服务
3. 升级时正确处理旧服务和旧残留

### 13.4 平台隔离

1. 所有服务化逻辑使用 Windows build tag
2. 不改 Android lifecycle 契约
3. 不让 Android 依赖 Windows Service 状态

## 14. 推荐实施顺序

虽然目标是一部到位，但工程上仍建议按大块分层实施：

1. 先完成 Host 服务化和安装器联动
2. 再把 UI 改成纯客户端
3. 最后做文案、状态语义和升级迁移收尾

原因是：

- Host 服务化是根
- UI 客户端化是关系重构
- 文案和迁移是收尾

## 15. 最终结论

把 Windows 端改造成“Host 服务进程常驻后台，UI 不再负责唤醒 Host”的架构，是合理且必要的。

这不是为了优化一个点，而是为了从根上解决当前 Windows 端长期存在的生命周期问题。

结论可以压成三句：

- 当前 `UI 唤醒 Host` 模型不稳定，继续修补收益越来越低。
- Windows 端最合理的方向是 `Host 服务化 + UI 客户端化 + Core 受 Host 管理`。
- 该改造可以通过平台隔离严格限定在 Windows 端，不影响 Android 现有架构。
