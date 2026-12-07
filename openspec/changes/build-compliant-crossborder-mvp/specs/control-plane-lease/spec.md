# Control Plane Lease & Policy Specification

## ADDED Requirements

### Requirement: 多租户身份、企业 KYC 门禁与套餐配额模型
控制中心 SHALL 维护解耦的 `teams`、`users` 与 `user_identities` 数据模型（持久化至 SQLite），并在签发连接租约前强制校验企业实名准入（`kyc_status == approved`）、团队套餐配额（`plan`、`allowed_platforms`、`max_seats`、`max_exits`）与用户状态（`active` / `disabled`）；出口模型 SHALL 区分 `exit_type`（`kernel_wg` / `isp_proxy`）。

#### Scenario: 未通过企业 KYC 审核的团队禁止签发租约
- **WHEN** 团队 `kyc_status` 为 `pending` 或 `rejected` 且其成员调用 `POST /api/connect/lease`
- **THEN** 控制中心 MUST 返回 `403 Forbidden`（业务码 `4033`）拒绝签发租约，从代码层面确保仅服务合规企业客户（To B）

#### Scenario: 免费版仅允许 Windows 端请求连接
- **WHEN** 属于 `free` 套餐团队的员工携带 `platform=macos` 调用 `POST /api/connect/lease`
- **THEN** 控制中心 SHALL 拒绝该请求并返回明确的套餐受限错误码，不允许签发连接租约

#### Scenario: 为企业 SSO 预留身份绑定表
- **WHEN** 用户通过账号密码或未来接入的钉钉/飞书 SSO 完成认证
- **THEN** 控制中心 MUST 通过 `user_identities` 映射到内部统一 `user_id`，后续出口权限、连接租约与 WireGuard 密钥分配均仅依赖 `user_id`

### Requirement: 店铺出口列表与平台无关连接租约
控制中心 SHALL 提供 `GET /api/exits` 返回当前员工有权限使用的海外店铺出口列表（含在线状态、期望出口 IP、最近上报 IP），并提供 `POST /api/connect/lease` 签发平台无关的结构化连接契约（严禁下发写死的平台特定 `sing-box` 完整 JSON）。

#### Scenario: 合法员工请求指定店铺出口租约
- **WHEN** 已登录且处于 `active` 状态的员工携带 `platform=windows` 与已授权的 `exitId` 调用 `POST /api/connect/lease`
- **THEN** 控制中心 SHALL 为该员工分配或复用该出口对应 `/24` 子网内的唯一 `/32` 虚拟 IP（如 `10.100.<exitId>.<userSlot>/32`）及 WireGuard 密钥对，返回包含 `exitId`、`expectedExitIp`、`primary(wireguard, mtu=1280)`、`routing(mode, bypassCidrs, killSwitch=true)` 与 `policyVersion` 的连接契约，并递增对应国内 NC 的 `config_version`

#### Scenario: 未授权出口被拒绝
- **WHEN** 员工请求的 `exitId` 不在其团队或个人授权范围内
- **THEN** 控制中心 SHALL 返回 `403 Forbidden` 且不生成任何 Peer 授权记录

### Requirement: 企业黑白名单策略分层下发
控制中心 SHALL 维护企业级自定义路由策略（强制直连白名单、强制代理名单、禁止访问黑名单）及递增的 `policy_version`，供客户端在登录成功后拉取并在连接租约/心跳中按版本号增量刷新。

#### Scenario: 策略版本一致时免重复下发
- **WHEN** 客户端携带本地缓存的 `policyVersion` 与服务端当前版本一致
- **THEN** 控制中心 SHALL 返回策略未变更标记，客户端继续复用本地缓存策略

### Requirement: 实时踢人与会话吊销
控制中心 SHALL 提供管理员踢人接口 `POST /api/admin/users/:id/kick`（同时供未来钉钉/飞书离职事件回调复用），立即禁用用户、吊销其全部 `accessToken`/`refreshToken`，并将该用户的 WireGuard Peer 从国内 NC 期望状态列表中移除。

#### Scenario: 管理员踢出离职员工
- **WHEN** 管理员调用 `POST /api/admin/users/:id/kick`
- **THEN** 该员工后续任意心跳或 API 请求 MUST 返回 `401 Unauthorized`，且对应国内 NC 的 `config_version` 立即递增并移除该员工 Peer 记录

### Requirement: 全链路 HTTPS 与审计日志
控制中心在生产/演示环境部署时 MUST 通过 HTTPS（TLS）对外提供服务，并记录核心连接与安全审计事件（登录、租约签发、出口 IP 漂移告警、踢人操作）。

#### Scenario: 记录连接租约审计事件
- **WHEN** 控制中心成功签发一次连接租约或执行一次踢人操作
- **THEN** 控制中心 SHALL 在持久化审计日志中写入时间、团队 ID、用户 ID、目标出口 ID、客户端平台与操作类型
