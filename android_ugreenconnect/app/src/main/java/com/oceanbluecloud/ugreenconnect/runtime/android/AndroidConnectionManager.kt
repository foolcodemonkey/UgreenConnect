package com.oceanbluecloud.ugreenconnect.runtime.android

import android.app.Activity
import android.content.Context
import android.util.Log
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull

object AndroidConnectionManager {
    private const val TAG = "AndroidConnectionManager"
    private const val RUNTIME_READY_TIMEOUT_MS = 5_000L

    private val backend: AndroidRuntimeBackend = AndroidRuntimeBackendFactory.create()
    private val runtimeController = VpnServiceRuntimeController(backend)
    private val runtimeOwner: AndroidRuntimeOwner = VpnServiceRuntimeOwner(runtimeController)
    private val readinessScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val _state = MutableStateFlow(AndroidConnectionSnapshot())
    val state: StateFlow<AndroidConnectionSnapshot> = _state.asStateFlow()
    private val _runtimeReadyState = MutableStateFlow(RuntimeReadyState.INITIALIZING)
    val runtimeReadyState: StateFlow<RuntimeReadyState> = _runtimeReadyState.asStateFlow()
    private val _runtimeReadyMessage = MutableStateFlow("")
    val runtimeReadyMessage: StateFlow<String> = _runtimeReadyMessage.asStateFlow()

    data class Messages(
        val connectFailed: String,
        val vpnPermissionDenied: String,
        val vpnTunnelFailed: String,
        val connectSuccessDataplane: String,
        val tunFdSendFailed: String,
        val tunAttachFailed: String,
        val tokenRefreshFailed: String,
        val disconnectFailed: String,
        val disconnected: String
    )

    data class ActionResult(
        val message: String,
        val dataplaneReady: Boolean = false,
        val warning: String? = null
    )

    fun preheatRuntimeOnStartup(context: Context) {
        val appContext = context.applicationContext
        backend.preheatRuntime(appContext)
        readinessScope.launch {
            ensureRuntimeReady(appContext)
        }
    }

    suspend fun ensureRuntimeReady(context: Context): BackendResult {
        val appContext = context.applicationContext
        _runtimeReadyState.value = RuntimeReadyState.INITIALIZING
        val start = backend.ensureRuntimeStarted(appContext)
        if (!start.success) {
            val message = start.message.ifBlank { "Runtime 初始化失败" }
            _runtimeReadyMessage.value = message
            _runtimeReadyState.value = RuntimeReadyState.FAILED
            return BackendResult.failure(
                code = start.code,
                message = message,
                cause = start.cause
            )
        }
        val status = withTimeoutOrNull(RUNTIME_READY_TIMEOUT_MS) {
            AndroidHostAuth.authStatus()
        }
        if (status == null || status.backendState == "FAILED" || status.backendState == "UNAVAILABLE") {
            val message = status?.errorMessage
                ?: status?.summary
                ?: "Runtime 初始化超时"
            _runtimeReadyMessage.value = message
            _runtimeReadyState.value = RuntimeReadyState.FAILED
            return BackendResult.failure(message = message)
        }
        _runtimeReadyMessage.value = ""
        _runtimeReadyState.value = RuntimeReadyState.READY
        return BackendResult.ok(message = status.summary)
    }

    suspend fun afterLogin(context: Context): BackendResult {
        val start = backend.ensureRuntimeStarted(context)
        if (!start.success) {
            return start
        }
        backend.preConnect(context)
        return BackendResult.ok(message = "native host auth session is owned by Host")
    }

    suspend fun restore(context: Context): AndroidConnectionSnapshot {
        return updateState(runtimeOwner.restore(context).toConnectionSnapshot())
    }

    suspend fun connect(activity: Activity, messages: Messages): ActionResult {
        updatePhase(AndroidConnectionPhase.PreparingVpn)
        val prepared = runtimeOwner.prepare(activity)
        if (!prepared.success) {
            updateFailure(messages.vpnPermissionDenied)
            return ActionResult(messages.vpnPermissionDenied)
        }

        updatePhase(AndroidConnectionPhase.StartingRuntime)
        val runtimeStart = runtimeOwner.startRuntime(activity)
        if (!runtimeStart.success) {
            updateFailure(runtimeStart.message)
            return ActionResult(runtimeStart.message.ifBlank { messages.connectFailed })
        }

        backend.preConnect(activity)

        val currentStatus = backend.status(activity)
        if (currentStatus.summary.isNotBlank()) {
            Log.i(TAG, "connect current backend status: ${currentStatus.summary}")
        }

        val runtimeSnapshot = runtimeOwner.restore(activity)
        val alreadyConnected = currentStatus.dataplaneReady && runtimeSnapshot.tunEstablished
        return when {
            alreadyConnected -> {
                updateConnected(currentStatus)
                ActionResult(messages.connectSuccessDataplane, dataplaneReady = true)
            }

            currentStatus.tunAttachReady -> {
                Log.i(TAG, "backend already ready for Android TUN attach, starting tunnel")
                retryAndroidDataplane(activity, messages)
            }

            else -> connectAndAttach(activity, messages)
        }
    }

    suspend fun disconnectSession(context: Context, messages: Messages): ActionResult {
        updatePhase(AndroidConnectionPhase.Disconnecting)
        val snapshot = runtimeOwner.disconnect(context)
        return if (snapshot.errorMessage == null) {
            updateState(AndroidConnectionSnapshot())
            ActionResult(messages.disconnected)
        } else {
            val message = buildString {
                append(messages.disconnectFailed)
                val error = snapshot.errorMessage.orEmpty()
                if (error.isNotBlank()) {
                    append(": ")
                    append(error)
                }
            }
            updateFailure(message)
            ActionResult(message)
        }
    }

    suspend fun cleanupAfterLogout(context: Context): String? {
        val warnings = mutableListOf<String>()
        val disconnect = runtimeOwner.disconnect(context)
        if (disconnect.errorMessage != null) {
            warnings += "Host 断开失败: ${disconnect.errorMessage}"
        }
        updateState(AndroidConnectionSnapshot())
        return warnings.takeIf { it.isNotEmpty() }?.joinToString("；")
    }

    suspend fun shutdownRuntime(context: Context) {
        runtimeOwner.shutdown(context)
        updateState(AndroidConnectionSnapshot())
    }

    private suspend fun connectAndAttach(
        context: Context,
        messages: Messages
    ): ActionResult {
        updatePhase(AndroidConnectionPhase.ConnectingControlPlane)
        val connected = backend.connectControlPlane(context)
        return when {
            connected.dataplaneReady -> {
                updateConnected(connected)
                ActionResult(messages.connectSuccessDataplane, dataplaneReady = true)
            }

            connected.tunAttachReady -> retryAndroidDataplane(context, messages)

            else -> {
                val message = buildString {
                    append(messages.connectFailed)
                    append(" (")
                    append(connected.backendState.ifBlank { "UNKNOWN" })
                    append(")")
                    val err = connected.errorMessage
                    if (!err.isNullOrBlank()) {
                        append(": ")
                        append(err)
                    }
                }
                rollbackFailedConnect(context)
                updateFailure(message, connected)
                ActionResult(message)
            }
        }
    }

    private suspend fun retryAndroidDataplane(
        context: Context,
        messages: Messages
    ): ActionResult {
        updatePhase(AndroidConnectionPhase.StartingTunnel)
        val snapshot = runtimeOwner.connectDataplane(context)
        if (snapshot.errorMessage != null) {
            val failedAtAttach = snapshot.lifecycle == VpnServiceRuntimeLifecycle.AttachingDataplane ||
                snapshot.summary.contains("attach", ignoreCase = true)
            val message = buildString {
                append(if (failedAtAttach) messages.tunAttachFailed else messages.vpnTunnelFailed)
                val error = snapshot.errorMessage.orEmpty()
                if (error.isNotBlank()) {
                    append(": ")
                    append(error)
                }
            }
            rollbackFailedConnect(context)
            updateFailure(message)
            return ActionResult(message)
        }

        updatePhase(AndroidConnectionPhase.VerifyingDataplane)
        updateState(snapshot.toConnectionSnapshot())
        return ActionResult(messages.connectSuccessDataplane, dataplaneReady = true)
    }

    private suspend fun rollbackFailedConnect(context: Context) {
        runtimeOwner.disconnect(context)
    }

    private fun updatePhase(phase: AndroidConnectionPhase) {
        updateState(_state.value.copy(phase = phase, lastError = null))
    }

    private fun updateConnected(status: BackendStatus) {
        updateState(
            AndroidConnectionSnapshot(
                phase = if (status.dataplaneReady) {
                    AndroidConnectionPhase.ConnectedDataplane
                } else {
                    AndroidConnectionPhase.ConnectedControlOnly
                },
                dataplaneReady = status.dataplaneReady,
                backendState = status.backendState,
                backendSummary = status.summary
            )
        )
    }

    private fun updateFailure(message: String, status: BackendStatus? = null) {
        updateState(
            AndroidConnectionSnapshot(
                phase = AndroidConnectionPhase.Failed,
                dataplaneReady = false,
                backendState = status?.backendState.orEmpty(),
                backendSummary = status?.summary.orEmpty(),
                lastError = message
            )
        )
    }

    private fun updateState(snapshot: AndroidConnectionSnapshot): AndroidConnectionSnapshot {
        _state.value = snapshot
        return snapshot
    }
}

internal fun BackendStatus.toRestoreSnapshot(vpnEstablished: Boolean): AndroidConnectionSnapshot {
    val dataplaneReady = dataplaneReady && vpnEstablished
    val phase = when {
        dataplaneReady -> AndroidConnectionPhase.ConnectedDataplane
        controlPlaneConnected -> AndroidConnectionPhase.ConnectedControlOnly
        errorMessage != null -> AndroidConnectionPhase.Failed
        else -> AndroidConnectionPhase.Idle
    }
    return AndroidConnectionSnapshot(
        phase = phase,
        dataplaneReady = dataplaneReady,
        backendState = backendState,
        backendSummary = summary,
        lastError = errorMessage
    )
}
