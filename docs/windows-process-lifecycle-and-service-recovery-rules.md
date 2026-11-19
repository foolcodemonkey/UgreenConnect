# Windows 进程生命周期与服务自恢复规则

## 1. 文档目的

本文定义 Windows 端 `UgreenConnectUI`、`UgreenConnectHost`、`UgreenConnectCore` 三个进程的职责边界、打开关闭时序，以及当服务缺失时的自动恢复规则。

本文不是总体架构宣言，而是运行时规则文档。

目标是回答下面这些问题：

- 登录成功后关闭 UI，是否应该关闭所有进程
- 退出登录后，是否应该关闭所有进程
- 点击断开连接后，是否应该关闭 Core
- 点击关闭窗口，是否应该关闭 Host
- 如果 UI 打开时发现 Host 服务不存在，应该怎么办

## 2. 进程定义

### 2.1 UgreenConnectUI

`UgreenConnectUI` 是前台控制台。

职责：

- 展示登录界面、连接界面、设置界面
- 展示 Host 和 Core 的状态
- 向 Host 发控制命令

非职责：

- 直接拥有 Host 生命周期
- 直接拥有 Core 生命周期
- 直接判断 Host 是否“应该存在”

### 2.2 UgreenConnectHost

`UgreenConnectHost` 是 Windows 后台服务进程。

职责：

- 暴露本地 API
- 管理 session / 登录态
- 管理 MQTT、message pull、ACC、route resolver
- 管理 Core 生命周期
- 管理连接状态机

### 2.3 UgreenConnectCore

`UgreenConnectCore` 是数据面进程。

职责：

- 代理转发
- tun / dns / tunnel / traffic

非职责：

- 不持有登录态
- 不直接被 UI 管理

## 3. 总体设计原则

Windows 端必须遵循以下原则：

1. Host 是长期后台服务进程
2. UI 只是客户端
3. Core 由 Host 按需启动和停止
4. UI 关闭不等于 Host 停止
5. 登录态生命周期和 UI 生命周期分离
6. 数据面生命周期和登录态生命周期相关，但不与 UI 生命周期绑定

## 4. 服务优先原则

### 4.1 UI 启动时的第一原则

UI 启动时，不允许默认直接 `Process.Start(UgreenConnectHost.exe)`。

必须按以下优先级处理：

1. 查询本地 `/health`
2. 查询 Windows 服务 `UgreenConnectHost`
3. 若服务存在但未运行，则启动服务
4. 若服务不存在，则重新注册服务并启动服务
5. 只有开发调试模式下，才允许 fallback 为 detached 进程拉起

### 4.2 服务不存在时的规则

新增硬规则：

- **如果 UI 打开时查找服务找不到，不能直接 fallback 拉起普通 Host 进程**
- **必须先重新注册服务，再通过服务方式唤醒 Host**

也就是说：

- `service missing` = 安装状态异常 / 服务注册丢失
- 处理动作 = `reinstall service -> start service`
- 不是 `Process.Start(host.exe)`

### 4.3 为什么必须这样

如果服务不存在时直接 fallback 拉起普通 Host 进程，会重新回到旧问题：

- Host 不是服务，只是游离后台进程
- UI 再次承担生命周期职责
- 升级/卸载/清理时服务状态和真实进程状态再次脱节

因此，服务缺失场景必须走“自恢复服务注册”，而不是“回退到旧架构”。

## 5. 推荐的启动规则

### 5.1 UI 启动

UI 启动时执行以下逻辑：

1. `GET /health`
2. 如果健康：
   - 直接进入 UI
3. 如果不健康：
   - 查询 `UgreenConnectHost` 服务
4. 如果服务存在：
   - 启动服务
   - 轮询 `/health`
5. 如果服务不存在：
   - 调用 `UgreenConnectHost.exe -service install ...`
   - 然后启动服务
   - 轮询 `/health`
6. 若仍失败：
   - 明确显示“后台服务启动失败”

### 5.2 安装成功后的期望状态

安装完成后：

- 服务应已注册
- 服务应已启动
- UI 打开时不应该再承担首次唤醒职责

也就是说，理想情况下 UI 只是连接现成服务。

## 6. 关闭规则

### 6.1 关闭 UI 窗口

关闭 UI 窗口时：

- 只关闭 `UgreenConnectUI`
- 不关闭 `UgreenConnectHost`
- 不关闭 `UgreenConnectCore`

原因：

- UI 不是后台拥有者
- 关闭窗口只是退出控制台
- 后台代理和控制面是否继续运行，不应由窗口关闭决定

### 6.2 退出 UI 应用

如果只是退出 UI 程序本身：

- 仍然只退出 UI
- Host 保持
- Core 保持当前状态

## 7. 登录态规则

### 7.1 登录成功

登录成功后：

- Host 持有 session
- UI 进入已登录界面
- Core 不必因为登录成功自动启动

只有用户真正点击连接，才按需使用 Core。

### 7.2 退出登录

退出登录时，规则如下：

1. 若当前已连接：
   - 先断开连接
2. 停止 Core
3. 清理 session / token / 用户态缓存
4. Host 保持运行
5. UI 回登录页

也就是说：

- `logout` 不等于停 Host
- `logout` 等于“结束当前用户会话，并停掉数据面”

### 7.3 为什么退出登录不关 Host

因为：

- Host 是服务进程
- Host 负责后台控制能力
- 退出登录只表示用户会话失效

如果 logout 直接关 Host，会让：

- 下次打开 UI 又走冷启动
- 服务化架构失去意义

## 8. 连接规则

### 8.1 点击连接

点击连接时：

1. Host 检查 session 是否有效
2. 若 Core 未启动，则启动 Core
3. 进入连接状态机
4. 建立控制面 / 数据面

### 8.2 点击断开连接

点击断开连接时，推荐规则是：

1. 停止当前连接
2. 停止 link / data plane
3. 停止 Core 进程
4. Host 保持运行
5. 状态变为 `DISCONNECTED`

这意味着：

- `disconnect` 后，Host 仍在
- `disconnect` 后，Core 应退出

### 8.3 为什么断开后建议停 Core

因为 Core 是数据面进程。

断开后如果仍保留 Core 常驻：

- 资源占用更高
- 状态更复杂
- “断开但仍保留数据面”语义不干净

所以更合理的方式是：

- 有连接时启动 Core
- 断开后停止 Core

## 9. Host 停止规则

### 9.1 什么时候允许停 Host

只在以下场景允许停止 Host：

1. 用户显式选择“停止后台服务”
2. 卸载程序
3. Windows SCM 停止服务
4. 系统关机/重启

### 9.2 停 Host 的动作

停 Host 时必须按顺序：

1. 停止接收新请求
2. 停止 message pump / MQTT / route resolver
3. 停止 Core
4. 停止 API server
5. 退出 Host 进程

## 10. 卸载规则

卸载时必须：

1. 停止 Host 服务
2. 等待 Host 自己停 Core
3. 删除服务注册
4. 清理残留 Host/Core 进程
5. 清理 `host.lock` / `host-runtime.json`
6. 删除程序文件

卸载不允许留下：

- 残留 Windows 服务
- 残留 Host 进程
- 残留 Core 进程

## 11. 服务缺失自恢复规则

### 11.1 触发场景

当 UI 启动时，如果：

- `/health` 不通
- `sc query UgreenConnectHost` 返回 `1060`

说明服务不存在。

### 11.2 正确动作

必须执行：

1. 重新注册服务
2. 启动服务
3. 轮询 `/health`

伪流程：

1. `UgreenConnectHost.exe -service install ...`
2. `sc start UgreenConnectHost`
3. wait `/health`

### 11.3 错误动作

以下动作属于错误设计：

- 直接 `Process.Start(UgreenConnectHost.exe)`
- 不注册服务，只跑普通进程
- 让 UI 永久维持 detached fallback

### 11.4 detached fallback 的定位

detached fallback 只允许存在于：

- 开发调试环境
- 本地源码构建场景

不允许作为安装版默认行为。

## 12. 3 个进程的推荐最终时序

### 12.1 冷启动，用户打开 UI

1. UI 启动
2. 检查 Host `/health`
3. 若服务存在：
   - 启动服务
4. 若服务不存在：
   - 重新安装服务
   - 启动服务
5. Host 运行
6. UI 连接 Host API

### 12.2 用户登录

1. UI 发登录请求
2. Host 保存 session
3. UI 进入主界面
4. Core 仍可不启动

### 12.3 用户连接

1. Host 启动 Core
2. Host 执行连接状态机
3. 连接成功

### 12.4 用户断开连接

1. Host 停止连接
2. Host 停止 Core
3. Host 保持待命

### 12.5 用户退出登录

1. Host 断开连接
2. Host 停止 Core
3. Host 清 session
4. UI 回登录页
5. Host 继续运行

### 12.6 用户关闭 UI

1. UI 退出
2. Host 保持运行
3. Core 保持当前状态

### 12.7 用户停止服务

1. Host 停止 Core
2. Host 停止自身
3. 所有后台进程退出

## 13. 当前代码应向这个规则靠拢的方向

### 13.1 UI

UI 应该：

- 优先使用服务
- 服务不存在时自动重注册
- 不再在关窗时 shutdown Host

### 13.2 Host

Host 应该：

- 以服务进程为一等运行模式
- 断开连接后停 Core
- logout 时停 Core 但不关 Host

### 13.3 安装器

安装器应保证：

- 安装完成后服务已存在
- 卸载完成后服务已删除

## 14. 最终规则汇总

最终推荐规则如下：

1. 打开 UI：
   - 优先找服务
   - 找不到服务则重新注册服务并启动

2. 关闭 UI：
   - 只关闭 UI
   - 不关闭 Host
   - 不关闭 Core

3. 退出登录：
   - 断连接
   - 停 Core
   - 清 session
   - Host 不退出

4. 断开连接：
   - 停 Core
   - Host 不退出

5. 停止后台服务：
   - 停 Host
   - Host 停 Core

6. 卸载：
   - 停服务
   - 删服务
   - 清理残留进程

## 15. 结论

Windows 端更合理的模型不是“UI 唤醒 Host 进程”，而是：

- Host 作为服务长期存在
- UI 只是控制面
- Core 按连接状态按需启动和停止

并且必须补上一条硬规则：

- **当 UI 启动时发现服务不存在，不允许直接 fallback 普通 Host 进程**
- **必须先重新注册服务，再通过服务方式唤醒 Host**

这是 Windows 服务化架构真正闭环的关键。
