package com.oceanbluecloud.ugreenconnect.vpn

import android.net.ConnectivityManager
import android.net.LocalServerSocket
import android.net.LocalSocket
import android.net.VpnService
import android.os.Build
import android.os.Process
import android.util.Log
import com.alibaba.fastjson.JSON
import java.io.BufferedReader
import java.io.InputStreamReader
import java.io.OutputStreamWriter
import java.net.InetAddress
import java.net.InetSocketAddress

/**
 * 为 Core 提供 Android 连接归属 UID 查询能力。
 *
 * Core 传入五元组后，这里调用 ConnectivityManager.getConnectionOwnerUid，
 * 返回内核认定的 owner uid，供 tun/process 规则使用。
 */
object UgreenConnectVpnOwnerUidServer {

    private const val TAG = "UgreenConnectOwnerUid"
    const val SOCKET_NAME = "ugreenconnect_vpn_owner_uid"
    private const val LOG_WINDOW_MS = 10_000L
    private const val STOP_JOIN_TIMEOUT_MS = 500L

    @Volatile
    private var running = false

    @Volatile
    private var vpnService: VpnService? = null

    private val statsLock = Any()
    private var statsWindowStartMs = System.currentTimeMillis()
    private var statsQueryCount = 0
    private var statsFailCount = 0
    private val statsTopRemote = LinkedHashMap<String, Int>()

    private var serverSocket: LocalServerSocket? = null
    private var acceptThread: Thread? = null

    @Volatile
    private var generation = 0L

    data class QueryRequest @JvmOverloads constructor(
        val network: String = "",
        val localIp: String = "",
        val localPort: Int = 0,
        val remoteIp: String = "",
        val remotePort: Int = 0
    )

    data class QueryResponse @JvmOverloads constructor(
        val uid: Int = Process.INVALID_UID,
        val error: String? = null
    )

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
                { acceptLoop(server, currentGeneration) },
                "UgreenConnectOwnerUidAccept"
            ).apply {
                isDaemon = true
                start()
            }
            Log.i(TAG, "owner uid server started: @$SOCKET_NAME sdk=${Build.VERSION.SDK_INT}")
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
        flushOwnerUidStats(force = true)
    }

    private fun acceptLoop(server: LocalServerSocket, loopGeneration: Long) {
        try {
            while (isCurrentGeneration(loopGeneration)) {
                val client = try {
                    server.accept()
                } catch (throwable: Throwable) {
                    if (isCurrentGeneration(loopGeneration)) {
                        Log.w(TAG, "owner uid accept failed", throwable)
                    }
                    break
                }
                Thread(
                    { handleClient(client) },
                    "UgreenConnectOwnerUidClient"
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
                Log.w(TAG, "owner uid accept thread still alive after join: reason=$reason")
            }
        } catch (error: InterruptedException) {
            Thread.currentThread().interrupt()
            Log.w(TAG, "interrupted while waiting owner uid accept thread: reason=$reason", error)
        }
    }

    private fun handleClient(socket: LocalSocket) {
        socket.use { localSocket ->
            val reader = BufferedReader(InputStreamReader(localSocket.inputStream))
            val writer = OutputStreamWriter(localSocket.outputStream)
            val line = runCatching { reader.readLine() }.getOrNull()
            var request: QueryRequest? = null
            val response = runCatching {
                require(!line.isNullOrBlank()) { "empty query" }
                val json = JSON.parseObject(line)
                request = QueryRequest(
                    network = json.getString("network") ?: "",
                    localIp = json.getString("localIp") ?: "",
                    localPort = json.getIntValue("localPort"),
                    remoteIp = json.getString("remoteIp") ?: "",
                    remotePort = json.getIntValue("remotePort")
                )
                val uid = queryOwnerUid(requireNotNull(request))
                recordOwnerUidQuery(request, uid, null)
                QueryResponse(uid = uid)
            }.getOrElse { error ->
                recordOwnerUidQuery(request, Process.INVALID_UID, error)
                Log.w(TAG, "owner uid query failed", error)
                QueryResponse(error = error.message ?: error.javaClass.simpleName)
            }
            runCatching {
                writer.write(JSON.toJSONString(response))
                writer.write("\n")
                writer.flush()
            }
        }
    }

    private fun queryOwnerUid(request: QueryRequest): Int {
        check(Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            "getConnectionOwnerUid requires Android 10+"
        }
        val service = vpnService ?: error("vpn service unavailable")
        val connectivityManager = service.getSystemService(ConnectivityManager::class.java)
            ?: error("connectivityManager unavailable")
        val protocol = when (request.network.trim().lowercase()) {
            "tcp" -> 6
            "udp" -> 17
            else -> error("unsupported network=${request.network}")
        }
        val local = InetSocketAddress(
            InetAddress.getByName(request.localIp),
            request.localPort
        )
        val remote = InetSocketAddress(
            InetAddress.getByName(request.remoteIp),
            request.remotePort
        )
        val uid = connectivityManager.getConnectionOwnerUid(protocol, local, remote)
        check(uid != Process.INVALID_UID) {
            "owner uid not found for ${request.network} ${request.localIp}:${request.localPort} -> ${request.remoteIp}:${request.remotePort}"
        }
        return uid
    }

    private fun recordOwnerUidQuery(request: QueryRequest?, uid: Int, error: Throwable?) {
        synchronized(statsLock) {
            flushOwnerUidStatsLocked(force = false)
            statsQueryCount += 1
            if (error != null || uid == Process.INVALID_UID) {
                statsFailCount += 1
            }
            request?.let {
                val remoteKey = "${it.network.lowercase()}://${it.remoteIp}:${it.remotePort}"
                statsTopRemote[remoteKey] = (statsTopRemote[remoteKey] ?: 0) + 1
            }
        }
    }

    private fun flushOwnerUidStats(force: Boolean) {
        synchronized(statsLock) {
            flushOwnerUidStatsLocked(force)
        }
    }

    private fun flushOwnerUidStatsLocked(force: Boolean) {
        val now = System.currentTimeMillis()
        if (!force && now - statsWindowStartMs < LOG_WINDOW_MS) {
            return
        }
        if (statsQueryCount > 0 || statsFailCount > 0) {
            val topRemote = statsTopRemote.maxByOrNull { it.value }
            Log.i(
                TAG,
                "owner uid summary winMs=${now - statsWindowStartMs} queryCount=$statsQueryCount " +
                    "failCount=$statsFailCount topRemote=${topRemote?.key ?: "-"} topHits=${topRemote?.value ?: 0}"
            )
        }
        statsWindowStartMs = now
        statsQueryCount = 0
        statsFailCount = 0
        statsTopRemote.clear()
    }
}
