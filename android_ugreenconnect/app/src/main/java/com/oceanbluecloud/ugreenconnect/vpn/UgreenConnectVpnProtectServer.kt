package com.oceanbluecloud.ugreenconnect.vpn

import android.net.LocalServerSocket
import android.net.LocalSocket
import android.net.VpnService
import android.os.ParcelFileDescriptor
import android.util.Log
import java.io.FileDescriptor

/**
 * 为 Host/Core 提供一个本地 protect(fd) 服务。
 *
 * 它与 TUN fd 传递一样使用 Unix domain socket + ancillary fd，
 * 但方向相反：这里由 Host/Core 把待豁免的 socket fd 交给 VpnService，
 * 再由 VpnService.protect(fd) 告诉内核此连接不要回流到 VPN。
 */
object UgreenConnectVpnProtectServer {

    private const val TAG = "UgreenConnectProtect"
    const val SOCKET_NAME = "ugreenconnect_vpn_protect"
    private const val STOP_JOIN_TIMEOUT_MS = 500L

    @Volatile
    private var running = false

    @Volatile
    private var vpnService: VpnService? = null

    private var serverSocket: LocalServerSocket? = null
    private var acceptThread: Thread? = null

    @Volatile
    private var generation = 0L

    fun start(service: VpnService) {
        val staleThread = synchronized(this) {
            vpnService = service
            if (running && serverSocket != null) {
                return
            }
            acceptThread?.takeIf { it.isAlive }
        }
        joinAcceptThread(staleThread, "before start")

        synchronized(this) {
            vpnService = service
            if (running && serverSocket != null) {
                return
            }
            if (acceptThread === staleThread && staleThread?.isAlive == false) {
                acceptThread = null
            }
            generation += 1
            val currentGeneration = generation
            val server = LocalServerSocket(SOCKET_NAME)
            serverSocket = server
            running = true
            acceptThread = Thread(
                {
                    acceptLoop(server, currentGeneration)
                },
                "UgreenConnectProtectAccept"
            ).apply {
                isDaemon = true
                start()
            }
            Log.i(TAG, "protect server started: @$SOCKET_NAME")
        }
    }

    fun stop(service: VpnService? = null) {
        val threadToJoin: Thread?
        synchronized(this) {
            if (service == null || vpnService === service) {
                vpnService = null
            }
            generation += 1
            running = false
            val server = serverSocket
            serverSocket = null
            threadToJoin = acceptThread
            runCatching { server?.close() }
        }
        joinAcceptThread(threadToJoin, "stop")
        synchronized(this) {
            if (acceptThread === threadToJoin) {
                acceptThread = null
            }
        }
    }

    private fun acceptLoop(server: LocalServerSocket, loopGeneration: Long) {
        try {
            while (isCurrentGeneration(loopGeneration)) {
                val client = try {
                    server.accept()
                } catch (throwable: Throwable) {
                    if (isCurrentGeneration(loopGeneration)) {
                        Log.w(TAG, "protect accept failed", throwable)
                    }
                    break
                }
                Thread(
                    { handleClient(client) },
                    "UgreenConnectProtectClient"
                ).apply {
                    isDaemon = true
                    start()
                }
            }
        } finally {
            synchronized(this) {
                if (generation == loopGeneration && serverSocket === server) {
                    running = false
                    serverSocket = null
                    acceptThread = null
                }
            }
        }
    }

    private fun isCurrentGeneration(loopGeneration: Long): Boolean {
        return running && generation == loopGeneration
    }

    private fun joinAcceptThread(thread: Thread?, reason: String) {
        if (thread == null || thread === Thread.currentThread()) {
            return
        }
        try {
            thread.join(STOP_JOIN_TIMEOUT_MS)
            if (thread.isAlive) {
                Log.w(TAG, "protect accept thread still alive after join: reason=$reason")
            }
        } catch (error: InterruptedException) {
            Thread.currentThread().interrupt()
            Log.w(TAG, "interrupted while waiting protect accept thread: reason=$reason", error)
        }
    }

    private fun handleClient(socket: LocalSocket) {
        socket.use { localSocket ->
            val input = localSocket.inputStream
            val output = localSocket.outputStream
            val payload = ByteArray(1)
            val count = runCatching { input.read(payload) }.getOrDefault(-1)
            val fds = localSocket.ancillaryFileDescriptors ?: emptyArray()
            val protectedOk = count >= 0 && fds.any { protectOne(it) }
            runCatching {
                output.write(if (protectedOk) 0 else 1)
                output.flush()
            }
            if (!protectedOk) {
                Log.w(TAG, "protect request failed: read=$count fdCount=${fds.size}")
            }
        }
    }

    private fun protectOne(fd: FileDescriptor): Boolean {
        val service = vpnService ?: return true
        val vpnState = UgreenConnectVpn.getState()
        if (vpnState != UgreenConnectVpn.State.CONNECTED) {
            Log.i(TAG, "protect no-op: vpnState=$vpnState")
            return true
        }
        return runCatching {
            ParcelFileDescriptor.dup(fd).use { pfd ->
                service.protect(pfd.fd)
            }
        }.getOrElse { error ->
            Log.w(TAG, "protect(fd) failed", error)
            false
        }.also { protected ->
            if (!protected) {
                Log.w(TAG, "protect(fd) returned false, vpnState=$vpnState")
            }
        }
    }
}
