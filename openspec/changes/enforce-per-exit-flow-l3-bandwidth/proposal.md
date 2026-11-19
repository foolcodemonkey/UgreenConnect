## Why

服务端已经通过 `LICENSE_ACCELERATION` 下发授权带宽，但 Windows Host 当前只校验消息 body 是否存在，随后直接丢弃；生成的 Core YAML 也没有可执行的按出口带宽策略。因此后台显示的“总带宽 10 Mbps、美国 5 Mbps、香港共享”目前不会限制客户端实际流量。

本 change 固化已经确认的业务语义：

- 顶层 `bandwidth` 是“未填写独立带宽出口”的默认上限，规范名为 `sharedDefaultBps`。
- `exportList` 中带宽大于 0 的出口使用自己的显式上限。
- `exportList` 中标记共享、缺失带宽或原始带宽为 0 的出口继承 `sharedDefaultBps`。
- 各出口完全独立，不做相加、相减、剩余额度或全局总桶。
- 同一出口的全部 TCP、UDP 和其他 Flow-L3 业务流量共同使用该出口的一个上行桶和一个下行桶。

例如顶层为 10 Mbps，US 为 5 Mbps，HK/JP 为共享，SG 为 3 Mbps，则有效策略分别是 US=5、HK=10、JP=10、SG=3 Mbps。US 正在使用 5 Mbps 时不会把 HK 降为 5 Mbps。

当前 Flow-over-L3 已经能够用 `ExitTarget`、route40 和 generation 将每个 Flow 固定到逻辑出口，但 HK/US 等逻辑出口复用一个 NC session。限速必须在 Core 的 GLX 业务帧边界实现，同时保持控制/BFD 活性、GLX `pktSeq` 顺序、owned-buffer 生命周期和现有零/低拷贝路径。

## What Changes

### 1. Consume and persist the server license bandwidth contract

Windows Host 为 `LICENSE_ACCELERATION` 增加类型化解析、校验和账号隔离缓存。规范化快照写入现有 `runtime-cache.json`，不新增运行时 JSON 文件，并记录消息 UUID、来源、接收时间、有效期、内容 hash 和 license generation。

Host 保留服务端原始值用于诊断，但只向 Core 发布单位明确、语义无歧义的有效 `limit-bps`。

### 2. Resolve one effective limit for every active exit

Host 将当前 ACC 模式中的活动出口与 license `exportList` 按规范化出口 code 关联，并按以下唯一公式计算：

```text
effectiveLimitBps(exit) =
  explicitExportBps(exit) > 0
    ? explicitExportBps(exit)
    : sharedDefaultBps
```

实现必须支持任意数量的出口，不得硬编码 HK/US，也不得构造所有出口共用的 root limiter。

### 3. Add a versioned Host-to-Core bandwidth policy

`ugreenconnect-dataplane` 增加按出口的有效带宽策略和独立 `bandwidth-generation`。初次 Core 配置携带最近有效策略；连接后的 license/ACC 更新通过现有认证本地 controller 热更新，不触发 Core reload、TUN 重建、NC 重连或连接状态切换。

### 4. Shape GLX Flow-L3 business traffic per exit

Core 新增独立的 GLX bandwidth manager：

- route40 映射到出口身份和有效策略。
- 每个活动出口分别维护上行、下行 token bucket。
- 同出口所有 Flow 聚合计费，不同出口互不借用额度。
- 仅计算 inner IP packet bytes，不计算 GLX/UDP/IP 外层开销。
- TCP、UDP 和 raw-IP 兼容业务帧使用同一出口策略；DIRECT、BFD、握手、探测和控制帧不参与限速。

### 5. Preserve ordering and avoid control-plane blocking

上行使用每出口有界 pacing queue，但所有已到发送时刻的业务帧仍进入一个最终有序 transport writer，`pktSeq` 只在最终 writer 提交时分配。控制/BFD 使用有界优先级通道，不得排在受限业务流量之后。

下行在 GLX read loop 完成分类后，把业务帧 owned lease 转交给每出口有界队列；等待发生在出口 worker，不得阻塞 UDP read loop。所有成功、丢弃、更新、关闭和异常路径必须释放 buffer 一次且仅一次。

### 6. Make updates bounded, observable and performance-gated

策略热更新原子替换且拒绝陈旧 generation。队列按字节和排队时长双重限制，并设置全局内存上限；溢出只丢业务包并计数，不得拖死控制流量。

Host runtime 与 Core `/runtime/glx` 输出有效策略、来源、generation、每出口上下行速率/字节/等待/队列/丢包等诊断。正式路径不得逐包打印 info 日志。

## Capabilities

### New Capabilities

- `acceleration-license-bandwidth-policy`: 解析、缓存并按业务规则生成服务端授权的按出口有效带宽策略
- `flow-l3-exit-bandwidth-shaping`: 在 GLX Flow-L3 业务边界执行按出口、双向、可热更新的有界限速

## Impact

- `UgreenConnectHost/message_pump.go` 及新的 license bandwidth 解析/策略模块
- `UgreenConnectHost/runtime_cache.go`
- `UgreenConnectHost/ctrl_plane.go` 和 dataplane YAML 渲染
- Host 本地 controller PATCH client、runtime 诊断和相关测试
- `UgreenConnectCore/config/ugreenconnect_dataplane.go`
- Core controller 的 `/runtime/glx/bandwidth` PATCH 和 `/runtime/glx` snapshot
- `UgreenConnectCore/adapter/outbound/glx.go`、`glx_frame_writer.go` 及新的 bandwidth manager/writer 模块
- `UgreenConnectCore/component/flowl3/*` 的有界 enqueue/owned-buffer 生命周期接入
- `golang.org/x/time/rate` 从间接依赖提升为 Core 的直接依赖
- Windows 实机吞吐、延迟、BFD/recovery、模式切换和长稳验收

## Assumptions For Review

1. 服务端 `bandwidth` 与 `exportList[].bandwidth` 的数值单位为 Mbps；Host 在边界统一转换为整数 bps。服务端契约确认任务必须用真实消息样本验证字段类型、共享标记和单位。
2. 原始出口带宽 `0`、缺失或共享标记都表示继承顶层默认值；Core 不接收含糊的 `0=共享` 表达。
3. 同一出口的所有 Flow 共用该出口上限；不是每个 Flow 各自获得完整上限。
4. 上行与下行分别限制为同一个有效值，两个方向不互相扣减。授权的“出境/入境”描述是加速业务方向，不表示只限制上传或下载。
5. `links.payload.Tunnels[].BandwidthLimit` 不作为客户端全局 root limiter。它只保留为 transport 元数据和契约诊断。
6. license 更新属于后台控制面，不决定 CONNECTED 状态；已有有效快照可以首联使用，新策略随后热更新。
7. 本 change 只交付 Windows Host/Core；不修改 Android 行为。

## Boundaries

- 不修改 NC、出口设备或 GLX wire format。
- 不实现全局带宽池、出口间扣减、余额调度或按 Flow 单独限速。
- 不在 gVisor packet worker、GLX UDP read loop 或 BFD/control 路径中睡眠等待。
- 不使用 Windows QoS、NAT DIRECT 或 Hysteria/TUIC 专用拥塞控制代替 GLX 整形。
- 不复制旧项目中“独立出口 limiter 再串 shared parent limiter”和 100000 包队列的实现。
- 不因 license 后台拉取、解析或 PATCH 失败而断开当前数据面。

