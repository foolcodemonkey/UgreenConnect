# Windows 服务化运行时测试清单

## 1. 目标

本文用于验证以下目标是否已经真正落地：

- 安装后 `UgreenConnectHost` 以 Windows Service 形式存在
- UI 不再依赖 detached Host 作为默认运行模型
- 服务缺失时，UI 会自动重注册服务并启动 Host
- 关闭 UI 不影响后台 Host/Core
- 断开连接会停止 Core，但不停止 Host
- 退出登录会停止 Core、清 session，但不停止 Host
- 卸载会停止并删除服务，同时清理残留 Host/Core

## 2. 前置准备

测试前建议准备：

1. 一台干净的 Windows 测试机或虚拟机
2. 管理员权限
3. 新构建的安装包
4. PowerShell

建议测试目录：

- 安装目录：`C:\Program Files\UgreenConnect`
- 服务名：`UgreenConnectHost`
- Host API：`http://127.0.0.1:19090/health`

## 3. 基础检查命令

### 3.1 服务状态

```powershell
sc.exe query UgreenConnectHost
```

### 3.2 进程状态

```powershell
Get-Process UgreenConnectHost,UgreenConnectCore,UgreenConnectUI -ErrorAction SilentlyContinue
```

### 3.3 Host API 健康

```powershell
Invoke-WebRequest http://127.0.0.1:19090/health -UseBasicParsing
```

### 3.4 运行态

```powershell
Invoke-WebRequest http://127.0.0.1:19090/runtime/status -UseBasicParsing
```

## 4. 测试项 A：安装后服务是否已存在且已运行

### 步骤

1. 卸载旧版本
2. 确认机器上没有旧服务和旧进程
3. 安装新版本
4. 不打开 UI，先检查服务状态

### 验证

执行：

```powershell
sc.exe query UgreenConnectHost
Get-Process UgreenConnectHost,UgreenConnectCore -ErrorAction SilentlyContinue
Invoke-WebRequest http://127.0.0.1:19090/health -UseBasicParsing
```

### 预期

- `UgreenConnectHost` 服务存在
- 服务状态为 `RUNNING`
- `UgreenConnectHost.exe` 已存在
- `19090` `/health` 可访问
- 此时 UI 即使未打开，Host 也已经在后台运行

## 5. 测试项 B：打开 UI 时不再默认唤醒 detached Host

### 步骤

1. 在测试项 A 基础上，直接启动 UI
2. 观察 UI 是否能正常进入
3. 检查是否新增多余的 `UgreenConnectHost.exe`

### 验证

执行：

```powershell
Get-Process UgreenConnectHost,UgreenConnectUI -ErrorAction SilentlyContinue
```

并查看：

- `C:\Program Files\UgreenConnect\logs\ui.log`

### 预期

- UI 直接连接现有服务
- 不应因为打开 UI 再额外生成一个 detached Host
- `ui.log` 不应出现“fallback to detached launch”作为默认路径

## 6. 测试项 C：服务缺失时 UI 是否自动重注册服务

### 步骤

1. 保留安装目录文件
2. 手工删除服务注册
3. 停掉当前 Host/Core
4. 再打开 UI

### 操作

```powershell
sc.exe stop UgreenConnectHost
sc.exe delete UgreenConnectHost
taskkill /F /IM UgreenConnectHost.exe /T
taskkill /F /IM UgreenConnectCore.exe /T
```

然后启动 UI。

### 验证

执行：

```powershell
sc.exe query UgreenConnectHost
Get-Process UgreenConnectHost,UgreenConnectCore,UgreenConnectUI -ErrorAction SilentlyContinue
Invoke-WebRequest http://127.0.0.1:19090/health -UseBasicParsing
```

并查看：

- `C:\Program Files\UgreenConnect\logs\ui.log`

### 预期

- UI 会尝试重新注册 `UgreenConnectHost` 服务
- 服务重新出现
- Host 服务启动成功
- `/health` 恢复可访问
- 生产安装态下，不应直接退回 detached Host 默认模型

## 7. 测试项 D：关闭 UI 不影响 Host

### 步骤

1. 保证服务与 UI 都正常
2. 关闭 UI 窗口
3. 检查 Host 是否仍在

### 验证

```powershell
Get-Process UgreenConnectHost,UgreenConnectCore,UgreenConnectUI -ErrorAction SilentlyContinue
Invoke-WebRequest http://127.0.0.1:19090/health -UseBasicParsing
```

### 预期

- `UgreenConnectUI.exe` 退出
- `UgreenConnectHost.exe` 仍在
- `/health` 仍正常
- 若此时之前已连接，Core 是否存在取决于连接状态，不因 UI 关闭直接被带走

## 8. 测试项 E：断开连接是否只停 Core

### 步骤

1. 启动 UI 并登录
2. 点击连接，等待连接成功
3. 确认 `UgreenConnectCore.exe` 已存在
4. 点击断开连接
5. 再检查进程

### 验证

```powershell
Get-Process UgreenConnectHost,UgreenConnectCore -ErrorAction SilentlyContinue
Invoke-WebRequest http://127.0.0.1:19090/runtime/status -UseBasicParsing
```

### 预期

- 连接成功时：`Host` + `Core` 都存在
- 断开后：`UgreenConnectCore.exe` 退出
- `UgreenConnectHost.exe` 保持
- Host 状态为可继续待命，而不是彻底停止

## 9. 测试项 F：退出登录是否停 Core 但不关 Host

### 步骤

1. 启动 UI 并登录
2. 点击连接
3. 点击退出登录

### 验证

```powershell
Get-Process UgreenConnectHost,UgreenConnectCore,UgreenConnectUI -ErrorAction SilentlyContinue
Invoke-WebRequest http://127.0.0.1:19090/runtime/status -UseBasicParsing
```

### 预期

- 退出登录后，UI 回登录页
- `UgreenConnectCore.exe` 退出
- `UgreenConnectHost.exe` 保持
- Host 仍能接受下一次登录，而不是被一并关掉

## 10. 测试项 G：重新连接是否能重新拉起 Core

### 步骤

1. 在测试项 E 或 F 后，保证 `Core` 已退出但 `Host` 还在
2. 再次点击连接

### 验证

```powershell
Get-Process UgreenConnectHost,UgreenConnectCore -ErrorAction SilentlyContinue
Invoke-WebRequest http://127.0.0.1:19090/runtime/status -UseBasicParsing
```

### 预期

- `Host` 会重新拉起 `Core`
- 连接可恢复成功
- 不需要重启 UI 或 Host

## 11. 测试项 H：卸载是否删服务并清残留

### 步骤

1. 安装并至少启动过一次 UI/连接
2. 关闭 UI
3. 执行卸载

### 验证

```powershell
sc.exe query UgreenConnectHost
Get-Process UgreenConnectHost,UgreenConnectCore,UgreenConnectUI -ErrorAction SilentlyContinue
```

### 预期

- `sc.exe query UgreenConnectHost` 返回 `1060`
- `UgreenConnectHost.exe` 不存在
- `UgreenConnectCore.exe` 不存在
- 安装目录已被删除或仅保留预期残留

## 12. 日志重点

测试时重点查看：

- `C:\Program Files\UgreenConnect\logs\ui.log`
- `C:\Program Files\UgreenConnect\logs\host.log`

### 重点关键词

服务恢复链路：

- `Host service already running`
- `Host service not running, requesting service start`
- `Host service missing, reinstalling service`
- `Host service reinstall succeeded`

错误路径：

- `fallback to detached launch`
- `Host service reinstall failed`
- `Host health not observed`

Core 生命周期：

- `StartCore begin`
- `STOPPING_CORE`
- `core controller ready after restart`

## 13. 建议测试顺序

建议按下面顺序跑，效率最高：

1. 测试项 A：安装后服务状态
2. 测试项 B：UI 正常连接服务
3. 测试项 D：关闭 UI 不影响 Host
4. 测试项 E：断开连接停 Core
5. 测试项 F：退出登录停 Core 不停 Host
6. 测试项 G：重新连接重新拉起 Core
7. 测试项 C：删服务后 UI 自动重注册
8. 测试项 H：卸载清理

