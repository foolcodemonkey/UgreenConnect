## 1. OpenSpec Baseline

- [ ] 1.1 冻结 Android 端打通的 change 范围，确认本 change 覆盖 App/Host/Core 三方契约
- [ ] 1.2 补齐 Android 端打通 capability spec，明确连接模型、attach 契约和验收标准
- [ ] 1.3 统一 Android 相关现有方案文档的术语，至少对齐 `CONNECTED_CONTROL`、`attach`、`stub`、`DataplaneSpec`

## 2. Host Android Foundation

- [ ] 2.1 审查并固化 `platform_overrides.go`、`child_env.go`、`http_outbound.go`、`exec_bin.go` 的 Android 主链路用法
- [ ] 2.2 确认 Android 启动时 `Host` 能稳定完成 bootstrap、runtime dir、config path 和 child env 准备
- [ ] 2.3 校验 Android 模式下 `Host` 不再默认套用 Windows 桌面 TUN 路径

## 3. TUN Attach Contract

- [ ] 3.1 固化 Android 宿主 App 到 `UgreenConnectHost` 的 fd 传递协议
- [ ] 3.2 规范 `/api/host/tun/attach`、`/api/host/tun/detach`、`/api/host/tun/status` 的请求、响应和失败码
- [ ] 3.3 明确 attach 前置条件、stub 降级条件和 fd 失效处理逻辑
- [ ] 3.4 在 runtime 状态中可观测 attach 是否成功、是否处于 stub、失败原因是什么

## 4. Unified Dataplane Spec

- [ ] 4.1 定义 `RuntimeConfig`、`VpnSpec`、`TunAttachSpec` 的最小字段集合
- [ ] 4.2 为三类输出增加共享 `version/hash`，防止 Android Builder 和 Core 渲染双源漂移
- [ ] 4.3 让 Android `VpnService.Builder` 和 `Host/Core` 渲染都只消费统一 spec，而不是各自维护静态常量

## 5. Android State Model Integration

- [ ] 5.1 在 `UgreenConnectHost` 中落实 Android 控制面优先状态机
- [ ] 5.2 明确 `CONNECTING`、`CONNECTED_CONTROL`、`ANDROID_TUN_WAIT_ATTACH`、`CONNECTED` 的状态切换条件
- [ ] 5.3 确保 UI 或宿主 App 可以区分“控制面可用”和“完整数据面可用”

## 6. Core Rendering and Dataplane Behavior

- [ ] 6.1 固化 Android inherited-fd 模式渲染规则，例如 `stack: system`、`file-descriptor`、`auto-route: false`
- [ ] 6.2 明确 Android DNS、`dns-hijack`、route、IPv6 初期策略的统一语义
- [ ] 6.3 识别哪些 `stub`、`patch`、`restart` 逻辑是过渡能力，哪些必须退出长期正式路径

## 7. End-to-End Validation

- [ ] 7.1 打通 Android 宿主 App -> Host -> Core 的最小联调路径
- [ ] 7.2 验证 attach 后真实业务流量是否完成 TUN ingress、DNS 处理、raw-ip 转发和写回
- [ ] 7.3 补充运行日志与 runtime 字段，确保能区分控制面 ready、fd ready、attach ready、dataplane ready
- [ ] 7.4 建立最小联调清单，覆盖连接、断开、attach 重试、stub 降级和恢复

## 8. Packaging and Delivery

- [ ] 8.1 审查 `build-android-arm64.sh` 和 `sync-android-assets.sh` 是否满足当前 Android 宿主工程交付方式
- [ ] 8.2 明确 Host/Core 产物如何同步到 Android 宿主工程私有目录或 `jniLibs`
- [ ] 8.3 补齐一套可重复执行的 Android 打包、同步、安装和联调流程
