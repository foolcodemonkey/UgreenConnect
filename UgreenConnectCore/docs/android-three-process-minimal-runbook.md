# Android 三进程最小运行手册（Core + Host + MQTT）

更新时间：2026-05-22

适用目标：
- Android 先走「进程模式」落地，不做 SO/JNI 改造。
- 进程组成：`mihomo` + `mihomo-host` + `mihomo-mqtt-gateway`。

## 1. 先构建 arm64 二进制

在仓库 `src` 目录执行：

```bash
chmod +x ./build-android-arm64.sh
./build-android-arm64.sh
```

产物默认在：

```text
src/output/android-arm64/
  bin/
    mihomo
    mihomo-host
    mihomo-mqtt-gateway
  runtime/
    mqtt-gateway.json
```

## 2. Android 端目录约定

建议在 `filesDir` 下使用：

```text
<filesDir>/ugreenconnect/
  bin/
    mihomo
    mihomo-host
    mihomo-mqtt-gateway
  runtime/
    config.yaml
    mqtt-gateway.json
  log/
```

注意：
- `bin/*` 必须 `chmod +x`。
- `runtime/mqtt-gateway.json` 需要替换 `deviceId/username/password`。

## 3. 启动顺序

只需要启动 `mihomo-host`，Host 会按配置自动拉起 Core 和 MQTT 网关：

```bash
./mihomo-host \
  -host-api 127.0.0.1:19090 \
  -home-dir /data/user/0/<your.package>/files/ugreenconnect/runtime \
  -runtime-dir /data/user/0/<your.package>/files/ugreenconnect/runtime \
  -log-dir /data/user/0/<your.package>/files/ugreenconnect/log \
  -config /data/user/0/<your.package>/files/ugreenconnect/runtime/config.yaml \
  -core-bin /data/user/0/<your.package>/files/ugreenconnect/bin/mihomo \
  -mqtt-gateway-bin /data/user/0/<your.package>/files/ugreenconnect/bin/mihomo-mqtt-gateway \
  -mqtt-gateway-config /data/user/0/<your.package>/files/ugreenconnect/runtime/mqtt-gateway.json \
  -mqtt-gateway-base-url http://127.0.0.1:18092 \
  -mqtt-gateway-autostart \
  -business-api-base-url http://app.v4.oceanbluecloud.com \
  -ctrl-api-base-url http://ctrl.v4.oceanbluecloud.com
```

说明：
- `-mqtt-gateway-bin` 必须显式传，不要用默认值（默认值是 `.exe` 路径逻辑）。
- `-home-dir/-runtime-dir/-log-dir` 建议都指向 App 私有可写目录。

## 4. App 侧接口调用顺序

1. 健康检查：`GET http://127.0.0.1:19090/health`
2. 登录：`POST /api/login`
3. 连接：`POST /api/host/connect`
4. 轮询状态：`GET /api/host/status`
5. 断开：`POST /api/host/disconnect`

可选排障接口：
- `GET /api/host/message/status`
- `GET /api/host/dataplane`
- `POST /api/host/probe`

## 5. 必要配置与风险提示

1. Android 的 `VpnService` 与 TUN fd 注入，当前三进程模式还未在本仓封装完成，需你在 Android 宿主层接管。
2. 这个方案目标是先跑通控制面 + 进程协同；后续再做 `c-shared/.so + JNI` 收敛。
3. 若 `connect` 一直失败，先看 Host 日志里是否是 MQTT 网关未就绪或 `register/nel/query` 失败。

