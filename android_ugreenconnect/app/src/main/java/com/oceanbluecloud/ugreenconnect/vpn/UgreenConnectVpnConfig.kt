package com.oceanbluecloud.ugreenconnect.vpn

/**
 * VPN / TUN 的静态参数，供 [android.net.VpnService.Builder] 使用。
 *
 * ## 作用
 * - 把「接口地址、路由、DNS、MTU」从 Service 里抽离，方便与 mihomo `config.yaml` 里 tun 段对齐或统一修改。
 * - 仅描述 **App 侧** 向系统申请 VPN 时填什么；不等于 Core 已接管数据面。
 *
 * ## 与后续 Core 的关系
 * Host 生成完整配置时可能使用 `localVNetTUNAddress()` 等动态地址；
 * 此处是 **建立系统 TUN 外壳** 时的初始参数，后续注入 fd 给 mihomo 时地址需保持一致。
 */
object UgreenConnectVpnConfig {

    /** 系统 VPN 设置里显示的会话名（状态栏 VPN 钥匙长按可见） */
    const val SESSION_NAME = "UgreenConnect"

    /**
     * 虚拟网卡在 App 进程内的 IPv4 地址。
     * /30 时另一端通常为 198.18.0.2，与 Core 默认 fake-ip/tun 地址族对齐。
     */
    const val IPV4_ADDRESS = "198.18.0.1"

    /** 子网前缀长度，30 表示点对点小段（/30） */
    const val IPV4_PREFIX_LENGTH = 30

    /**
     * 最大传输单元，与 mihomo Host 侧生成 tun 配置时常用的 1400 对齐，
     * 避免分片异常。
     */
    const val MTU = 1400

    /**
     * 进入 TUN 的 IPv4 路由表项（[UgreenConnectVpnService] 对每个条目调用 `addRoute`）。
     *
     * - `0.0.0.0/0`：全隧道
     * - `198.18.0.2/32`：显式把虚拟 TUN DNS 地址纳入路由语义
     */
    val IPV4_ROUTES: List<Pair<String, Int>> = listOf(
        "0.0.0.0" to 0,
        "198.18.0.2" to 32,
    )

    /**
     * 系统在 VPN 连接期间下发给应用的 DNS。
     *
     * 不能使用 [127.0.0.1]：`VpnService.Builder.addDnsServer` 会抛 `Bad address`。
     * 这里使用 TUN 内虚拟 DNS 地址，而不是公网 DNS，
     * 保持 Android 被告知的 DNS 与 Core tun 模型一致。
     */
    val DNS_SERVERS: List<String> = listOf(
        "198.18.0.2",
    )
}
