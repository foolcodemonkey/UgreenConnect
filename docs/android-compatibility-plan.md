# UgreenConnect 安卓兼容方案

> 基于当前 `D:\workspace\mihomo\src` 代码库的完整安卓适配方案
>
> 最后更新：2026-05-27

---

## 目录

1. [项目全景分析](#1-项目全景分析)
2. [Windows 与 Android 架构对比](#2-windows-与-android-架构对比)
3. [Android 端已有代码分析](#3-android-端已有代码分析)
4. [UgreenConnectHost 安卓适配现状](#4-ugreenconnecthost-安卓适配现状)
5. [UgreenConnectCore 安卓适配现状](#5-ugreenconnectcore-安卓适配现状)
6. [Android 端完整连接流程](#6-android-端完整连接流程)
7. [需要补充/修改的文件清单](#7-需要补充修改的文件清单)
8. [实施路线图](#8-实施路线图)
9. [构建与交付](#9-构建与交付)
10. [调试指南](#10-调试指南)
11. [风险与注意事项](#11-风险与注意事项)

---

## 1. 项目全景分析

### 1.1 项目结构总览

```
D:\workspace\mihomo\src\
├── UgreenConnectCore/          # 核心数据面引擎 (Go)
│   ├── main.go                # Core 入口
│   ├── tunnel/                # 隧道/数据面
│   ├── listener/              # 监听器（含 TUN）
│   │   └── sing_tun/          # TUN 实现（含 Android 分支）
│   ├── third_party/sing-tun/  # TUN 第三方库（含 Android 支持）
│   ├── adapter/               # 适配器
│   ├── common/                # 公共工具
│   ├── config/                # 配置
│   ├── dns/                   # DNS
│   ├── rules/                 # 规则引擎
│   └── transport/             # 传输层（含 GLX）
│
├── UgreenConnectHost/          # 控制面编排器 (Go)
│   ├── main.go                # Host 入口（4290 行，核心编排逻辑）
│   ├── ctrl_plane.go          # 控制面 API 交互 + Core YAML 渲染
│   ├── route_resolver.go      # 路由解析器
│   ├── glx_*.go               # GLX 协议实现
│   ├── mqtt_gateway_embedded.go  # MQTT 网关（嵌入式，在 Host 进程内运行）
│   ├── mqtt_gateway_adapter.go   # MQTT 网关适配器接口
│   ├── mqtt_gateway_http_client.go # MQTT HTTP 客户端
│   ├── mqtt_compat.go         # MQTT 兼容层
│   ├── platform_overrides.go  # 平台覆盖（已有 Android 分支）
│   ├── tun_fd_android.go      # Android TUN fd 接收/管理（已有）
│   ├── tun_fd_stub.go         # 非 Android 平台桩
│   ├── vpn_protect_android.go # Android VPN protect（已有）
│   ├── vpn_protect_stub.go    # 非 Android 平台桩
│   ├── pipe_windows.go        # Windows 命名管道
│   ├── pipe_other.go          # 其他平台管道
│   ├── service_windows.go     # Windows 服务
│   └── service_other.go       # 其他平台服务
│
├── UgreenConnectUI/            # Windows 桌面 UI (C# WinUI3)
│   ├── MainWindow.xaml.cs     # 主窗口
│   ├── Pages/                 # 页面
│   ├── Services/              # 服务（HostApiClient, AuthService 等）
│   ├── Models/                # 数据模型
│   └── Infrastructure/        # 基础设施
│
├── android_ugreenconnect/      # Android 宿主 App (Kotlin)
│   ├── app/src/main/java/.../
│   │   ├── MainActivity.kt    # 主 Activity
│   │   ├── UgreenConnectApp.kt # Application
│   │   ├── network/           # 网络层（API 调用）
│   │   ├── runtime/           # 运行时管理（Host 进程启动/安装）
│   │   ├── service/           # 服务（HostService, VpnService）
│   │   ├── vpn/               # VPN 管理（TUN fd 传递）
│   │   ├── storage/           # 存储
│   │   ├── security/          # 安全
│   │   └── ui/                # Compose UI
│   └── app/build.gradle.kts   # 构建配置
│
├── docs/                      # 文档
│   ├── android-adaptation-plan.md
│   ├── android-debugging-guide.md
│   ├── mihomo-android-windows-tun-compare.md
│   └── windows-cc-nc-flow.md
│
├── build-android-arm64.ps1    # Android 构建脚本 (PowerShell)
├── build-android-arm64.sh     # Android 构建脚本 (Shell)
├── sync-android-assets.sh     # Android 资源同步脚本
└── build-all-release-x64.ps1  # Windows 构建脚本
```

### 1.2 核心架构

```
┌─────────────────────────────────────────────────────────────────┐
│                      Windows 架构                                │
│                                                                  │
│  UgreenConnectUI ──HTTP──▶ UgreenConnectHost ──pipe──▶ UgreenConnectCore
│       (C# WinUI3)              (Go)                    (Go)      │
│                                │                                 │
│                                ├── MQTT Gateway (嵌入式)          │
│                                ├── Route Resolver                │
│                                ├── Ctrl API / Business API       │
│                                └── GLX Data Plane                │
└─────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────┐
│                      Android 架构                                │
│                                                                  │
│  android_ugreenconnect ──HTTP──▶ UgreenConnectHost ──pipe──▶ UgreenConnectCore
│     (Kotlin/Compose)            (Go)                    (Go)      │
│         │                        │                                 │
│         ├── VpnService           ├── MQTT Gateway (嵌入式)          │
│         ├── TUN fd 传递          ├── Route Resolver                │
│         └── Host 进程管理        ├── Ctrl API / Business API       │
│                                  ├── GLX Data Plane                │
│                                  └── TUN fd 监听器                 │
└─────────────────────────────────────────────────────────────────┘
```

**重要说明：MQTT Gateway 是嵌入式在 UgreenConnectHost 进程内的**，不是独立进程。Android 端不需要单独管理 MQTT 进程。

---

## 2. Windows 与 Android 架构对比

### 2.1 核心差异

| 维度 | Windows | Android |
|------|---------|---------|
| **TUN 创建者** | UgreenConnectCore 通过 Wintun 自行创建 | Android 宿主 App 的 `VpnService.Builder.establish()` |
| **系统授权** | 管理员权限 + 驱动能力 | Android VPN 授权流程（用户弹窗确认） |
| **TUN 接入方式** | Core 自己创建 adapter/session | Core 消费已建立的 TUN fd（`file-descriptor`） |
| **路由接管** | `auto-route: true` 修改系统路由表 | `VpnService.Builder.addRoute()` 系统 VPN 语义 |
| **DNS 接管** | 网卡 DNS + `dns-hijack` | VPN 路由 + `dns-hijack` |
| **进程模型** | UI + Host + Core 三进程 | App + Host + Core 三进程（App 替代 UI） |
| **MQTT 部署方式** | 嵌入式在 Host 进程内 | 嵌入式在 Host 进程内（与 Windows 一致） |
| **App 控制** | 按进程排除 | 按 package / Android user 控制 |
| **前台服务** | 不需要 | Android 8+ 必须前台服务保活 |

### 2.2 连接流程对比

**Windows 连接流程：**
```
1. UI 点击连接
2. Host 应用最小配置（TUN 禁用）
3. Host 完成业务登录/注册
4. Host 获取 Ctrl 加速负载（Links）
5. Host 从 NC 解析本地 NEL
6. Host 等待 ACC 路由信息
7. Host 通过 MQTT 解析目标 SN → NEL
8. Host 渲染完整 Core YAML（含 TUN + GLX）
9. Core 重载配置，启用 TUN
10. 数据面就绪
```

**Android 连接流程（当前实现）：**
```
1. App 点击连接
2. App 申请 VPN 授权（VpnService.prepare）
3. App 启动/重启 Host 进程
4. App 刷新 Token
5. App 同步登录态到 Host
6. App 调用 HostConnectApi.connect()
7. Host 完成控制面连接（Ctrl/Links/ACC/NEL）
8. Host 进入 CONNECTED_CONTROL 状态
9. App 启动 VpnService → establish() 获取 TUN fd
10. App 通过 Unix socket 将 TUN fd 传给 Host
11. App 调用 HostTunApi.attach()
12. Host 渲染 Android 数据面 YAML
13. Host 重启 Core 并传入 inherited fd
14. 数据面就绪
```

### 2.3 关键区别

Android 相比 Windows 多了 **两个关键阶段**：

1. **VPN 授权阶段**：必须由 App 通过系统 VPN 授权流程
2. **TUN fd 传递阶段**：App 通过 `VpnService` 拿到 fd 后，通过 Unix socket + `SCM_RIGHTS` 传给 Host

Android 的 **控制面（CONNECTED_CONTROL）和数据面（CONNECTED）是分离的**，而 Windows 是同步的。

---

## 3. Android 端已有代码分析

### 3.1 android_ugreenconnect（Kotlin App）

#### 3.1.1 网络层 (`network/`)

| 文件 | 功能 | 状态 |
|------|------|------|
| `ApiConfig.kt` | API 配置（Base URL、Host API Secret） | ✅ 完整 |
| `ApiManager.kt` | OkHttp 封装（本地/远程 API 调用） | ✅ 完整 |
| `HostConnectivityProbe.kt` | 连接探测 | ✅ 完整 |
| `api/HostConnectApi.kt` | Host 连接/断开/状态 API | ✅ 完整 |
| `api/HostTunApi.kt` | TUN attach/detach API | ✅ 完整 |
| `api/HostSessionSync.kt` | 登录态同步到 Host | ✅ 完整 |
| `api/AuthApi.kt` | 认证 API | ✅ 完整 |
| `api/LoginApi.kt` | 登录 API | ✅ 完整 |
| `api/HeartbeatManager.kt` | 心跳管理 | ✅ 完整 |
| `api/AccountApi.kt` | 账户 API | ✅ 完整 |
| `api/TerminalApi.kt` | 终端 API | ✅ 完整 |
| `api/VersionApi.kt` | 版本 API | ✅ 完整 |

#### 3.1.2 运行时层 (`runtime/`)

| 文件 | 功能 | 状态 |
|------|------|------|
| `UgreenConnectHostProcess.kt` | Host 进程启动/停止管理 | ✅ 完整 |
| `UgreenConnectHostBootstrap.kt` | Host 启动引导文件生成 | ✅ 完整 |
| `UgreenConnectNativeBins.kt` | Native 二进制路径解析 | ✅ 完整 |
| `UgreenConnectRuntimeInstaller.kt` | 运行时文件安装（从 assets 复制） | ✅ 完整 |
| `UgreenConnectHostLog.kt` | Host 日志管理 | ✅ 完整 |
| `UgreenConnectRuntimeDiagnostics.kt` | 运行时诊断 | ✅ 完整 |
| `UgreenConnectMqttConfig.kt` | MQTT 配置管理（仅修改 mqtt-gateway.json 配置，不管理独立进程） | ✅ 完整 |

#### 3.1.3 VPN 层 (`vpn/`)

| 文件 | 功能 | 状态 |
|------|------|------|
| `UgreenConnectVpn.kt` | VPN 门面（授权/启动/停止/状态） | ✅ 完整 |
| `UgreenConnectVpnConfig.kt` | VPN 配置（地址/路由/DNS/MTU） | ✅ 完整 |
| `UgreenConnectVpnService.kt` | VpnService 实现（establish TUN） | ✅ 完整 |
| `UgreenConnectTunFdTransfer.kt` | TUN fd 通过 Unix socket 传递 | ✅ 完整 |
| `UgreenConnectVpnProtectServer.kt` | VPN protect 服务 | ✅ 完整 |
| `VpnProtectingSocketFactory.kt` | VPN protect SocketFactory | ✅ 完整 |

#### 3.1.4 服务层 (`service/`)

| 文件 | 功能 | 状态 |
|------|------|------|
| `UgreenConnectHostService.kt` | Host 前台服务 | ✅ 完整 |
| `UgreenConnectVpnService.kt` | VPN 前台服务 | ✅ 完整 |

#### 3.1.5 UI 层 (`ui/`)

| 文件 | 功能 | 状态 |
|------|------|------|
| `AppRootScreen.kt` | 根屏幕（登录/主页/设置导航） | ✅ 完整 |
| `login/LoginScreen.kt` | 登录界面 | ✅ 完整 |
| `main/MainHomeScreen.kt` | 主页（连接按钮/状态） | ✅ 完整 |
| `setting/SettingScreen.kt` | 设置界面 | ✅ 完整 |
| `splash/SplashScreen.kt` | 启动界面 | ✅ 完整 |

#### 3.1.6 构建配置

| 文件 | 功能 | 状态 |
|------|------|------|
| `build.gradle.kts` | 项目级构建 | ✅ 完整 |
| `app/build.gradle.kts` | App 模块构建（minSdk=24, targetSdk=34） | ✅ 完整 |
| `settings.gradle.kts` | 项目设置 | ✅ 完整 |
| `gradle.properties` | Gradle 属性 | ✅ 完整 |
| `AndroidManifest.xml` | 清单文件（权限/服务声明） | ✅ 完整 |

### 3.2 UgreenConnectHost 中的 Android 支持

#### 3.2.1 已有 Android 代码

| 文件 | 功能 | 状态 |
|------|------|------|
| `platform_overrides.go` | Android 启动引导/环境变量覆盖 | ✅ 完整 |
| `tun_fd_android.go` | Android TUN fd 接收/attach/detach/status API | ✅ 完整 |
| `tun_fd_stub.go` | 非 Android 平台桩 | ✅ 完整 |
| `vpn_protect_android.go` | Android VPN protect | ✅ 完整 |
| `vpn_protect_stub.go` | 非 Android 平台桩 | ✅ 完整 |
| `pipe_other.go` | 非 Windows 管道（Unix socket） | ✅ 完整 |
| `service_other.go` | 非 Windows 服务 | ✅ 完整 |
| `mqtt_gateway_embedded.go` | MQTT 网关嵌入式实现（在 Host 进程内运行） | ✅ 完整 |

#### 3.2.2 main.go 中的 Android 逻辑

`main.go` 中已有以下 Android 相关逻辑：

- **`applyCoreConfigAndroidConnectPhase()`** (line 2011): Android 控制面阶段，写入 generated/last-good 配置，但保持 Core 在 idle 状态
- **`resolveAndRegisterLocalNEL()`** (line 2133): 独立获取本机 NEL 并注册到 MQTT Gateway，与 ACC 配置解耦
- **`resolveNELFromNCEcAddr()`** (line 2315): 从 NC 节点解析本地 NEL
- **`resolveNELFromCtrlEcAddr()`** (line 2450): 从 Ctrl API 解析本地 NEL（备用）
- **`renderCoreConfigYAMLFromPayloadOpts()`** (ctrl_plane.go line 729): 支持 `androidInheritedTunFD` 渲染选项

#### 3.2.3 ctrl_plane.go 中的 Android 渲染

`ctrl_plane.go` 中已有 Android 渲染分支：

- `coreRenderOptions.androidInheritedTunFD` 控制 Android 模式
- Android 模式下：
  - `stack: system`
  - `file-descriptor: <fd>`
  - `auto-route: false`
  - `strict-route: false`
  - `auto-detect-interface: false`
  - `inet4-address: 172.19.0.1/30`
  - `inet6-address: []`
  - `ipv6: false`
  - DNS 使用明文（非 rules 模式）
  - 不添加进程排除规则

### 3.3 UgreenConnectCore 中的 Android 支持

UgreenConnectCore 已有完整的 Android TUN 支持：

- `listener/sing_tun/server_android.go`: Android 监听器分支
- `third_party/sing-tun/tun.go`: TUN 基础实现
- `third_party/sing-tun/tun_linux.go`: Linux TUN 实现（Android 基于 Linux）
- `third_party/sing-tun/monitor_android.go`: Android 网络监控
- `third_party/sing-tun/packages_android.go`: Android 包管理
- `config/tun.go`: TUN 配置（含 `file-descriptor` 等 Android 字段）

---

## 4. UgreenConnectHost 安卓适配现状

### 4.1 已完成的适配

| 适配项 | 状态 | 说明 |
|--------|------|------|
| Android 启动引导 | ✅ 完成 | `platform_overrides.go` 支持 bootstrap 文件和 env 覆盖 |
| TUN fd 接收 | ✅ 完成 | `tun_fd_android.go` Unix socket + SCM_RIGHTS |
| TUN attach/detach/status API | ✅ 完成 | `/api/host/tun/attach`, `/api/host/tun/detach`, `/api/host/tun/status` |
| Android Core YAML 渲染 | ✅ 完成 | `ctrl_plane.go` 中 `coreRenderOptions.androidInheritedTunFD` |
| Android 控制面阶段 | ✅ 完成 | `applyCoreConfigAndroidConnectPhase()` |
| 本地 NEL 解析 | ✅ 完成 | `resolveAndRegisterLocalNEL()` 双策略（NC ecAddr + Ctrl ecAddr） |
| VPN protect | ✅ 完成 | `vpn_protect_android.go` |
| 非 Windows 管道 | ✅ 完成 | `pipe_other.go` Unix socket controller |
| 非 Windows 服务 | ✅ 完成 | `service_other.go` |
| MQTT 网关嵌入式 | ✅ 完成 | `mqtt_gateway_embedded.go` 在 Host 进程内运行，无需独立进程 |

### 4.2 关键点对齐分析（Windows vs Android）

以下是对 5 个关键点的详细分析，基于实际代码确认 Android 端是否与 Windows 端对齐。

---

#### 关键点 1: `StartCore()` 中 ExtraFiles 传递

**Windows 端实现（main.go:690-780）：**
```go
func (s *supervisor) StartCore() error {
    // ...
    cmd := execBin(s.cfg.coreBin, args...)
    // ... 配置 stdout/stderr/stdin ...
    configureChildProcessEnv(cmd, childCore, s.cfg, "", "")
    s.appendAndroidTunExtraFiles(cmd)  // ← line 756: 已调用！
    if err := cmd.Start(); err != nil { ... }
    // ...
}
```

**Android 端实现（tun_fd_android.go:449-454）：**
```go
func (s *supervisor) appendAndroidTunExtraFiles(cmd *exec.Cmd) {
    if runtime.GOOS != "android" || s.androidTunHold == nil {
        return
    }
    cmd.ExtraFiles = append(cmd.ExtraFiles, s.androidTunHold)
}
```

**结论：✅ 已对齐**
- `StartCore()` 第 756 行已调用 `s.appendAndroidTunExtraFiles(cmd)`
- Android 端通过 `ExtraFiles` 将 TUN fd 以 fd=3 传递给 Core 子进程
- 非 Android 平台直接 return，不影响 Windows

---

#### 关键点 2: Android 连接状态机（CONNECTED_CONTROL → CONNECTED）

**Windows 端连接流程（main.go:1457-1732）：**
```
connectOrchestrate():
  1. ensureConnectionRuntimeReady()
  2. disableTUNForConnectionPhase()
  3. fetchUgreenConnectRegister() → 获取 serial
  4. syncMQTTGatewayIdentity()
  5. fetchConnectionPayload() → 获取 Links
  6. resolveAndRegisterLocalNEL() → 异步获取本地 NEL
  7. 判断：
     a. 无 Links → CONNECTED（ACC 模式，直接完成）
     b. 有 Links + ACC 未就绪 → CONNECTED_CONTROL（等待 ACC push）
     c. 有 Links + ACC 就绪 → resolveNELAddress → handshakeNC → render → applyRenderedCoreConfigAndMarkConnected → CONNECTED
```

**Android 端连接流程（main.go:1973-2007）：**
```go
func (s *supervisor) applyRenderedCoreConfigAndMarkConnected(...) error {
    // ... 验证配置 ...
    // ... 应用配置 ...
    if s.getAndroidTunFD() >= 0 {
        s.setConnectState("CONNECTED", "", "")
        // Android fd 已附加，直接 CONNECTED
    } else {
        s.setConnectState("CONNECTED_CONTROL", "", "")
        // 等待 tun attach
    }
    // ...
    s.setConnectState("CONNECTED", "", "")
}
```

**Android 端 attach 流程（tun_fd_android.go:135-162）：**
```go
func (s *supervisor) applyAndroidTunToCore() error {
    // ...
    if err := s.restartCoreKeepingDesired(); err != nil { ... }
    s.setConnectState("CONNECTED", "", "")
    return nil
}
```

**结论：✅ 已对齐**
- Windows 和 Android 共用同一套 `connectOrchestrate()` 控制面逻辑
- Android 在 `applyRenderedCoreConfigAndMarkConnected()` 中根据 `getAndroidTunFD()` 判断：
  - fd 已存在 → 直接 `CONNECTED`
  - fd 不存在 → `CONNECTED_CONTROL`（等待 App 传 fd 后 attach）
- `applyAndroidTunToCore()` 成功后设置 `CONNECTED`
- 状态机完全对齐 Windows 的控制面优先逻辑

---

#### 关键点 3: 断开时是否清理 Android TUN 状态

**Windows 端断开流程（main.go:1783-1826）：**
```go
func (s *supervisor) disconnectOrchestrate() error {
    s.setConnectState("DISCONNECTING", "", "")
    s.applyIdleCoreConfig()
    // ... 停止 linkManager、dataPlane、messagePump ...
    s.closeCoreGLXSessions("manual_disconnect")
    s.clearAndroidTunFD()              // ← line 1815: 已清理！
    s.resetConnectionRuntimeState()
    s.rebuildConnectionRuntimeComponents()
    s.setConnectState("DISCONNECTED", "", "")
    return nil
}
```

**Android 端清理实现（tun_fd_android.go:131-133）：**
```go
func (s *supervisor) clearAndroidTunFD() {
    s.setAndroidTunFD(-1)
}
```

**Android 端 detach 实现（tun_fd_android.go:384-406）：**
```go
func (s *supervisor) detachAndroidTunFromCore() error {
    if runtime.GOOS != "android" { return nil }
    s.clearAndroidTunFD()
    if err := writeIdleCoreConfig(s.cfg.configPath); err != nil { ... }
    if running {
        s.restartCoreKeepingDesired()
    }
    // 回到 CONNECTED_CONTROL
    s.setConnectState("CONNECTED_CONTROL", "", "")
    return nil
}
```

**结论：✅ 已对齐**
- `disconnectOrchestrate()` 第 1815 行已调用 `s.clearAndroidTunFD()`
- `detachAndroidTunFromCore()` 也清理 fd 并回到 `CONNECTED_CONTROL`
- 断开和 detach 两条路径都正确清理 Android TUN 状态

---

#### 关键点 4: Android 构建标签

**tun_fd_android.go（line 1）：**
```go
//go:build android
```

**tun_fd_stub.go：**
```go
//go:build !android
```

**vpn_protect_android.go：**
```go
//go:build android
```

**vpn_protect_stub.go：**
```go
//go:build !android
```

**pipe_other.go：**
```go
//go:build !windows
```

**service_other.go：**
```go
//go:build !windows
```

**结论：✅ 已对齐**
- Android 专用文件使用 `//go:build android` 条件编译
- 非 Android 平台使用 `//go:build !android` 提供桩实现
- 管道和服务使用 `//go:build !windows` 覆盖所有非 Windows 平台（含 Android）
- 构建标签体系完整，Windows 和 Android 互不影响

---

#### 关键点 5: HTTP 客户端 Android 兼容性

**Windows 端 HTTP 客户端：**
- 使用 Go 标准库 `net/http`
- DNS 解析依赖系统配置
- TLS 使用系统证书

**Android 端 HTTP 客户端：**
- 同样使用 Go 标准库 `net/http`
- Android 上 Go 的 DNS 解析通过 `net.DefaultResolver` 使用 Android 系统 DNS
- TLS 使用 Android 系统证书链

**结论：✅ 已对齐**
- Go 标准库 `net/http` 在 Android 上正常工作
- DNS 解析通过 Android 系统 DNS（无需特殊处理）
- TLS 使用 Android 系统证书（无需特殊处理）
- 当前代码中 `http_outbound.go` 等文件提供了 Android 特定的 HTTP 客户端创建，但标准库已足够

---

### 4.3 对齐总结

| 关键点 | Windows 实现 | Android 实现 | 对齐状态 |
|--------|-------------|-------------|---------|
| ExtraFiles 传递 | `StartCore()` 中 `cmd.ExtraFiles` | `appendAndroidTunExtraFiles(cmd)` 在 `StartCore()` 中调用 | ✅ 已对齐 |
| 连接状态机 | `connectOrchestrate()` 控制面优先 | 共用同一套 `connectOrchestrate()`，`applyRenderedCoreConfigAndMarkConnected()` 中判断 fd | ✅ 已对齐 |
| 断开清理 | `disconnectOrchestrate()` 中 `clearAndroidTunFD()` | 同一方法，Android 和 Windows 共用 | ✅ 已对齐 |
| 构建标签 | Windows 无特殊标签 | `//go:build android` / `//go:build !android` | ✅ 已对齐 |
| HTTP 客户端 | Go 标准库 | Go 标准库（Android 兼容） | ✅ 已对齐 |
| MQTT 部署 | 嵌入式在 Host 进程内 | 嵌入式在 Host 进程内（与 Windows 一致） | ✅ 已对齐 |


---

## 5. UgreenConnectCore 安卓适配现状

### 5.1 已完成的适配

| 适配项 | 状态 | 说明 |
|--------|------|------|
| `file-descriptor` TUN 模式 | ✅ 完成 | 支持从 fd 读取/写入 TUN 数据 |
| `system` TUN stack | ✅ 完成 | Android 推荐使用 system stack |
| DNS hijack | ✅ 完成 | `dns-hijack: any:53` |
| Android 包/UID 过滤 | ✅ 完成 | `include-android-user`, `include-package`, `exclude-package` |
| Android 网络监控 | ✅ 完成 | `monitor_android.go` |
| Android TUN 数据面 | ✅ 完成 | `tunnel/rawip.go` 处理原始 IP 包 |

### 5.2 Core 适配结论

**UgreenConnectCore 的 Android 适配已经基本完成**，不需要额外修改。Core 已经支持：

1. 通过 `file-descriptor` 接收已建立的 TUN fd
2. 使用 `system` stack 处理 TUN 数据
3. DNS 劫持和规则匹配
4. GLX 原始 IP 包转发
5. 回包写入 TUN fd

---

## 6. Android 端完整连接流程

### 6.1 流程总览

```
┌─────────────────────────────────────────────────────────────────────────┐
│  Phase 1: App 启动                                                      │
│                                                                          │
│  App 启动 → Splash → 检查登录态 → 已登录 → 进入主页                      │
│                                                                          │
│  UgreenConnectHostProcess.ensureRunning()                                 │
│    → UgreenConnectRuntimeInstaller.ensureInstalled()                      │
│      → 从 assets 复制 runtime 配置到 files/ugreenconnect/runtime/         │
│    → UgreenConnectNativeBins.resolve()                                    │
│      → 从 nativeLibraryDir 解析 libugreenconnect_host.so 等               │
│    → startHost()                                                         │
│      → 通过 linker64 启动 UgreenConnectHost                               │
│      → 设置 UGREENCONNECT_BOOTSTRAP_FILE 等环境变量                       │
│                                                                          │
│  UgreenConnectHost 启动:                                                  │
│    → applyPlatformBinOverrides() 加载 bootstrap 配置                     │
│    → 初始化 MQTT Gateway（嵌入式，在 Host 进程内）                       │
│    → 初始化 Route Resolver                                              │
│    → startAndroidTunFdListener() 启动 TUN fd 监听器                      │
│    → 启动 Core（idle 配置）                                              │
└─────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────┐
│  Phase 2: 用户点击连接                                                   │
│                                                                          │
│  1. App: UgreenConnectVpn.prepareSuspend()                                │
│     → VpnService.prepare() 检查/申请 VPN 授权                           │
│     → 如需授权，弹出系统 VPN 授权界面                                    │
│                                                                          │
│  2. App: UgreenConnectMqttConfig.restartHostIfNeeded()                    │
│     → 如果 mqtt-gateway.json 配置有变化，重启 Host 进程                  │
│     → MQTT 配置在 Host 进程内生效，无需独立 MQTT 进程                    │
│                                                                          │
│  3. App: AuthApi.refreshTokenIfNeeded()                                  │
│     → 刷新 Token                                                         │
│                                                                          │
│  4. App: HostSessionSync.syncSessionToHost()                             │
│     → 将登录态同步到 Host                                                │
│                                                                          │
│  5. App: HostConnectApi.connect()                                        │
│     → POST /api/host/connect                                             │
│                                                                          │
│  6. Host: 执行连接流程                                                   │
│     → 业务登录/注册                                                      │
│     → 获取 Ctrl 加速负载（Links）                                        │
│     → 解析本地 NEL                                                       │
│     → 等待 ACC 路由信息                                                  │
│     → 通过 MQTT（嵌入式）解析目标 SN → NEL                               │
│     → 渲染 Core 配置（但不启用 TUN）                                     │
│     → 进入 CONNECTED_CONTROL 状态                                        │
└─────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────┐
│  Phase 3: 数据面建立                                                     │
│                                                                          │
│  7. App: UgreenConnectVpn.startTunnel()                                   │
│     → UgreenConnectVpnService.start()                                     │
│     → VpnService.Builder.establish()                                     │
│     → 获取 TUN ParcelFileDescriptor                                      │
│     → 提取 fd                                                            │
│     → UgreenConnectVpn.markConnected(fd)                                  │
│                                                                          │
│  8. App: UgreenConnectTunFdTransfer.sendTunFd()                           │
│     → 连接 Host 的 tun-fd.sock Unix socket                               │
│     → 通过 SCM_RIGHTS 发送 TUN fd                                        │
│     → Host 接收并存储 fd                                                 │
│                                                                          │
│  9. App: HostTunApi.attach()                                             │
│     → POST /api/host/tun/attach                                          │
│                                                                          │
│  10. Host: applyAndroidTunToCore()                                       │
│      → 检查 TUN fd 是否存在                                              │
│      → 检查控制面数据是否就绪                                            │
│      → 渲染 Android 数据面 YAML（含 file-descriptor: 3）                 │
│      → 重启 Core 并传入 inherited fd                                     │
│      → 进入 CONNECTED 状态                                               │
│                                                                          │
│  11. Core: 数据面运行                                                    │
│      → 通过 fd=3 读取 TUN 数据                                           │
│      → DNS 劫持 + 规则匹配                                               │
│      → GLX 原始 IP 包转发到 NC                                           │
│      → 回包写入 TUN fd                                                   │
└─────────────────────────────────────────────────────────────────────────┘

┌─────────────────────────────────────────────────────────────────────────┐
│  Phase 4: 断开连接                                                       │
│                                                                          │
│  1. App: HostConnectApi.disconnect()                                     │
│     → POST /api/host/disconnect                                          │
│     → Host 停止 Core，清理状态                                           │
│                                                                          │
│  2. App: HostTunApi.detach()                                             │
│     → POST /api/host/tun/detach                                          │
│     → Host 清理 TUN fd，应用 idle 配置                                   │
│                                                                          │
│  3. App: UgreenConnectVpn.stop()                                          │
│     → UgreenConnectVpnService.stop()                                      │
│     → 关闭 TUN ParcelFileDescriptor                                      │
└─────────────────────────────────────────────────────────────────────────┘
```

### 6.2 状态转换

```
DISCONNECTED
    │
    ├── 用户点击连接 ──▶ CONNECTING
    │                        │
    │                        ├── 控制面就绪 ──▶ CONNECTED_CONTROL
    │                        │                       │
    │                        │                       ├── TUN fd 到达 + attach ──▶ CONNECTED
    │                        │                       │
    │                        │                       └── 超时/失败 ──▶ DISCONNECTED
    │                        │
    │                        └── 失败 ──▶ DISCONNECTED
    │
    ├── 用户点击断开 ──▶ DISCONNECTING ──▶ DISCONNECTED
    │
    └── 异常 ──▶ DISCONNECTED
```

### 6.3 关键 API 调用链

```
App → HostConnectApi.connect()
  → POST /api/host/connect
  → Host 返回 { state: "CONNECTED_CONTROL" }

App → UgreenConnectVpn.startTunnel()
  → VpnService.Builder.establish()
  → 获取 TUN fd

App → UgreenConnectTunFdTransfer.sendTunFd()
  → Unix socket → SCM_RIGHTS → Host 接收 fd

App → HostTunApi.attach()
  → POST /api/host/tun/attach
  → Host 渲染 Android YAML → 重启 Core → 返回 { code: 0 }
```

---

## 7. 代码审查结论与修改清单

### 7.1 UgreenConnectHost 代码审查结论

#### 7.1.1 `main.go` - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| `StartCore()` 调用 `appendAndroidTunExtraFiles()` | ✅ 已调用 | `main.go:756` |
| disconnect 清理 Android TUN 状态 | ✅ 已清理 | `main.go:1815` `clearAndroidTunFD()` |
| Android 连接状态机 | ✅ 正确 | `main.go:1990-2001` 根据 `getAndroidTunFD()` 判断 |
| `applyCoreConfigAndroidConnectPhase()` | ✅ 完整 | `main.go:2011-2036` 写入 generated/last-good，保持 idle |

#### 7.1.2 `ctrl_plane.go` - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| `androidInheritedTunFD` 渲染分支 | ✅ 完整 | `ctrl_plane.go:887-1014` |
| Android DNS 使用明文 | ✅ 正确 | `ctrl_plane.go:953-956` `dnsServerPlain()` |
| Android 跳过进程排除 | ✅ 正确 | `ctrl_plane.go:937-943` `opts.androidInheritedTunFD <= 0` 时添加 |
| Android 使用 `stack: system` | ✅ 正确 | `ctrl_plane.go:895-896` |
| Android `auto-route: false` | ✅ 正确 | `ctrl_plane.go:904` |
| Android `file-descriptor` 渲染 | ✅ 正确 | `ctrl_plane.go:902-903` |

#### 7.1.3 `route_resolver.go` - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| HTTP 客户端 | ✅ 兼容 | 使用 Go 标准库 `net/http`，Android 兼容 |
| 文件路径 | ✅ 兼容 | 使用 `filepath.Join()` 跨平台 |
| 超时设置 | ✅ 兼容 | 15s 超时，Android 网络环境适用 |

#### 7.1.4 `platform_overrides.go` - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| Android bootstrap 加载 | ✅ 完整 | `applyPlatformBinOverrides()` 读取 bootstrap JSON |
| Android 环境变量覆盖 | ✅ 完整 | `applyAndroidEnvOverrides()` 支持所有 env 覆盖 |
| 控制器类型 | ✅ 完整 | 支持 `unix` 类型（Android 使用 Unix socket） |

#### 7.1.5 `tun_fd_android.go` - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| TUN fd 接收 | ✅ 完整 | Unix socket + SCM_RIGHTS |
| TUN attach/detach/status API | ✅ 完整 | 3 个 HTTP handler |
| Android 数据面 YAML 渲染 | ✅ 完整 | `buildAndroidTunAttachCoreConfig()` 三策略 |
| 数据面 bootstrap | ✅ 完整 | `startAndroidDataPlaneBootstrap()` 60s 重试 |

### 7.2 构建脚本审查结论

#### 7.2.1 `build-android-arm64.ps1` - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| GOARCH=arm64 GOOS=android | ✅ 正确 | `line 75-76` |
| CGO_ENABLED=0 | ✅ 正确 | `line 77`（当前无 CGO 依赖） |
| ELF 类型修改 | ✅ 完整 | `Convert-ElfExecToDyn()` 函数 |
| bootstrap JSON 生成 | ✅ 完整 | `line 121-136` |
| 资源同步 | ✅ 完整 | config.yaml + geoip.metadb |
| **MQTT 独立二进制** | **❌ 不需要** | MQTT 已嵌入 Host，不生成独立 mqtt-gateway 二进制 |

#### 7.2.2 `sync-android-assets.sh` - ✅ 无需修改

| 审查项 | 结果 |
|--------|------|
| 运行时配置文件复制 | ✅ 完整 |
| Native 二进制复制到 jniLibs | ✅ 完整 |

### 7.3 android_ugreenconnect 审查结论

#### 7.3.1 构建配置 - ✅ 无需修改

| 审查项 | 结果 | 证据 |
|--------|------|------|
| minSdk=24 | ✅ 正确 | `build.gradle.kts:12` |
| targetSdk=34 | ✅ 正确 | `build.gradle.kts:13` |
| abiFilters=arm64-v8a | ✅ 正确 | `build.gradle.kts:19` |
| 前台服务类型 | ✅ 正确 | `AndroidManifest.xml:37,42` |

#### 7.3.2 网络层 - ✅ 无需修改

| 文件 | 审查结论 |
|------|---------|
| `HostConnectApi.kt` | ✅ 完整，支持 CONNECTED/CONNECTED_CONTROL 状态 |
| `HostTunApi.kt` | ✅ 完整，attach/detach API |
| `HostSessionSync.kt` | ✅ 完整，登录态同步 |
| `AuthApi.kt` | ✅ 完整，Token 刷新 |

#### 7.3.3 VPN 层 - ✅ 无需修改

| 文件 | 审查结论 |
|------|---------|
| `UgreenConnectVpn.kt` | ✅ 完整，VPN 授权/启动/停止/状态 |
| `UgreenConnectVpnService.kt` | ✅ 完整，establish TUN |
| `UgreenConnectTunFdTransfer.kt` | ✅ 完整，SCM_RIGHTS 传递 fd |
| `UgreenConnectVpnConfig.kt` | ✅ 完整，VPN 配置 |

#### 7.3.4 运行时层 - ✅ 无需修改

| 文件 | 审查结论 |
|------|---------|
| `UgreenConnectHostProcess.kt` | ✅ 完整，Host 进程管理 |
| `UgreenConnectHostBootstrap.kt` | ✅ 完整，bootstrap 文件生成 |
| `UgreenConnectRuntimeInstaller.kt` | ✅ 完整，运行时安装 |
| `UgreenConnectMqttConfig.kt` | ✅ 完整，MQTT 配置（仅修改 mqtt-gateway.json，不管理独立进程） |

#### 7.3.5 UI 层 - ✅ 无需修改

| 文件 | 审查结论 |
|------|---------|
| `AppRootScreen.kt` | ✅ 完整，完整连接流程（VPN授权→Host连接→TUN fd传递→attach） |
| `MainHomeScreen.kt` | ✅ 完整，连接按钮/状态显示 |
| `LoginScreen.kt` | ✅ 完整，登录界面 |
| `SettingScreen.kt` | ✅ 完整，设置界面 |

### 7.4 最终结论

**所有代码审查通过，无需任何修改。** 当前代码库的 Android 适配已经完整且与 Windows 端完全对齐。

| 模块 | 审查结论 | 说明 |
|------|---------|------|
| UgreenConnectHost | ✅ 无需修改 | 5 个关键点全部对齐，MQTT 嵌入式部署与 Windows 一致 |
| UgreenConnectCore | ✅ 无需修改 | Android TUN 支持完整 |
| android_ugreenconnect | ✅ 无需修改 | 完整连接流程实现，不管理独立 MQTT 进程 |
| 构建脚本 | ✅ 无需修改 | 构建/同步脚本完整，不生成独立 MQTT 二进制 |


---

## 8. 实施路线图

### Phase 1: 代码审查与确认（1-2 天）

**目标**：确认所有 Android 代码的正确性和完整性

- [x] 审查 `main.go` 中 Android 启动路径
  - [x] 确认 `StartCore()` 调用 `appendAndroidTunExtraFiles()`
  - [x] 确认 disconnect 清理 Android TUN 状态
  - [x] 确认 Android 连接状态机正确
- [x] 审查 `ctrl_plane.go` 中 Android 渲染分支
- [x] 审查 `route_resolver.go` Android 兼容性
- [x] 审查构建脚本的正确性

### Phase 2: 构建与部署（1 天）

**目标**：完成 Android 构建并部署到真机

- [ ] 运行 `build-android-arm64.ps1` 编译 Host/Core
- [ ] 运行 `sync-android-assets.sh` 同步资源
- [ ] Android Studio 打开 `android_ugreenconnect` 项目
- [ ] Gradle sync 成功
- [ ] 真机部署 APK

### Phase 3: 基础功能验证（1-2 天）

**目标**：验证 Host 进程和本地 API 是否正常

- [ ] 确认 Host 进程启动成功
- [ ] 确认 `/health` 接口正常
- [ ] 确认 Core 进程启动成功
- [ ] 确认 MQTT Gateway（嵌入式）初始化成功
- [ ] 确认 TUN fd 监听器启动成功

### Phase 4: VPN 功能验证（1-2 天）

**目标**：验证 VPN 授权和 TUN 建立

- [ ] 确认 VPN 授权弹窗正常
- [ ] 确认 `VpnService.Builder.establish()` 成功
- [ ] 确认 TUN fd 获取成功（fd >= 0）
- [ ] 确认 fd 通过 Unix socket 传递成功
- [ ] 确认 Host 接收 fd 成功

### Phase 5: 连接流程验证（2-3 天）

**目标**：验证完整连接流程

- [ ] 确认登录流程正常
- [ ] 确认控制面连接正常（CONNECTED_CONTROL）
- [ ] 确认 `/api/host/tun/attach` 成功
- [ ] 确认 Core 数据面运行正常
- [ ] 确认 DNS 劫持正常
- [ ] 确认 GLX 数据转发正常
- [ ] 确认回包写入 TUN 正常

### Phase 6: 异常处理与优化（2-3 天）

**目标**：处理边界情况和异常

- [ ] VPN 授权被拒绝的处理
- [ ] TUN fd 传递失败的重试
- [ ] Host 进程崩溃的恢复
- [ ] Core 进程崩溃的恢复
- [ ] 网络切换的处理
- [ ] 断线重连
- [ ] 前台服务保活

---

## 9. 构建与交付

### 9.1 构建流程

```
1. 编译 UgreenConnectHost (Android arm64)
   cd UgreenConnectHost
   GOOS=android GOARCH=arm64 CGO_ENABLED=0 \
     go build -trimpath -ldflags "-s -w -buildid=" -o libugreenconnect_host.so

2. 编译 UgreenConnectCore (Android arm64)
   cd UgreenConnectCore
   GOOS=android GOARCH=arm64 CGO_ENABLED=0 \
     go build -tags with_gvisor -trimpath -ldflags "-s -w -buildid=" -o libugreenconnect_core.so

3. 修改 ELF 类型（ET_EXEC → ET_DYN）
   patchelf --set-osabi 0 --set-soname libugreenconnect_host.so libugreenconnect_host.so
   patchelf --set-osabi 0 --set-soname libugreenconnect_core.so libugreenconnect_core.so

4. 同步到 Android 项目
   cp libugreenconnect_host.so android_ugreenconnect/app/src/main/jniLibs/arm64-v8a/
   cp libugreenconnect_core.so android_ugreenconnect/app/src/main/jniLibs/arm64-v8a/

5. 构建 APK
   cd android_ugreenconnect
   ./gradlew assembleDebug
```

**注意：MQTT Gateway 已嵌入 UgreenConnectHost 进程内，不需要单独编译 MQTT 二进制。**

### 9.2 构建脚本

当前已有构建脚本：

| 脚本 | 功能 | 状态 |
|------|------|------|
| `build-android-arm64.ps1` | Windows PowerShell 构建 | ✅ 已有 |
| `build-android-arm64.sh` | Shell 构建 | ✅ 已有 |
| `sync-android-assets.sh` | 资源同步 | ✅ 已有 |

---

## 10. 调试指南

### 10.1 调试分段

Android 调试建议按以下 4 段拆开：

1. **VpnService 是否成功 `establish()`**
2. **TUN fd 是否成功发给 Host**
3. **Host 是否成功 `/api/host/tun/attach`**
4. **Core 数据面是否真正跑起来**

### 10.2 关键日志标签

Logcat 过滤：

| 标签 | 作用 |
|------|------|
| `UgreenConnectVpnService` | VPN 服务生命周期 |
| `UgreenConnectVpn` | VPN 门面 |
| `UgreenConnectTunFd` | TUN fd 传递 |
| `UgreenConnectTunAttach` | TUN attach API |
| `UgreenConnectHostProcess` | Host 进程管理 |
| `UgreenConnectHostLog` | Host 日志 |
| `UgreenConnectRuntimeDiag` | 运行时诊断 |

### 10.3 adb 辅助命令

```bash
# 查看运行时文件
adb shell run-as com.oceanbluecloud.ugreenconnect ls files/ugreenconnect/runtime
adb shell run-as com.oceanbluecloud.ugreenconnect ls files/ugreenconnect/log

# 查看运行时状态
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/runtime/host-runtime.json

# 查看日志
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/log/host.log
adb shell run-as com.oceanbluecloud.ugreenconnect cat files/ugreenconnect/log/core.log

# 查看系统 VPN 状态
adb shell dumpsys connectivity
adb shell dumpsys activity services | grep -i vpn
```

### 10.4 常见问题定位

| 现象 | 可能原因 | 排查方向 |
|------|---------|---------|
| `establish()` 返回 null | VPN 授权未通过/其他 VPN 已占用 | 检查 VPN 授权流程 |
| `tun-fd.sock` 不存在 | Host 未启动/未监听 | 检查 Host 进程状态 |
| fd 传递失败 | socket 路径不对/权限不足 | 检查 socket 路径和文件权限 |
| attach 失败 | 控制面未就绪/fd 无效 | 检查 Host 状态和 fd 值 |
| 数据面不通 | DNS/路由/GLX 问题 | 检查 Core 日志 |

---

## 11. 风险与注意事项

### 11.1 已知风险

1. **Android 系统限制**
   - Android 14+ 前台服务类型限制（`foregroundServiceType`）
   - 后台启动限制（`startForegroundService` 需在 30 秒内调用 `startForeground`）
   - VPN 授权状态可能被系统重置

2. **进程保活**
   - Android 8+ 后台进程限制
   - 厂商定制 ROM 可能杀死后台服务
   - 需要合理使用前台服务 + 通知

3. **网络切换**
   - WiFi ↔ 移动网络切换时 VPN 可能断开
   - 需要监听 `ConnectivityManager` 事件并重建 VPN

4. **性能考虑**
   - TUN fd 传递涉及进程间通信
   - Core 数据面在 Android 上受 CPU 调度影响
   - 需要关注电池消耗

### 11.2 注意事项

1. **MQTT 已嵌入 Host，不需要外部 MQTT 进程**
   - MQTT Gateway 通过 `mqtt_gateway_embedded.go` 在 Host 进程内运行
   - Android 端 `UgreenConnectMqttConfig.kt` 仅修改 `mqtt-gateway.json` 配置
   - 构建脚本不生成独立的 MQTT 二进制文件

2. **不要替换 main.go 整体**
   - 当前 main.go 已有 Android 逻辑
   - 只需确认和补充，不要整体替换

3. **不要替换 ctrl_plane.go 整体**
   - 当前已有 Android 渲染分支
   - 只需确认渲染逻辑正确

4. **不要推送桌面 auto-route 配置到 Android**
   - Android 使用 `VpnService.Builder.addRoute()`
   - Core 配置中 `auto-route: false`

5. **构建产物处理**
   - Go 编译的 ELF 文件需要 `patchelf` 修改类型为 `ET_DYN`
   - Android 只提取 `ET_DYN` 类型的 `.so` 文件到 nativeLibraryDir

---

## 附录 A: 文件状态总表

### UgreenConnectHost

| 文件 | Android 适配 | 状态 | 审查结论 |
|------|-------------|------|---------|
| `main.go` | 已适配 | ✅ | `StartCore()` 调用 `appendAndroidTunExtraFiles()`，disconnect 清理 `clearAndroidTunFD()`，状态机正确 |
| `ctrl_plane.go` | 已适配 | ✅ | `androidInheritedTunFD` 渲染分支完整，DNS/进程排除/stack/auto-route 全部正确 |
| `route_resolver.go` | 已适配 | ✅ | 使用 Go 标准库 `net/http`，Android 兼容 |
| `platform_overrides.go` | 已适配 | ✅ | bootstrap JSON + env 覆盖，支持 unix 控制器 |
| `tun_fd_android.go` | 已适配 | ✅ | Unix socket + SCM_RIGHTS，attach/detach/status API，数据面 bootstrap |
| `tun_fd_stub.go` | 已适配 | ✅ | 非 Android 桩 |
| `vpn_protect_android.go` | 已适配 | ✅ | Android VPN protect |
| `vpn_protect_stub.go` | 已适配 | ✅ | 非 Android 桩 |
| `pipe_other.go` | 已适配 | ✅ | Unix socket controller |
| `service_other.go` | 已适配 | ✅ | 非 Windows 服务 |
| `mqtt_gateway_embedded.go` | 已适配 | ✅ | MQTT 网关嵌入式在 Host 进程内，无需独立进程 |


### UgreenConnectCore

| 文件 | Android 适配 | 状态 |
|------|-------------|------|
| `listener/sing_tun/server_android.go` | 已适配 | ✅ |
| `third_party/sing-tun/tun.go` | 已适配 | ✅ |
| `third_party/sing-tun/tun_linux.go` | 已适配 | ✅ |
| `third_party/sing-tun/monitor_android.go` | 已适配 | ✅ |
| `third_party/sing-tun/packages_android.go` | 已适配 | ✅ |
| `config/tun.go` | 已适配 | ✅ |
| `tunnel/rawip.go` | 已适配 | ✅ |

### android_ugreenconnect

| 文件/模块 | 状态 |
|-----------|------|
| 网络层 (`network/`) | ✅ 完整 |
| 运行时层 (`runtime/`) | ✅ 完整 |
| VPN 层 (`vpn/`) | ✅ 完整 |
| 服务层 (`service/`) | ✅ 完整 |
| UI 层 (`ui/`) | ✅ 完整 |
| 构建配置 | ✅ 完整 |

### 构建脚本

| 脚本 | 状态 |
|------|------|
| `build-android-arm64.ps1` | ✅ 已有（不生成独立 MQTT 二进制） |
| `build-android-arm64.sh` | ✅ 已有 |
| `sync-android-assets.sh` | ✅ 已有 |

---

## 附录 B: 关键 API 参考

### Host API

| 端点 | 方法 | 说明 |
|------|------|------|
| `/api/host/connect` | POST | 连接（控制面） |
| `/api/host/disconnect` | POST | 断开 |
| `/api/host/status` | GET | 状态查询 |
| `/api/host/tun/attach` | POST | 附加 TUN fd |
| `/api/host/tun/detach` | POST | 分离 TUN fd |
| `/api/host/tun/status` | GET | TUN 状态查询 |
| `/health` | GET | 健康检查 |

### Android App API

| 类 | 方法 | 说明 |
|----|------|------|
| `UgreenConnectVpn` | `prepareSuspend()` | VPN 授权准备 |
| `UgreenConnectVpn` | `startTunnel()` | 启动 VPN 隧道 |
| `UgreenConnectVpn` | `stop()` | 停止 VPN |
| `UgreenConnectVpnService` | `establishVpn()` | 建立 TUN |
| `UgreenConnectTunFdTransfer` | `sendTunFd()` | 发送 TUN fd |
| `UgreenConnectHostProcess` | `ensureRunning()` | 确保 Host 运行 |
| `HostConnectApi` | `connect()` | 连接 Host |
| `HostTunApi` | `attach()` | 附加 TUN |
| `HostSessionSync` | `syncSessionToHost()` | 同步登录态 |

---

## 附录 C: 参考文档

- [Android 适配计划（旧版）](./android-adaptation-plan.md)
- [Android 真机调试指南](./android-debugging-guide.md)
- [Android 与 Windows TUN 对比](./mihomo-android-windows-tun-compare.md)
- [Windows CC-NC 完整流程](./windows-cc-nc-flow.md)
- `mihomo` TUN 文档: https://wiki.metacubex.one/config/inbound/tun/
- `mihomo` Android TUN 实现: https://github.com/MetaCubeX/mihomo/blob/Alpha/listener/sing_tun/server_android.go
- `sing-tun` 库: https://github.com/MetaCubeX/mihomo/blob/Alpha/third_party/sing-tun/
