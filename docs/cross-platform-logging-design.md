# Host/Core 跨平台轻量日志方案

## 1. 背景

当前这份跨平台日志设计已经堆了太多运行时身份、实例归属、manifest、校验链路等概念。

这些设计并不是完全没价值，但对当前项目阶段来说有两个明显问题：

- 目标过大，落地成本高
- 日志系统开始承担了过多“运行时编排”职责

当前更现实的目标，不是一步做成完整的跨平台运行时诊断平台，而是先把“跨平台日志”这件事本身做好，做到：

- 接口统一
- 性能可控
- 文件可滚动
- 用户可导出
- 不影响 VPN 数据转发性能

因此，本方案放弃之前偏重的 `instanceId + manifest + runtime identity` 体系，改为采用更轻、更容易长期维护的方案：

- 日志框架：`log/slog`
- 文件滚动：`lumberjack`
- 设计原则：控制面与数据面分离

## 2. 核心结论

新的日志方案只坚持 4 条原则：

1. 统一日志 API 用 `log/slog`
2. 文件滚动统一用 `lumberjack`
3. 控制面默认记录，数据面默认静默
4. 先把跨平台文件日志做好，平台原生日志以后再说

一句话概括：

> 用 `slog` 统一“怎么打日志”，用 `lumberjack` 统一“怎么滚动文件”，并且严格限制数据面日志进入热路径。

## 3. 设计目标

本方案只追求以下目标：

### 3.1 轻量

- 不再引入复杂的运行时身份模型
- 不再强制引入 manifest、实例校验、双视图文件体系
- 不让日志模块承担进程编排职责

### 3.2 跨平台

- `Windows`
- `Linux`
- `Android`
- `HarmonyOS`

以上平台先统一使用同一套日志抽象与文件滚动策略。

### 3.3 性能优先

- 数据面默认不打日志
- 避免高频 I/O 落盘
- 避免日志系统成为转发性能瓶颈

### 3.4 便于排障

- 控制面日志可长期保留
- 用户可直接导出日志给客服或研发排查
- 日志格式统一，便于人工查看和后续机器处理

## 4. 非目标

本方案暂时不做以下事情：

- 不引入 `instanceId`
- 不引入 `runtime-current.json`
- 不引入 `runtime identity API`
- 不做 `UI -> Host` 的实例归属校验
- 不做多实例日志归档体系
- 不做平台原生日志的统一抽象闭环
- 不做集中式日志平台接入

这些能力如果未来真的需要，可以在本方案稳定后再逐步增加，但不应作为当前日志方案的前提条件。

## 5. 为什么选择 `slog + lumberjack`

### 5.1 为什么选 `slog`

`log/slog` 是 Go 标准库提供的结构化日志能力，适合做当前项目的统一日志入口。

优点：

- 标准库方案，长期维护成本低
- 结构化字段支持完善
- 文本与 JSON 两种模式切换方便
- 便于业务代码统一调用

业务代码只需要关心：

- `Debug`
- `Info`
- `Warn`
- `Error`

不需要关心：

- 文件怎么滚动
- 跨平台路径怎么处理
- 是否输出 JSON

### 5.2 为什么选 `lumberjack`

`lumberjack` 只做一件事：滚动文件。

这正好符合本项目当前需求。

优点：

- 社区成熟，使用广泛
- 直接实现 `io.Writer`
- 能和 `slog` 自然组合
- 支持按大小滚动、保留份数、保留天数、压缩

其定位很明确：它不是日志框架，只是日志栈底层的滚动 writer。

### 5.3 为什么明确不选 `logrus`

本项目不建议继续引入 `logrus`，原因如下：

- 包体和历史包袱相对更重
- 内部同步和扩展机制不适合当前这种高吞吐网络程序热路径
- 对新项目而言，继续押注 `logrus` 的收益不高
- 当前 Go 生态已经有更适合的标准方案 `slog`

更关键的是，本项目是 VPN/代理/流量转发场景，真正的性能风险来自“把日志打进数据面热路径”。

所以：

- 不选 `logrus` 是对的
- 但比“换 logger”更重要的是“严格限制日志写入场景”

## 6. 核心设计原则

### 6.1 业务层只依赖 `slog`

业务代码统一使用日志接口：

```go
logger.Debug("...")
logger.Info("...")
logger.Warn("...")
logger.Error("...")
```

业务代码不直接操作：

- 文件句柄
- 日志轮转
- 平台分支
- `stdout/stderr` 重绑定

### 6.2 文件日志是当前唯一必选能力

所有平台当前统一要求：

- 至少支持文件日志
- 文件日志必须可滚动
- 文件日志必须可关闭 Debug 噪音

平台原生日志能力，比如：

- Windows Event Log
- Linux journald
- Android logcat
- HarmonyOS 原生日志接口

都不是当前阶段的强制项。

### 6.3 控制面与数据面必须分离

这是本方案最重要的设计原则。

#### 控制面

控制面包括但不限于：

- 用户登录
- 用户退出
- 节点切换
- 配置加载
- 连接建立/断开
- Host/Core 启动与退出
- API 请求结果
- 异常与错误

控制面日志默认允许记录，建议使用：

- `slog.Info`
- `slog.Warn`
- `slog.Error`

#### 数据面

数据面包括但不限于：

- Tun/Tap 流量转发
- TCP/UDP 包收发
- 加密解密过程
- 每条连接上的高频收发行为
- 每个数据包的匹配、改写、转发细节

数据面日志默认必须关闭。

只有在显式开启 Debug 模式时，才允许记录少量 `slog.Debug`。

### 6.4 Debug 只能显式开启

数据面 Debug 不是常态能力，而是短时诊断能力。

建议约束：

- 默认关闭
- 必须通过显式配置或命令行开关开启
- 只在定位问题时短时间启用
- 问题排查结束后立即关闭

如果后续要增强，优先考虑：

- 模块级 Debug 开关
- 采样
- 速率限制
- 自动回落

但这些都不是第一阶段必需功能。

## 7. 日志分层建议

建议把日志分成两层，而不是按进程编排复杂运行时模型。

### 7.1 控制面日志

建议默认记录。

典型内容：

- 登录成功/失败
- 当前节点选择结果
- 订阅更新
- Host/Core 初始化
- DNS 初始化异常
- 配置渲染失败
- 路由变更
- 服务监听状态

输出级别建议：

- 正常状态变化：`Info`
- 可恢复异常：`Warn`
- 明确失败：`Error`

### 7.2 数据面日志

建议默认关闭。

只在 Debug 模式下按需开启，典型内容：

- 某条连接建立与关闭
- 某个特定域名解析命中
- 某条规则匹配路径
- 某个 tun 流量处理异常上下文

注意：

- 只记录“诊断必要信息”
- 不记录全量流量
- 不记录完整 payload
- 不记录敏感密钥与敏感认证信息

## 8. 目标架构

新方案刻意保持简单，推荐结构如下：

```text
business code
    |
    v
   slog Logger
    |
    v
 slog Handler
    |
    v
io.Writer / MultiWriter
    |
    v
lumberjack.Logger
    |
    v
 log file
```

如果需要同时输出控制台，可在开发环境增加：

```text
slog Handler
    |
    +--> console writer
    |
    +--> lumberjack file writer
```

重点是：

- `slog` 负责日志语义和字段
- `lumberjack` 负责文件滚动
- 平台差异最多只体现在日志目录解析上

## 9. 跨平台策略

### 9.1 当前统一策略

所有平台当前统一采用以下规则：

- 同一套 `slog` 初始化逻辑
- 同一套 `lumberjack` 滚动配置
- 同一套日志级别策略
- 同一套控制面/数据面边界

### 9.2 平台差异只保留最小集合

平台差异当前只建议保留在以下方面：

- 默认日志目录
- 文件权限或目录创建差异
- 是否启用控制台输出

不建议在不同平台上做完全不同的日志架构。

### 9.3 平台原生日志延后

后续如果真的需要，可以追加：

- Windows -> Event Log
- Linux -> journald
- Android -> logcat
- HarmonyOS -> 原生日志接口

但这只能是附加 sink，不应改变当前文件日志主链路。

## 10. 文件命名与目录建议

既然放弃复杂实例模型，文件布局也保持简单。

建议：

```text
<log-root>/
  host.log
  core.log
  ui.log
```

说明：

- 每个角色一个当前日志文件
- 历史文件由 `lumberjack` 自动滚动生成
- 不再额外维护 `role-current.log` 与 `role-<instanceId>.log` 双体系

这套方案更轻，运维和用户也更容易理解。

如果未来确实出现“同角色多实例并发写同一文件”的场景，再重新引入更复杂的实例隔离策略。

## 11. 配置项建议

建议日志配置只保留最必要的字段：

```go
type Config struct {
    Role         string
    LogFile      string
    Level        string
    JSONFormat   bool
    Console      bool
    MaxSizeMB    int
    MaxBackups   int
    MaxAgeDays   int
    Compress     bool
    EnableDebug  bool
}
```

说明：

- `Role` 用于标识当前进程角色，如 `host/core/ui`
- `LogFile` 是日志文件路径
- `Level` 控制基本日志等级
- `JSONFormat` 控制文本或 JSON 输出
- `Console` 只建议开发模式使用
- `EnableDebug` 用于显式开启 Debug 日志

不建议当前阶段继续加入：

- `InstanceID`
- `RuntimeDir`
- `HomeDir`
- `BuildVersion`
- `BootTime`
- `ManifestPath`

这些字段不是完全没意义，而是当前不值得为它们增加整体复杂度。

## 12. 日志格式建议

### 12.1 文本模式

适合本地开发与人工查看：

```text
ts=2026-06-01T14:00:00+08:00 level=INFO role=host msg="node switched" node=jp-01
```

### 12.2 JSON 模式

适合自动分析与导出：

```json
{
  "ts": "2026-06-01T14:00:00+08:00",
  "level": "INFO",
  "role": "host",
  "msg": "node switched",
  "node": "jp-01"
}
```

建议最小公共字段只保留：

- `ts`
- `level`
- `role`
- `msg`

其他字段按事件内容按需添加，不强制每条日志带一大堆运行时元数据。

## 13. 滚动策略建议

推荐默认值：

- `MaxSizeMB = 20`
- `MaxBackups = 10`
- `MaxAgeDays = 7`
- `Compress = false`

说明：

- `20MB / 10 / 7天` 对桌面端与一般客户端已足够
- 设备存储更敏感的平台可再下调
- 是否压缩可按平台资源情况决定，第一阶段可默认关闭

## 14. 一个最小实现示意

```go
rotator := &lumberjack.Logger{
    Filename:   cfg.LogFile,
    MaxSize:    cfg.MaxSizeMB,
    MaxBackups: cfg.MaxBackups,
    MaxAge:     cfg.MaxAgeDays,
    Compress:   cfg.Compress,
}

var writer io.Writer = rotator
if cfg.Console {
    writer = io.MultiWriter(os.Stdout, rotator)
}

handlerOptions := &slog.HandlerOptions{}
if cfg.EnableDebug {
    handlerOptions.Level = slog.LevelDebug
} else {
    handlerOptions.Level = slog.LevelInfo
}

var handler slog.Handler
if cfg.JSONFormat {
    handler = slog.NewJSONHandler(writer, handlerOptions)
} else {
    handler = slog.NewTextHandler(writer, handlerOptions)
}

logger := slog.New(handler).With("role", cfg.Role)
```

这就是当前阶段最推荐的组合方式。

## 15. 落地建议

### 15.1 第一阶段

先只做以下事情：

- 统一 `Host/Core/UI` 的日志初始化入口
- 全部切到 `slog`
- 文件滚动统一切到 `lumberjack`
- 建立控制面/数据面分离规范
- 把数据面日志默认关掉

### 15.2 第二阶段

如果第一阶段稳定，再考虑：

- 模块级 Debug 开关
- 控制台与文件双输出
- JSON 导出优化
- 平台附加 sink

### 15.3 暂不建议做的事

当前不建议继续投入到这些方向：

- 实例归属链路
- manifest 文件体系
- 复杂 current/instance 双日志视图
- 健康检查与日志归属强绑定
- 为日志系统单独维护一套运行时身份模型

## 16. 风险与注意事项

### 16.1 `lumberjack` 的限制

`lumberjack` 假设同一个日志文件只有一个进程在写。

因此当前简单方案成立的前提是：

- `host.log` 只有 `host` 写
- `core.log` 只有 `core` 写
- `ui.log` 只有 `ui` 写

如果未来真的出现多个同角色实例同时写同一个文件，就需要重新评估是否引入实例隔离。

### 16.2 不要把 Debug 常态化

只要把高频网络行为持续落盘，再轻的日志框架也会拖慢性能。

所以：

- Debug 只能短时开启
- 数据面日志只能按需记录
- 不能把“方便调试”变成“默认全量记录”

### 16.3 不要在日志里泄露敏感信息

禁止直接记录：

- 明文密钥
- 完整 token
- 完整 payload
- 敏感认证报文

日志应该服务于排障，而不是制造新的安全问题。

## 17. 总结

新的方案目标非常明确：

> 放弃过重的运行时日志架构，只保留当前真正需要的跨平台日志能力。

最终方案就是：

- `slog` 统一日志接口
- `lumberjack` 统一文件滚动
- 控制面默认记录
- 数据面默认静默
- 平台统一先走文件日志
- 复杂实例模型以后再说

如果这个方案执行到位，当前项目已经能获得以下收益：

- 代码复杂度明显下降
- 跨平台日志行为更一致
- 排障日志足够可用
- 数据转发性能风险明显降低
- 后续仍保留继续扩展的空间

## 18. 当前实现对照（2026-06-01）

下面这部分不是新的设计目标，而是当前仓库代码与本方案的对照结果，避免后续把“目标状态”和“已落地状态”混在一起。

### 18.1 已基本落地

- `Host` 主日志入口已经统一到 `slog + lumberjack`，默认写入 `logs/host.log`
- `Core` 运行时日志底层已经切到 `slog + lumberjack`，对外仍保留现有 `log.Infoln/Warnln/Errorln/Debugln` 调用面
- `Host` 托管启动 `Core` 时，默认单独写入 `logs/core.log`
- `UI` 已经统一到 `logs/ui.log`，并补齐了按大小滚动、备份保留和过期清理
- `config/ugreenconnect-logging.json` 现在作为代码内统一日志级别配置源，当前默认 `debugEnabled=true`，并由 `Host` 统一下发 `Core` 的 `config.yaml`
- `Host/Core/UI` 现在都支持 `UGREENCONNECT_LOG_JSON` 切换 JSON 输出
- `Host` 控制面主流程、Android tun、高频 MQTT gateway 日志已经接入统一 logger
- `Core` 的大量数据面/准数据面细节日志已经降到 `Debug`

### 18.2 当前仍保留的兼容/扩展点

- `Host` 目前仍保留 `stdout/stderr` 捕获，再把遗留直写输出转发进 `host.log`
- 这种捕获策略有现实兼容价值，但与“业务层只依赖 `slog`、不做 `stdout/stderr` 重绑定”的理想状态并不完全一致
- `Core` 已经额外接了 best-effort 平台 sink，这比文档里的第一阶段目标更靠前一些，但没有改变文件日志主链路
- `Host` 仓库里仍保留 `internal/logging` 试验实现，用于比较和迁移验证，但它不在主运行路径上
- 为了避免外网依赖，当前仓库将 `lumberjack.v2` vendor 到 `src/third_party/lumberjack.v2`，并由 `Host/Core` 的 `go.mod` 通过 `replace` 指向本地副本

### 18.3 主路径完成度判断

- 如果只看 `Host/Core/UI` 的主运行路径，本方案已经可以认为完成
- `slog` 统一入口：已完成
- `lumberjack` 统一滚动：已完成
- `host.log/core.log/ui.log` 角色分离：已完成
- `ugreenconnect-logging.json` 统一日志级别配置源：已完成（当前默认 `debugEnabled=true`，并统一下发 `Core` `log-level`）
- `UGREENCONNECT_LOG_JSON` 文本/JSON 双格式：已完成
- 控制面默认记录、数据面默认降噪：已基本完成

### 18.4 后续可选优化

下面这些不再是“方案落地前置条件”，而是后续可选优化：

1. 再决定 `Host` 的 `stdout/stderr` 捕获是长期保留为兼容兜底，还是缩到仅迁移/开发阶段启用
2. 评估是否清理或归档 `internal/logging` 试验底座，避免仓库里长期保留双轨实现
3. 继续审一轮 `Info` 级别，进一步压低默认运行噪音
4. 如有需要，再补平台附加 sink 的开关化和导出体验

### 18.5 一句话判断

如果只看主运行路径，当前实现已经不只是“朝方案收敛”，而是已经完成了本方案定义的第一阶段目标：

- `slog` 统一日志接口：已完成
- `lumberjack` 统一文件滚动：已完成
- 控制面默认记录：已完成
- 数据面默认静默：已基本完成
- 平台统一先走文件日志：已完成

剩余仍可继续打磨的部分，已经属于兼容策略和历史试验代码治理，不再是这份方案的主链路阻塞项。
