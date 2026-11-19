# Windows 连接后过夜次日 ping 不通根因分析 2026-06-16

## 1. 结论先行

- 本次“昨晚点击连接后放置一夜，早上 `ping` 不通”的直接根因，不是业务侧 `ping` 逻辑异常，也不是单纯鉴权过期。
- 根因在 Windows 数据面 `GLX` 的 UDP 会话失效后，没有触发有效的本地 socket 重绑和隧道重建。
- `core` 持续尝试使用已经失效的本地地址 `192.168.54.186:56495` 向 `61.145.124.80:2288` 发包，Windows 网络栈直接返回 `wsasend: An invalid argument was supplied.`。
- 从日志看，链路并不是早上才坏，而是在夜间已经进入“数据面假活、实际不可用”的状态，并且一直没有自愈成功。
- 该问题更像是 Windows 机器过夜后的网络环境变化触发，包括但不限于：
  - 休眠/唤醒
  - Wi-Fi 断开重连
  - DHCP 地址变化
  - 网卡重置
  - 本地路由或接口状态变化

## 2. 现象描述

- 用户在 2026-06-15 晚间点击连接后，客户端保持运行一夜。
- 到 2026-06-16 早上，业务侧表现为 `ping` 不通。
- 运行时目录为：
  - `C:\Program Files\UgreenConnect\app\runtime`
- 本次分析主要使用以下日志与状态文件：
  - `C:\Program Files\UgreenConnect\app\runtime\logs\host.log`
  - `C:\Program Files\UgreenConnect\app\runtime\logs\core.log`
  - `C:\Program Files\UgreenConnect\app\runtime\logs\core-2026-06-15T18-37-43.252.log`
  - `C:\Program Files\UgreenConnect\app\runtime\logs\core-2026-06-16T03-05-26.588.log`
  - `C:\Program Files\UgreenConnect\app\runtime\host-runtime.json`
  - `C:\Program Files\UgreenConnect\app\runtime\runtime-cache.json`

## 3. 时间线

### 3.1 晚上连接成功

- `2026-06-15 18:32:25` 开始新的 connect 流程。
- `2026-06-15 18:32:36` 进入 `CONNECTED`，说明当晚连接是成功建立的。
- 证据见：
  - [host.log:L1949-L2163](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/host.log#L1949-L2163)

### 3.2 连接成功后短时间内数据面正常

- `2026-06-15 18:33:16` 左右，`core` 仍能正常收发数据，`lastRxAgoMs` 与 `lastTxAgoMs` 很小，说明链路当时是活的。
- 同时可以看到正常的 `tx link-bfd`、正常的收包统计、正常的 DNS raw-ip 转发。
- 证据见：
  - [core-2026-06-15T18-37-43.252.log:L2529-L2574](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-15T18-37-43.252.log#L2529-L2574)

### 3.3 夜间开始出现控制面异常

- `2026-06-16 03:00` 起，`host` 已经出现控制面请求失败：
  - `lookup ctrl.v4.oceanbluecloud.com: no such host`
  - `lookup ...: i/o timeout`
  - `connectex: A connection attempt failed ...`
- 这说明到夜间时，整条 UgreenConnect 通路已经不稳定。
- 证据见：
  - [host.log:L9539-L9613](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/host.log#L9539-L9613)

### 3.4 凌晨数据面已经明确损坏

- `2026-06-16 03:05:26` 的归档 `core` 日志一开头就已经出现连续错误：
  - `[GLX] ctrl send failed`
  - `[GLX] ctrl reply write failed`
  - `[GLX] write failed`
  - `wsasend: An invalid argument was supplied.`
- 此时 `core` 仍反复向 `61.145.124.80:2288` 发包，但本地发送端固定为 `192.168.54.186:56495`，说明仍在使用原有 socket 和原有本地地址。
- 证据见：
  - [core-2026-06-16T03-05-26.588.log:L1-L16](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-16T03-05-26.588.log#L1-L16)
  - [core-2026-06-16T03-05-26.588.log:L43-L55](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core-2026-06-16T03-05-26.588.log#L43-L55)

### 3.5 早上问题仍持续，没有自愈

- `2026-06-16 09:20` 的 `core.log` 中仍是同样的 `wsasend invalid argument`。
- 同时 `host` 的 `heartbeat` 与 `message pull` 也持续超时。
- 说明到早上时，数据面和控制面都未恢复。
- 证据见：
  - [core.log:L1-L21](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L1-L21)
  - [host.log:L21519-L21534](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/host.log#L21519-L21534)
  - [host.log:L21551-L21562](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/host.log#L21551-L21562)

## 4. 关键证据解读

### 4.1 `wsasend: An invalid argument was supplied` 的含义

- 这个错误发生在本机 Windows 网络栈写 UDP 时。
- 它不是服务端返回的业务错误，也不是远端显式拒绝。
- 该报错说明本地 socket 所依赖的网络上下文已经不可用，常见表现为：
  - socket 绑定的本地 IP 已经失效
  - 对应网卡或接口已变化
  - 原路由上下文不存在
  - 休眠/唤醒后旧连接句柄不再有效

### 4.2 这是“假活”而不是“正常断线”

- `session stats` 一直显示：
  - `state=2`
  - `resumes=0`
  - `linkBfd=down`
  - `tunnelBfd=down`
- 说明内部状态机并没有真正把连接打回断开态，而是维持着一个表面上仍存在的会话。
- 但从实际 I/O 看，发包已经持续失败，所以这是典型的“假活”状态。
- 证据见：
  - [core.log:L10-L18](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L10-L18)

### 4.3 链路最后一次成功收发大约发生在昨晚

- `2026-06-16 09:20:06` 的统计里：
  - `lastRxAgoMs=52815000`
  - `lastTxAgoMs=52158999`
- 反推最后一次成功收包大约在 2026-06-15 `18:40` 左右。
- 反推最后一次成功发包大约在 2026-06-15 `18:50` 左右。
- 这说明链路在夜间早期就已经进入异常，而不是“早上突然出问题”。
- 证据见：
  - [core.log:L10-L18](file:///C:/Program%20Files/UgreenConnect/app/runtime/logs/core.log#L10-L18)

## 5. 根因判断

### 5.1 直接根因

- Windows 夜间网络环境发生变化后，现有 `GLX` UDP 会话对应的本地 socket 已失效。
- `core` 没有在检测到该类底层写失败后，及时执行：
  - 当前会话失效判定
  - 本地地址重绑
  - UDP socket 重建
  - 隧道重新建立
- 最终导致：
  - 数据面长期不可用
  - `ping` 不通
  - 控制面请求也逐渐超时

### 5.2 更准确的系统性根因

- 当前 Windows 侧对“过夜后本地网络环境变化”的容错不足。
- 现有实现更像是假设：
  - 一旦连上，原始 socket 和本地地址会持续有效
- 但在真实 Windows 环境里，这个假设不成立。
- 当前实现缺少对以下信号的兜底恢复：
  - `write udp ... wsasend invalid argument`
  - 长时间 `lastRxAgoMs` 增长
  - `linkBfd/tunnelBfd` 持续 `down`
  - 控制面与数据面同时超时

## 6. 排除项

### 6.1 不是“昨晚根本没连上”

- 昨晚 `18:32:36` 已明确进入 `CONNECTED`。
- 所以不是点击连接失败，而是连接建立后在运行期间损坏。

### 6.2 不是“鉴权过期”作为首发原因

- 如果是鉴权问题，通常会先看到认证失败、401、token 过期等信号。
- 这次最先明确出现的是本地 UDP 写失败。
- `heartbeat` 和 `message pull` 的超时是后续连锁反应，不是首发故障。

### 6.3 不是“服务端明确踢线”

- 日志中没有看到服务端主动踢线、鉴权拒绝、链路协商失败等明确证据。
- 更突出的是本机 `wsasend` 在写 socket 时就已经失败。

## 7. 对代码修复的建议

### 7.1 第一优先级

- 一旦出现以下错误，应立即判定当前 `GLX` 会话已损坏：
  - `write udp ... wsasend: An invalid argument was supplied`
- 不应继续维持 `state=2` 假活状态。
- 应直接执行：
  - 关闭当前 socket
  - 清理当前会话状态
  - 重新探测本地网络接口
  - 重绑本地地址
  - 重建数据面连接

### 7.2 第二优先级

- 增加“长时间无有效收包”的自愈阈值。
- 如果同时满足以下条件超过阈值，应强制重建链路：
  - `lastRxAgoMs` 持续增长
  - `linkBfd=down`
  - `tunnelBfd=down`
  - `resumes=0`

### 7.3 第三优先级

- 在 Windows 平台补充以下场景测试：
  - 连接后系统休眠再唤醒
  - 连接后 Wi-Fi 断开再重连
  - 连接后 DHCP 地址变化
  - 连接后禁用/启用网卡
  - 长时间待机后恢复

## 8. 现场恢复建议

- 对当前线上现象，最快恢复方式不是等待自愈，而是主动重建运行时。
- 建议顺序：
  - 先断开重连
  - 如果仍不恢复，重启 `UgreenConnect` 客户端或对应 Host/Core 服务
  - 必要时重置本机网络后再连

## 9. 一句话总结

- 这次故障的本质是：Windows 过夜后本地网络环境变化使 `GLX` 旧 UDP socket 失效，但程序没有把这类底层写失败识别为“必须重绑和重连”的硬故障，最终形成了“连接状态看似还在、实际上数据面已死”的假活状态。
