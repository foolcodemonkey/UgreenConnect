# Windows 用户选择远端加速出口设备方案

## 1. 背景

当前 Windows `UgreenConnect` 在远端加速场景下，出口设备选择逻辑完全由服务端下发的 ACC/VNet 配置决定：

- 候选远端设备来自 `vnetip-mapping.json`
- 默认主出口来自 `edge-acc-config.json`
- Host/Core 会优先选择 `default group` 的 `exportList[0]`
- 若未命中默认组，则退回到第一个可用组的第一个 `SN`

这套逻辑能够自动工作，但存在一个明显缺口：

- UI 无法展示当前可用的远端加速设备列表
- 用户无法主动切换“远端加速出口设备”
- 当前“默认主出口”只是服务端默认值，不是用户最终意图

本方案定义一版新的能力：

- UI 显示远端加速设备列表
- 设备显示名称使用 `code`
- 默认选中当前系统默认主出口
- 允许用户主动选择一个设备
- 一旦用户选择生效，后续所有远端加速流量都强制走用户选中的设备

## 2. 目标

本方案的目标是：

1. 在 UI 上展示完整的远端加速出口设备列表
2. 支持用户主动选择某一个远端设备作为出口
3. 用户选择后，强制所有远端加速流量走该设备
4. 保留服务端下发的默认设备作为初始值和回退值
5. 尽量复用现有 ACC/VNet、MQTT、NEL、routeLabel 解析能力

非目标：

1. 不改变服务端下发 ACC/VNet 配置格式
2. 不要求设备列表展示必须等待 `routeLabel` 全部准备完成
3. 不在第一版中实现复杂的按域名、按分组、按目标地址细粒度分流
4. 不在 Host 中单独实现一套新的 ICMP/TCP/HTTP RTT 探测栈

## 3. 核心结论

本需求应采用如下产品和技术语义：

### 3.1 设备列表先展示

设备列表展示不应依赖 `routeLabel`。

原因：

- `SN` 是设备身份
- `code` 是设备展示名
- `routeLabel` 是运行期从 `SN -> NEL -> routeLabel` 动态推导出来的结果
- `routeLabel` 不是设备本身的静态属性

因此，设备列表应先基于本地已有 ACC/VNet 数据展示出来。

### 3.2 用户选择的是设备，不是 routeLabel

用户在 UI 上选择的对象应是：

- `SN` 作为内部唯一标识
- `code` 作为显示名

而不是：

- `routeLabel`

因为同一个 `SN` 的 `routeLabel` 可能会随着 NEL 刷新而变化。

### 3.3 routeLabel 在“选择后”异步准备

正确的数据流应为：

1. 先展示设备列表
2. 用户点击选择某个设备
3. Host 将该 `SN` 保存为“用户选中设备”
4. Host 异步解析该 `SN` 的 `NEL` 与 `routeLabel`
5. Host/Core 后续所有远端加速流量优先使用用户选中的 `SN`

### 3.4 用户选择必须覆盖服务端默认出口

本方案的产品定义是：

- 服务端下发的 `default group/exportList[0]` 只作为初始默认值
- 一旦用户手动选择设备，用户选择优先级最高
- 后续所有远端加速流量都走该用户选中的设备

这意味着：

- 用户选择不是“提示型偏好”
- 而是“全局强制出口”

### 3.5 RTT 只作为运行态观测信息

如果后续需要在设备列表里显示 RTT，推荐语义是：

- RTT 仅作为设备当前运行态观测信息
- RTT 不参与首屏列表生成
- RTT 不作为 `selectedSN` 生效的前置条件
- RTT 优先复用 mihomo 现有 `URLTest` / `DelayHistory` / `health-check` 逻辑

这意味着：

- UI 先展示设备和 `routeStatus`
- 只有当某个设备已经解析出可用 `routeLabel` 后，才异步触发 RTT 探测
- Host 不自行实现新的测速协议栈，而是通过 Core 暴露的 delay 能力获取结果

## 4. 当前现状

### 4.1 设备候选来源

当前远端设备候选已经存在于本地配置中：

- `vnetip-mapping.json`
- `edge-acc-config.json`

其中：

- `vnetip-mapping.json` 更适合做完整候选设备源
- `edge-acc-config.json` 更适合识别当前默认主出口

### 4.2 当前默认选择逻辑

当前 Host/Core 的默认逻辑是：

1. 优先选择 `default group`
2. 读取其 `exportList[0]`
3. 若没有默认组，则取第一个有可用 `exportList` 的组

这意味着当前实现是“系统默认自动选择”，不是“用户可控选择”。

### 4.3 当前 routeLabel 生成逻辑

当前 `routeLabel` 不是预先持久化好的字段，而是运行期动态生成：

1. 先得到 `SN`
2. 再调用 `resolveNELBySN()`
3. 从返回的 `NEL` 推导 `route40/routeLabel`

因此，如果把“设备列表显示”建立在 `routeLabel` 之上，会导致：

- 首屏依赖 MQTT/NEL 收敛
- 设备列表显示变慢
- 设备列表与运行态路由耦合过重

## 5. 设计原则

### 5.1 UI 面向设备语义

UI 展示和交互围绕“设备”展开，而不是围绕“路由结果”展开。

设备卡片的主字段建议是：

- `code`
- `sn`
- `isDefault`
- `isSelected`
- `routeStatus`
- `routeLabel`（可选显示，不作为主字段）
- `rttStatus` / `rttMs`（可选显示，不作为主字段）

### 5.2 Host 面向选择策略

Host 负责：

- 汇总设备列表
- 维护“用户选中的设备 SN”
- 对外暴露设备列表和选择接口
- 在路由解析时优先应用用户选择

### 5.3 Core 继续复用现有 route resolve 能力

Core 不需要直接知道“设备列表 UI”。

Core 只需要继续依赖 Host 或本地 resolver 提供最终的：

- `SN`
- `NEL`
- `routeLabel`

### 5.4 用户选择优先级最高

最终优先级建议定义为：

1. 用户手动选择的 `selectedSN`
2. 服务端默认主出口 `default group/exportList[0]`
3. 第一个可用的出口 SN

## 6. 目标数据流

### 6.1 列表展示流

设备列表展示流为：

1. Host 读取当前内存中的 ACC/VNet 配置
2. 若内存为空，则从 `vnetip-mapping.json` / `edge-acc-config.json` 回读
3. 聚合为统一设备列表
4. 返回给 UI
5. UI 按规则排序后展示

### 6.2 设备选择流

设备选择流为：

1. 用户点击某个设备项
2. UI 调用 Host 选择接口并提交 `sn`
3. Host 校验该 `sn` 是否存在于当前候选列表
4. Host 保存 `selectedSN`
5. Host 异步解析该 `selectedSN` 的 `NEL` 和 `routeLabel`
6. Host 更新该设备的路由状态
7. UI 刷新列表并显示“已选中/已生效/不可用”等状态

### 6.4 RTT 探测流（可选增强）

如果需要展示 RTT，建议追加如下异步观测流：

1. Host 基于设备 `SN` 异步解析出 `NEL` 和 `routeLabel`
2. 当且仅当设备 `routeStatus=ready` 时，才将该设备标记为可探测
3. Host 将“可探测设备”映射为 Core 内可被测速的代理项或代理组成员
4. Host 通过复用 mihomo 现有 delay API 触发 `URLTest`
5. Core 返回延迟值，并按既有 `DelayHistory` 语义维护最近观测结果
6. Host 将最近 RTT 摘要回填到设备列表项中
7. UI 以轮询或事件刷新方式显示 `probing/ready/timeout/failed`

设计约束：

- 不为 RTT 展示阻塞设备列表返回
- 不为 RTT 展示阻塞用户选择生效
- 不在 Host 中重复实现一套独立测速逻辑
- 若设备 `routeLabel` 变化，则旧 RTT 立即失效并重新进入 `probing`

### 6.3 发流选择流

后续所有远端加速流量的选择流为：

1. 发流时优先检查是否存在 `selectedSN`
2. 若存在，则优先使用 `selectedSN`
3. 用该 `selectedSN` 去解析 `NEL`
4. 将 `NEL` 转换为 `routeLabel`
5. 所有远端加速流量统一走该结果

如果 `selectedSN` 暂时未解析出可用 `routeLabel`：

- 返回 pending 或 failed 状态
- UI 提示“所选设备未就绪”
- Host/连接流程按产品定义决定是阻断连接，还是提示后等待

## 7. 推荐的接口设计

建议不要把设备列表塞进现有 `/api/host/status`。

原因：

- `connect status` 当前语义很清晰，只描述连接状态
- 设备列表是另一类业务数据
- 单独接口更清晰，也更利于后续扩展

### 7.1 获取设备列表

- Method: `GET`
- Path: `/api/host/acc/devices`

返回示例：

```json
{
  "status": "ok",
  "data": {
    "selectedSN": "0080ab0e7608e4c2cc1a759ed0569fa7",
    "defaultSN": "0080ab0e7608e4c2cc1a759ed0569fa7",
    "updatedAt": "2026-06-05T11:00:13.6604536+08:00",
    "devices": [
      {
        "sn": "0080ab0e7608e4c2cc1a759ed0569fa7",
        "code": "HK",
        "isDefault": true,
        "isSelected": true,
        "source": "vnetip+acc",
        "routeStatus": "ready",
        "routeExt": 0,
        "routeLabel": 19923152,
        "routeSource": "mqtt-target-nel",
        "rttStatus": "ready",
        "rttMs": 43,
        "rttUpdatedAt": "2026-06-05T11:00:15.1124536+08:00"
      },
      {
        "sn": "6c5a54051bff0ac5b4a39d7388d9e7a0",
        "code": "US",
        "isDefault": false,
        "isSelected": false,
        "source": "vnetip",
        "routeStatus": "pending",
        "rttStatus": "unknown"
      }
    ]
  }
}
```

### 7.2 选择设备

- Method: `POST`
- Path: `/api/host/acc/select`

请求示例：

```json
{
  "sn": "6c5a54051bff0ac5b4a39d7388d9e7a0"
}
```

返回示例：

```json
{
  "status": "ok",
  "message": "selected",
  "data": {
    "selectedSN": "6c5a54051bff0ac5b4a39d7388d9e7a0",
    "routeStatus": "pending"
  }
}
```

### 7.3 清除用户选择

为了允许回退到系统默认出口，建议增加：

- Method: `POST`
- Path: `/api/host/acc/select/reset`

语义：

- 清除用户手动选择
- 重新退回服务端默认主出口逻辑

## 8. Host 内部模型设计

建议新增一组内部结构。

### 8.1 设备列表项

建议新增：

```go
type accDeviceItem struct {
    SN          string    `json:"sn"`
    Code        string    `json:"code"`
    IsDefault   bool      `json:"isDefault"`
    IsSelected  bool      `json:"isSelected"`
    Source      string    `json:"source,omitempty"`
    RouteStatus string    `json:"routeStatus,omitempty"`
    Route40     uint64    `json:"route40,omitempty"`
    RouteExt    uint8     `json:"routeExt,omitempty"`
    RouteLabel  uint32    `json:"routeLabel,omitempty"`
    RouteSource string    `json:"routeSource,omitempty"`
    RTTStatus   string    `json:"rttStatus,omitempty"`
    RTTMs       uint16    `json:"rttMs,omitempty"`
    RTTSource   string    `json:"rttSource,omitempty"`
    RTTUpdatedAt time.Time `json:"rttUpdatedAt,omitempty"`
    Error       string    `json:"error,omitempty"`
    UpdatedAt   time.Time `json:"updatedAt,omitempty"`
}
```

### 8.2 选择状态

建议在 `supervisor` 或 `routeResolver` 中新增：

```go
selectedAccSN string
selectedAccAt time.Time
```

必要时也可以补一个缓存：

```go
selectedAccRoute *accTargetRoute
```

### 8.3 持久化

建议将用户选择单独持久化到新的文件，而不是写回 ACC/VNet 原始文件。

建议文件名：

- `selected-acc-device.json`

原因：

- 不污染服务端原始配置
- 避免后续消息刷新时难以区分“服务端下发值”和“本地用户覆盖值”
- 重启后可以恢复用户选择

建议内容：

```json
{
  "selectedSN": "6c5a54051bff0ac5b4a39d7388d9e7a0",
  "updatedAt": "2026-06-05T11:30:00+08:00"
}
```

## 9. Host 侧实现切点

### 9.1 新增设备列表聚合函数

建议新增：

- `ListACCDevices()`
- `buildACCDeviceItems()`

职责：

1. 从 `vnetip-mapping.json` 读取全部候选设备
2. 从 `edge-acc-config.json` 识别默认主出口
3. 合并得到去重后的设备列表
4. 对每个设备附带 `isDefault`
5. 若命中 `selectedSN`，附带 `isSelected`
6. 若已有 `routeLabel` 解析结果，附带运行态状态
7. 若已有 Core 返回的最近 delay 结果，附带 `rttStatus/rttMs`

### 9.2 新增选择覆盖逻辑

建议新增：

- `getPreferredExportSN()`

语义：

1. 如果存在有效 `selectedSN`，优先返回 `selectedSN`
2. 否则退回 `primaryExportSNFromACC()`

### 9.3 替换默认主出口选择点

以下逻辑应改为优先使用用户选择：

1. `TryResolvePrimaryACCRemoteRoute()`
2. `lookupSNByACC()`

修改后的语义应为：

- 不再只看 `default group/exportList[0]`
- 而是先看 `selectedSN`

### 9.4 route ready 判定

当前连接流程里存在主路由 ready 判断。

在引入用户选择后，需要把“主出口 route ready”的定义改为：

- 若存在 `selectedSN`，则以 `selectedSN` 的 `routeLabel` 是否 ready 为准
- 若不存在 `selectedSN`，则沿用当前默认逻辑

### 9.5 RTT 探测桥接

如果需要显示 RTT，建议新增一个“Host 到 Core delay bridge”而不是新测速栈。

推荐原则：

1. Host 只负责维护设备列表、`selectedSN`、`routeStatus` 和 probe 调度
2. Core 继续负责真实 delay 测试
3. RTT 测试优先复用 mihomo 已有：
   - `Proxy.URLTest()`
   - `DelayHistory`
   - `/proxies/{name}/delay`
   - `/group/{name}/delay`
4. Host 不自行实现新的 ICMP/TCP/HTTP 连接测量逻辑

推荐落法：

1. 当设备 `routeStatus=ready` 后，为该设备生成一个可被 Core 测速的代理项或探测组成员
2. 通过已有 delay API 对该代理项执行测速
3. 将 Core 返回的 delay 结果缓存为设备视图模型中的 `rttMs`
4. 仅把 RTT 作为展示信息，不直接驱动连接中自动切换

推荐刷新策略：

- 当前选中设备：可做较高频刷新，例如 `2s ~ 5s`
- 默认设备和列表前几项：低频刷新，例如 `10s ~ 30s`
- 其余设备：按需刷新，或只在用户点击后触发

这样做的好处是：

- 充分复用 mihomo 既有 delay 语义
- 避免 Host 和 Core 各自维护一套测速标准
- 避免 RTT 展示把 MQTT/NEL 收敛链路进一步放大

## 10. UI 设计建议

### 10.1 页面布局

建议不要在 `ConnectionPage` 直接铺开完整设备列表，而是改为顶部摘要入口 + 二级列表页。

`ConnectionPage` 顶部推荐新增一条“当前远端加速出口”入口，位置放在连接时长/按钮区域上方。

推荐形式：

- 左侧标题：`当前加速出口`
- 主文案：显示当前正在走的那条加速出口链路名称，优先显示设备 `code`
- 副文案：可选显示 `默认出口` / `用户已选择` / `未就绪` / `下次连接生效`
- 右侧交互：显示 `>` 或 chevron 箭头，点击后进入服务器列表页
- 若当前已有 RTT，可在入口右下角或副文案处补充 `43ms`

页面结构示意：

```text
+------------------------------------------------------+
| 当前加速出口                                          |
| HK-Edge-03                           已选择      >   |
| 下次连接生效 / 43ms                                 |
+------------------------------------------------------+
| 连接按钮 / 连接时长 / 其他状态区域                    |
+------------------------------------------------------+
```

其中：

- `HK-Edge-03` 仅为示例，实际显示值应来自当前生效或当前选中的设备 `code`
- 如果没有用户选择，则展示系统默认出口对应的设备名
- 如果当前设备尚未解析出 `routeLabel`，则副文案显示 `未就绪` 或 `准备中`

点击该入口后，跳转到独立的“服务器列表”页或弹出层，而不是在首页直接展开所有设备。

列表页推荐形式：

- 标题：`选择加速出口`
- 列表项主标题：设备 `code`
- 列表项副标题：可选显示 `sn`
- 右侧状态：`默认` / `已选中` / `生效中` / `未就绪`
- 次级状态：可选显示 `RTT 43ms` / `测速中` / `超时`

### 10.2 排序规则

建议排序为：

1. 用户当前选中设备排第一
2. 若无用户选中，则默认设备排第一
3. 其余设备按当前出现顺序或 `code` 排序

### 10.3 点击行为

用户在 `ConnectionPage` 点击顶部入口后：

1. 进入服务器列表页
2. 列表页展示当前全部候选远端设备
3. 当前已选设备高亮显示

用户在列表页点击某个设备项后：

1. 立即切换 UI 选中态
2. 顶部入口主文案同步更新为该设备名
3. 显示“切换中”或“下次连接生效”
4. 调用 `/api/host/acc/select`
5. 成功后刷新列表和首页入口摘要
6. 若 route 仍未 ready，显示 `pending`
7. 若解析失败，显示错误提示并保留已选状态或回退状态

### 10.4 是否支持连接中切换

第一版建议定义为：

- 已连接时允许点击选择
- 但新选择在“重新连接后生效”

这是最稳的方案。

原因：

- 当前连接流程和 route ready 是围绕单一主出口建立的
- 热切换意味着正在运行的数据面要即时切主路由
- 风险较高，且容易引入中断、状态不一致和复杂重连逻辑

后续若需要，可以在 V2 再做“选择后自动重连”。

## 11. 推荐的产品语义

建议第一版采用以下用户可理解语义：

- 连接页顶部展示“当前加速出口”摘要
- 摘要中直接显示当前正在走的远端加速出口链路名称
- 用户点击箭头进入服务器列表页
- 列表页展示所有可用远端加速出口设备
- 初始选中系统默认出口设备
- 用户可以手动选择设备
- 用户选择后，该设备成为全局远端加速出口
- 新选择在下次连接时生效

这样产品语义最清晰，也最贴合当前技术实现边界。

## 12. 错误与边界情况

### 12.1 选中的设备在新一轮下发中消失

处理建议：

1. 检测到 `selectedSN` 不再存在于候选列表
2. 自动清除本地选择
3. 回退到服务端默认主出口
4. UI 提示“所选设备已不可用，已恢复默认出口”

### 12.2 选中的设备暂时没有 routeLabel

处理建议：

1. 保留选中状态
2. `routeStatus=pending`
3. UI 提示“设备未就绪”
4. 连接阶段按现有 `route pending` 语义处理

### 12.3 routeLabel 解析失败

处理建议：

1. 记录失败原因
2. UI 显示“不可用”
3. 不自动切回默认设备，避免和用户意图冲突
4. 允许用户主动重新选择或重置默认

## 13. 分阶段落地建议

### P1

目标：

- 能展示设备列表
- 能保存用户选择
- 连接时优先按用户选择强制走该设备

包含内容：

1. Host 新增设备列表接口
2. Host 新增设备选择接口
3. Host 持久化 `selectedSN`
4. 将 `selectedSN` 接入主出口 `SN` 选择逻辑
5. UI 增加设备列表展示与选择能力

### P2

目标：

- UI 展示每个设备的 route 状态
- 更完整的错误反馈
- 为已 `route ready` 的设备展示 RTT

包含内容：

1. 设备列表附带 `routeStatus`
2. 设备项显示 `ready/pending/failed`
3. UI 增加“恢复默认”按钮
4. Host 通过 Core delay bridge 获取 RTT
5. UI 增加 `rttStatus/rttMs` 展示

### P3

目标：

- 支持连接中切换后的自动重连或热切换
- 扩大 RTT 刷新覆盖面并优化体验

包含内容：

1. 切换时自动触发断开重连
2. 或在数据面支持无感切换
3. 为更多候选设备做低频 RTT 刷新
4. 视需要引入基于 RTT 的辅助排序，但不覆盖用户选择语义

该阶段风险较高，不建议作为首版目标。

## 14. 最终推荐

本需求的推荐实现方案是：

1. 先展示设备列表，不等待 `routeLabel`
2. 用户点击选择的对象是 `SN`
3. Host 保存 `selectedSN` 作为最高优先级出口
4. 后续所有远端加速流量都强制走 `selectedSN`
5. `routeLabel` 在选择后异步解析并用于连接/发流
6. 第一版选择“下次连接生效”，避免连接中热切换复杂度
7. 若需要 RTT 展示，复用 mihomo 现有 `URLTest`/delay API，而不是在 Host 中新写一套测速逻辑

一句话总结：

- UI 选择的是设备
- Host 执行的是全局出口覆盖
- routeLabel 是该选择生效所需的运行时结果，而不是设备本身
- RTT 是 route ready 后的附加观测信息，优先复用 mihomo 现有能力
