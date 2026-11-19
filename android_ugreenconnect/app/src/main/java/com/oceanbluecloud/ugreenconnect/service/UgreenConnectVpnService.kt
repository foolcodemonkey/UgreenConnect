package com.oceanbluecloud.ugreenconnect.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.os.FileObserver
import android.os.Handler
import android.os.Looper
import android.os.ParcelFileDescriptor
import android.system.OsConstants
import android.util.Log
import androidx.core.app.NotificationCompat
import com.oceanbluecloud.ugreenconnect.MainActivity
import com.oceanbluecloud.ugreenconnect.R
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostProcess
import com.oceanbluecloud.ugreenconnect.runtime.android.UgreenConnectNativeTunnel
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectDataplaneSpec
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectDataplaneSpecStore
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpnOwnerUidServer
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpnProtectServer
import java.io.IOException
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicReference

/**
 * Android 系统 [VpnService] 实现：向系统申请虚拟网卡（TUN），拿到可读写数据面的 fd。
 *
 * ## 为什么必须是 VpnService
 * - 普通 App 无法自己创建 TUN；只有 [VpnService.Builder.establish] 能在用户授权后
 *   由 Framework 创建 TUN 并返回 [ParcelFileDescriptor]。
 * - mihomo-core 支持 `tun.file-descriptor`，但 **不能** 代替 App 调用 establish。
 *
 * ## 本类做什么
 * 1. 前台服务（Android 8+ 要求）
 * 2. 使用 Host 产出的 DataplaneSpec 配置地址/路由/DNS/MTU
 * 3. [establishVpn] 成功后立刻把 fd 交给 native runtime
 * 4. native tunnel attach 成功后把 fd 写入 [UgreenConnectVpn]
 * 5. [teardownVpn] 关闭 PFD，避免 fd 泄漏
 */
class UgreenConnectVpnService : VpnService() {
    private val establishLock = Any()
    private val mainHandler = Handler(Looper.getMainLooper())
    private var dataplaneSpecObserver: FileObserver? = null

    override fun onCreate() {
        super.onCreate()
        activeInstance = this
        startDataplaneSpecObserver()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                teardownVpn()
                stopForeground(STOP_FOREGROUND_REMOVE)
                return START_NOT_STICKY
            }
            else -> {
                // 必须先前台，再 establish（否则高版本系统可能杀进程）
                startForeground(NOTIFICATION_ID, buildNotification())
                if (!establishVpn()) {
                    stopForeground(STOP_FOREGROUND_REMOVE)
                    stopSelf()
                    return START_NOT_STICKY
                }
            }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        if (activeInstance === this) {
            activeInstance = null
        }
        teardownVpn()
        stopDataplaneSpecObserver()
        stopCapabilityServers()
        super.onDestroy()
    }

    /**
     * 用户在系统设置里撤销 VPN 授权，或另一 VPN App 抢占时回调。
     * 必须释放 TUN，否则 fd 泄漏。
     */
    override fun onRevoke() {
        Log.w(TAG, "VPN permission revoked by system")
        teardownVpn()
        stopCapabilityServers()
        super.onRevoke()
    }

    /**
     * 核心：组装 [VpnService.Builder] 并 [establish]。
     *
     * @return true 表示 TUN 已创建且 fd 已交给 [UgreenConnectVpn]
     */
    private fun establishVpn(): Boolean {
        val spec = UgreenConnectDataplaneSpecStore.load(this).getOrElse { error ->
            Log.e(TAG, "Failed to load dataplane spec", error)
            if (!UgreenConnectVpn.isEstablished()) {
                UgreenConnectVpn.markFailed(error.message ?: "dataplane spec missing")
            }
            return false
        }
        return establishVpn(spec)
    }

    private fun establishVpn(spec: UgreenConnectDataplaneSpec): Boolean = synchronized(establishLock) {
        teardownVpn()
        UgreenConnectVpn.markConnecting()

        runCatching {
            val vpnSpec = spec.vpnSpec
            val builder = Builder()
                .setSession(vpnSpec.sessionName)
                .setMtu(vpnSpec.mtu)
                .addAddress(
                    vpnSpec.ipv4Address,
                    vpnSpec.ipv4PrefixLength
                )

            // 系统路由：匹配到的流量进入本 TUN
            vpnSpec.routes.forEach { route ->
                builder.addRoute(route.address, route.prefixLength)
            }
            vpnSpec.dnsServers.forEach { dns ->
                builder.addDnsServer(dns)
            }
            vpnSpec.ipv6Address
                ?.takeIf { it.isNotBlank() && vpnSpec.allowIpv6 }
                ?.let { ipv6 ->
                    builder.addAddress(ipv6, vpnSpec.ipv6PrefixLength)
                }

            applyAccessControl(builder, vpnSpec)

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                builder.allowFamily(OsConstants.AF_INET)
                if (vpnSpec.allowIpv6) {
                    builder.allowFamily(OsConstants.AF_INET6)
                }
                builder.setMetered(vpnSpec.metered)
                builder.setBlocking(vpnSpec.blocking)
                if (vpnSpec.allowBypass) {
                    builder.allowBypass()
                }
            }

            // 向系统申请 TUN；失败常见原因：未授权、已有其他 VPN、参数非法
            val tunInterface = builder.establish()
                ?: throw IllegalStateException("VpnService.Builder.establish() returned null")

            val fd = tunInterface.fd
            require(fd >= 0) { "Invalid TUN fd=$fd" }

            // 必须持有 PFD 引用，否则可能被 GC 提前关闭 fd
            tunInterfaceRef.set(tunInterface)
            UgreenConnectVpnProtectServer.start(this)
            UgreenConnectVpnOwnerUidServer.start(this)
            val attach = UgreenConnectNativeTunnel.attach(this, fd)
            if (!attach.success) {
                throw IllegalStateException(attach.message.ifBlank { "native tunnel attach failed" })
            }
            UgreenConnectVpn.markConnected(fd)
            attachedSpecKeyRef.set(spec.tunnelIdentityKey())
            Log.i(
                TAG,
                "TUN established and native tunnel attached: fd=$fd, version=${spec.version}, hash=${spec.hash}, " +
                    "address=${vpnSpec.ipv4Address}/${vpnSpec.ipv4PrefixLength}, mtu=${vpnSpec.mtu}"
            )
            true
        }.getOrElse { error ->
            Log.e(TAG, "Failed to establish TUN", error)
            teardownVpn()
            UgreenConnectVpn.markFailed(error.message ?: "establish failed")
            false
        }
    }

    /** 关闭 TUN 并清空 [UgreenConnectVpn] 状态 */
    private fun teardownVpn() {
        if (UgreenConnectVpn.isEstablished()) {
            val detach = UgreenConnectNativeTunnel.detach()
            if (!detach.success) {
                Log.w(TAG, "native tunnel detach failed during teardown: ${detach.message}")
            }
        }
        runCatching {
            tunInterfaceRef.getAndSet(null)?.close()
        }.onFailure { error ->
            Log.w(TAG, "Error closing TUN interface", error)
        }
        attachedSpecKeyRef.set("")
        UgreenConnectVpn.markDisconnected()
    }

    private fun startDataplaneSpecObserver() {
        if (dataplaneSpecObserver != null) {
            return
        }
        val dir = UgreenConnectDataplaneSpecStore.specDirectory(this)
        if (!dir.isDirectory) {
            Log.i(TAG, "dataplane spec observer skipped; runtime dir missing: ${dir.absolutePath}")
            return
        }
        @Suppress("DEPRECATION")
        dataplaneSpecObserver = object : FileObserver(
            dir.absolutePath,
            FileObserver.CLOSE_WRITE or FileObserver.MOVED_TO or FileObserver.MODIFY
        ) {
            override fun onEvent(event: Int, path: String?) {
                if (path != UgreenConnectDataplaneSpecStore.SPEC_FILE_NAME) {
                    return
                }
                mainHandler.post {
                    reestablishIfDataplaneSpecChanged()
                }
            }
        }.also { observer ->
            observer.startWatching()
            Log.i(TAG, "dataplane spec observer started: ${dir.absolutePath}")
        }
    }

    private fun stopDataplaneSpecObserver() {
        dataplaneSpecObserver?.stopWatching()
        dataplaneSpecObserver = null
    }

    private fun reestablishIfDataplaneSpecChanged() {
        if (!UgreenConnectVpn.isEstablished() || reestablishingFromSpecChange.get()) {
            return
        }
        val spec = UgreenConnectDataplaneSpecStore.load(this).getOrElse { error ->
            Log.w(TAG, "dataplane spec changed but reload failed; keep current TUN", error)
            return
        }
        val currentKey = spec.tunnelIdentityKey()
        val attachedKey = attachedSpecKeyRef.get()
        if (attachedKey.isBlank() || currentKey == attachedKey) {
            return
        }
        if (!reestablishingFromSpecChange.compareAndSet(false, true)) {
            return
        }
        try {
            Log.i(
                TAG,
                "dataplane spec changed; re-establishing TUN: attachedHash=$attachedKey newHash=$currentKey"
            )
            establishVpn(spec)
        } finally {
            reestablishingFromSpecChange.set(false)
        }
    }

    private fun stopCapabilityServers() {
        UgreenConnectVpnProtectServer.stop(this)
        UgreenConnectVpnOwnerUidServer.stop(this)
    }

    private fun attachRuntimeDataplane(): Boolean {
        return UgreenConnectVpn.isEstablished()
    }

    private fun detachRuntimeDataplane(): Boolean {
        return UgreenConnectNativeTunnel.detach().success
    }

    private fun buildNotification(): Notification {
        ensureNotificationChannel()
        val pendingIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setContentTitle(getString(R.string.vpn_service_notification_title))
            .setContentText(getString(R.string.vpn_service_notification_text))
            .setSmallIcon(R.mipmap.ic_launcher)
            .setContentIntent(pendingIntent)
            .setOngoing(true)
            .build()
    }

    private fun ensureNotificationChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) {
            return
        }
        val manager = getSystemService(NotificationManager::class.java) ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            getString(R.string.vpn_service_channel_name),
            NotificationManager.IMPORTANCE_LOW
        )
        manager.createNotificationChannel(channel)
    }

    private fun applyAccessControl(
        builder: Builder,
        vpnSpec: UgreenConnectDataplaneSpec.VpnSpec
    ) {
        val mode = vpnSpec.accessControlMode.trim().lowercase()
        when (mode) {
            "allow" -> {
                vpnSpec.allowedPackages.forEach { pkg ->
                    runCatching { builder.addAllowedApplication(pkg) }
                }
            }

            "disallow", "" -> {
                val packages = vpnSpec.disallowedPackages.ifEmpty { listOf(packageName) }
                packages.forEach { pkg ->
                    runCatching { builder.addDisallowedApplication(pkg) }
                }
            }
        }
    }

    companion object {
        private const val TAG = "UgreenConnectVpnService"
        const val ACTION_STOP = "com.oceanbluecloud.ugreenconnect.vpn.STOP"
        private const val CHANNEL_ID = "ugreenconnect_vpn"
        private const val NOTIFICATION_ID = 1002

        /** 持有 establish 返回的 PFD，防止 fd 被提前关闭 */
        private val tunInterfaceRef = AtomicReference<ParcelFileDescriptor?>(null)
        private val attachedSpecKeyRef = AtomicReference("")
        private val reestablishingFromSpecChange = AtomicBoolean(false)

        @Volatile
        internal var activeInstance: UgreenConnectVpnService? = null

        fun start(context: Context) {
            val intent = Intent(context, UgreenConnectVpnService::class.java)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                context.startForegroundService(intent)
            } else {
                context.startService(intent)
            }
        }

        fun stop(context: Context) {
            val intent = Intent(context, UgreenConnectVpnService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }

        fun startRuntimeProcess(context: Context) {
            UgreenConnectHostService.start(context)
        }

        fun stopRuntimeProcess(context: Context) {
            UgreenConnectHostService.stop(context)
        }

        fun restartRuntimeProcess(context: Context) {
            UgreenConnectHostProcess.stop()
            try {
                UgreenConnectHostProcess.ensureRunning(context)
            } catch (error: IOException) {
                throw IllegalStateException("重启 runtime 失败: ${error.message}", error)
            }
        }

        fun attachRuntimeDataplane(): Boolean {
            val service = activeInstance
            if (service == null) {
                Log.w(TAG, "attachRuntimeDataplane: no active VpnService")
                return false
            }
            return service.attachRuntimeDataplane()
        }

        fun detachRuntimeDataplane(): Boolean {
            val service = activeInstance
            if (service != null) {
                return service.detachRuntimeDataplane()
            }
            Log.i(TAG, "detachRuntimeDataplane: no active VpnService")
            return UgreenConnectNativeTunnel.detach().success
        }
    }
}
