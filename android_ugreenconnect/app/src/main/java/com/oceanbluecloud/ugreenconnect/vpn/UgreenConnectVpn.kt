package com.oceanbluecloud.ugreenconnect.vpn

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.net.VpnService
import android.util.Log
import com.oceanbluecloud.ugreenconnect.service.UgreenConnectVpnService
import kotlinx.coroutines.delay
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicReference
import javax.net.SocketFactory
import kotlin.coroutines.resume
import kotlin.coroutines.suspendCoroutine

/**
 * VPN 门面：UI / 业务层只依赖本类，不直接操作 [UgreenConnectVpnService]。
 *
 * ## 分层职责
 * ```
 * UI (AppRootScreen 等)
 *     ↓ prepare / start / stop / getTunFd
 * UgreenConnectVpn（本文件，进程内状态 + 权限）
 *     ↓ startForegroundService
 * UgreenConnectVpnService（系统 VpnService，establish TUN）
 *     ↓ [UgreenConnectTunFdTransfer] SCM_RIGHTS → Host tun-fd.sock
 *     ↓ POST /api/host/tun/attach → Core（file-descriptor: 3）
 * mihomo-core
 * ```
 *
 * ## 当前范围
 * - 申请 VPN 授权、启动/停止 VPN Service、读取 TUN fd 与状态。
 * - fd 传递见 [UgreenConnectTunFdTransfer] 与 [com.oceanbluecloud.ugreenconnect.network.api.HostTunApi]。
 */
object UgreenConnectVpn {

    private const val TUN_READY_POLL_MS = 200L
    private const val TUN_READY_TIMEOUT_MS = 8_000L

    private const val TAG = "UgreenConnectVpn"

    /** VPN 生命周期状态（App 进程内缓存，与系统 VPN 实际状态应对齐） */
    enum class State {
        /** 未建立或已 teardown */
        DISCONNECTED,
        /** 正在 establish */
        CONNECTING,
        /** establish 成功，[getTunFd] 有效 */
        CONNECTED,
        /** 用户拒绝授权或 establish 失败 */
        FAILED
    }

    private val stateRef = AtomicReference(State.DISCONNECTED)

    /**
     * 系统 TUN 的 Unix fd（仅 App 进程有效）。
     * 子进程（mihomo-core）不能直接使用此整型，须通过 socket 传递 dup 后的 fd。
     */
    private val tunFdRef = AtomicInteger(-1)

    private val lastErrorRef = AtomicReference<String?>(null)

    /** 单次 prepare 流程的回调（用户点完系统 VPN 弹窗后触发） */
    private var prepareCallback: ((Boolean) -> Unit)? = null

    /**
     * 由 MainActivity 注入的 Activity Result 启动器。
     * 避免在 object 里持有 Activity 引用导致泄漏。
     */
    @Volatile
    private var prepareLauncher: ((Intent) -> Unit)? = null

    /**
     * 在 [androidx.activity.ComponentActivity.onCreate] 中调用一次。
     * 示例见 [com.oceanbluecloud.ugreenconnect.MainActivity]。
     */
    fun bindPrepareLauncher(launcher: (Intent) -> Unit) {
        prepareLauncher = launcher
    }

    fun getState(): State = stateRef.get()

    /**
     * @return 有效 fd（≥0）或 -1。仅当 [State.CONNECTED] 时有效。
     */
    fun getTunFd(): Int {
        val fd = tunFdRef.get()
        return if (stateRef.get() == State.CONNECTED && fd >= 0) fd else -1
    }

    fun getLastError(): String? = lastErrorRef.get()

    fun isEstablished(): Boolean = getTunFd() >= 0

    /**
     * 检查/申请 VPN 权限。
     *
     * - [VpnService.prepare] 返回 null：已授权，可直接 start Service。
     * - 返回 Intent：需用户确认，通过 [bindPrepareLauncher] 拉起系统界面，
     *   结果回传到 [onPrepareResult]。
     */
    /** 从 Compose [Context] 解析宿主 [Activity]（用于 VPN 授权弹窗）。 */
    fun Context.findActivity(): Activity? {
        var current: Context = this
        while (current is ContextWrapper) {
            if (current is Activity) {
                return current
            }
            current = current.baseContext
        }
        return null
    }

    /** 协程版 [prepare]，连接流程开头调用，会弹出系统 VPN 授权界面。 */
    suspend fun prepareSuspend(activity: Activity): Boolean = suspendCoroutine { cont ->
        prepare(activity) { granted ->
            cont.resume(granted)
        }
    }

    fun prepare(activity: Activity, onResult: (Boolean) -> Unit) {
        val consentIntent = VpnService.prepare(activity)
        if (consentIntent == null) {
            onResult(true)
            return
        }
        prepareCallback = onResult
        val launcher = prepareLauncher
        if (launcher != null) {
            launcher(consentIntent)
        } else {
            Log.e(TAG, "prepareLauncher not bound; call bindPrepareLauncher from MainActivity")
            onResult(false)
            prepareCallback = null
        }
    }

    /** 与 Activity Result 配合，处理用户对 VPN 授权弹窗的选择 */
    fun onPrepareResult(resultCode: Int) {
        val granted = resultCode == Activity.RESULT_OK
        prepareCallback?.invoke(granted)
        prepareCallback = null
        if (!granted) {
            Log.w(TAG, "User denied VPN permission")
        }
    }

    /**
     * 一键：授权（如需）→ 启动 [UgreenConnectVpnService]。
     * Service 异步 establish；可用 [getState]/[getTunFd] 轮询或后续改为回调。
     */
    fun start(activity: Activity, onReady: (Boolean) -> Unit) {
        prepare(activity) { granted ->
            if (!granted) {
                markFailed("VPN permission denied")
                onReady(false)
                return@prepare
            }
            UgreenConnectVpnService.start(activity)
            onReady(true)
        }
    }

    /**
     * Host 控制面 CONNECTED 后调用：启动 VPN 前台服务并等待 TUN fd 就绪。
     * 调用前须已成功 [prepareSuspend]。
     */
    suspend fun startTunnel(context: Context): Boolean {
        if (isEstablished()) {
            return true
        }
        UgreenConnectVpnService.start(context)
        return awaitTunReady()
    }

    /** 轮询等待 [UgreenConnectVpnService] 完成 establish */
    suspend fun awaitTunReady(
        timeoutMs: Long = TUN_READY_TIMEOUT_MS,
        pollMs: Long = TUN_READY_POLL_MS
    ): Boolean {
        val attempts = (timeoutMs / pollMs).coerceAtLeast(1)
        repeat(attempts.toInt()) { attempt ->
            if (getTunFd() >= 0) {
                return true
            }
            if (getState() == State.FAILED) {
                return false
            }
            if (attempt < attempts - 1) {
                delay(pollMs)
            }
        }
        return getTunFd() >= 0
    }

    /** 关闭 TUN、停止 VPN 前台服务 */
    fun stop(context: Context) {
        UgreenConnectVpnService.stop(context)
    }

    /**
     * VPN 活跃时为 OkHttp 提供 [VpnService.protect] 的 [SocketFactory]，
     * 供云端 heartbeat / 登录等管理面请求绕过 TUN 环路。
     */
    internal fun protectingSocketFactoryOrNull(): SocketFactory? {
        if (getState() != State.CONNECTED) {
            return null
        }
        val service = UgreenConnectVpnService.activeInstance ?: return null
        return VpnProtectingSocketFactory(service)
    }

    // --- 以下由 UgreenConnectVpnService 在 establish/teardown 时回调，同步进程内状态 ---

    internal fun markConnecting() {
        stateRef.set(State.CONNECTING)
        tunFdRef.set(-1)
        lastErrorRef.set(null)
    }

    internal fun markConnected(fd: Int) {
        tunFdRef.set(fd)
        stateRef.set(State.CONNECTED)
        lastErrorRef.set(null)
    }

    internal fun markDisconnected() {
        tunFdRef.set(-1)
        stateRef.set(State.DISCONNECTED)
    }

    internal fun markFailed(message: String) {
        tunFdRef.set(-1)
        stateRef.set(State.FAILED)
        lastErrorRef.set(message)
    }
}
