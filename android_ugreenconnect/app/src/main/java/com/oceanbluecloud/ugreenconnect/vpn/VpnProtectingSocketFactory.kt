package com.oceanbluecloud.ugreenconnect.vpn

import android.net.VpnService
import android.util.Log
import java.net.InetAddress
import java.net.Socket
import javax.net.SocketFactory

/**
 * 在 VPN 全隧道已建立时，对管理面/云端 API 的 TCP 连接调用 [VpnService.protect]，
 * 避免本 App 的 OkHttp 流量再次进入 TUN 却无法被 Core 正确转发（timeout / UnknownHost）。
 */
internal class VpnProtectingSocketFactory(
    private val vpnService: VpnService,
) : SocketFactory() {

    override fun createSocket(): Socket = protect(Socket())

    override fun createSocket(host: String, port: Int): Socket =
        protect(Socket()).apply { connect(java.net.InetSocketAddress(host, port), 0) }

    override fun createSocket(host: String, port: Int, localHost: InetAddress, localPort: Int): Socket =
        protect(Socket()).apply {
            bind(java.net.InetSocketAddress(localHost, localPort))
            connect(java.net.InetSocketAddress(host, port), 0)
        }

    override fun createSocket(host: InetAddress, port: Int): Socket =
        protect(Socket()).apply { connect(java.net.InetSocketAddress(host, port), 0) }

    override fun createSocket(
        address: InetAddress,
        port: Int,
        localAddress: InetAddress,
        localPort: Int,
    ): Socket = protect(Socket()).apply {
        bind(java.net.InetSocketAddress(localAddress, localPort))
        connect(java.net.InetSocketAddress(address, port), 0)
    }

    private fun protect(socket: Socket): Socket {
        if (!vpnService.protect(socket)) {
            Log.w(TAG, "VpnService.protect(socket) returned false")
        }
        return socket
    }

    companion object {
        private const val TAG = "VpnProtectSocketFactory"
    }
}
