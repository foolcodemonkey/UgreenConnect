package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context
import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.HostConnectivityProbe
import com.oceanbluecloud.ugreenconnect.network.api.HostConnectApi
import com.oceanbluecloud.ugreenconnect.network.api.HostSessionSync
import com.oceanbluecloud.ugreenconnect.network.api.HostTunApi
import com.oceanbluecloud.ugreenconnect.network.api.debugSummary
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostLog
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectMqttConfig
import com.oceanbluecloud.ugreenconnect.service.UgreenConnectVpnService
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn
import kotlinx.coroutines.delay
import java.io.File

object ProcessRuntimeBackend : AndroidRuntimeBackend {
    private const val TAG = "ProcessRuntimeBackend"
    private const val RUNTIME_READY_ATTEMPTS = 40
    private const val RUNTIME_READY_DELAY_MS = 250L

    override fun preheatRuntime(context: Context) {
        UgreenConnectVpnService.startRuntimeProcess(context)
        HostConnectivityProbe.probeOnStartup(context)
    }

    override suspend fun ensureRuntimeStarted(context: Context): BackendResult {
        return runCatching {
            UgreenConnectVpnService.startRuntimeProcess(context)
            waitForRuntimeReady()
        }.getOrElse { error ->
            Log.e(TAG, "ensureRuntimeStarted failed", error)
            UgreenConnectHostLog.dumpRecentLogs(context)
            BackendResult.failure(
                message = error.message ?: "Runtime start failed",
                cause = error
            )
        }
    }

    override suspend fun preConnect(context: Context): BackendResult {
        UgreenConnectMqttConfig.restartHostIfNeeded(context)
        return waitForRuntimeReady()
    }

    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    override suspend fun syncSession(context: Context): BackendResult {
        return when (val result = HostSessionSync.syncSessionToHost(context)) {
            is ApiResult.Success -> BackendResult.ok()
            is ApiResult.Failure -> BackendResult.failure(
                code = result.code,
                message = result.message.ifBlank { "Host login session sync failed" },
                cause = result.throwable
            )
        }
    }

    override suspend fun connectControlPlane(context: Context): BackendStatus {
        return when (val result = HostConnectApi.connect()) {
            is ApiResult.Success -> {
                Log.i(TAG, "connectControlPlane: ${result.data.debugSummary()}")
                result.data.toBackendStatus()
            }

            is ApiResult.Failure -> failureStatus(result.message, result.code)
        }
    }

    override suspend fun status(context: Context): BackendStatus {
        return when (val result = HostConnectApi.getStatus()) {
            is ApiResult.Success -> result.data.toBackendStatus()
            is ApiResult.Failure -> failureStatus(result.message, result.code)
        }
    }

    override suspend fun startTunnel(context: Context): BackendResult {
        return if (UgreenConnectVpn.startTunnel(context)) {
            BackendResult.ok()
        } else {
            BackendResult.failure(
                message = UgreenConnectVpn.getLastError().orEmpty().ifBlank {
                    "VPN tunnel start failed"
                }
            )
        }
    }

    override suspend fun stopTunnel(context: Context): BackendResult {
        UgreenConnectVpn.stop(context)
        return BackendResult.ok()
    }

    override suspend fun attachTun(context: Context, tunFd: Int): BackendResult {
        logTunAttachPaths(context)
        return if (UgreenConnectVpnService.attachRuntimeDataplane()) {
            HostConnectivityProbe.reportNow(context, reason = "after_core_bridge_attach")
            BackendResult.ok()
        } else {
            BackendResult.failure("core bridge attach failed")
        }
    }

    override suspend fun verifyDataplane(context: Context): BackendStatus = status(context)

    override suspend fun detachTun(context: Context): BackendResult {
        if (UgreenConnectVpnService.detachRuntimeDataplane()) {
            Log.i(TAG, "detachTun: core bridge detach OK")
        } else {
            Log.w(TAG, "detachTun: core bridge detach failed or bridge unavailable")
        }
        when (val result = HostTunApi.detach()) {
            is ApiResult.Success -> Log.i(TAG, "detachTun: HostTunApi.detach OK")
            is ApiResult.Failure -> Log.w(
                TAG,
                "detachTun: HostTunApi.detach failed code=${result.code} message=${result.message}"
            )
        }
        return BackendResult.ok()
    }

    override suspend fun disconnectControlPlane(context: Context): BackendResult {
        return when (val result = HostConnectApi.disconnect()) {
            is ApiResult.Success -> BackendResult.ok()
            is ApiResult.Failure -> BackendResult.failure(
                code = result.code,
                message = result.message,
                cause = result.throwable
            )
        }
    }

    override suspend fun stopRuntimeCore(context: Context): BackendResult {
        return when (val result = HostConnectApi.stopCore()) {
            is ApiResult.Success -> BackendResult.ok()
            is ApiResult.Failure -> BackendResult.failure(
                code = result.code,
                message = result.message,
                cause = result.throwable
            )
        }
    }

    override suspend fun shutdownRuntime(context: Context): BackendResult {
        val shutdown = try {
            HostConnectApi.shutdownHost()
        } catch (error: Throwable) {
            Log.w(TAG, "shutdownRuntime: shutdownHost call failed, fallback to stopService", error)
            ApiResult.Failure(message = error.message ?: "shutdown host failed", throwable = error)
        }
        UgreenConnectVpnService.stopRuntimeProcess(context)
        return when (shutdown) {
            is ApiResult.Success -> BackendResult.ok()
            is ApiResult.Failure -> BackendResult.failure(
                code = shutdown.code,
                message = shutdown.message,
                cause = shutdown.throwable
            )
        }
    }

    private fun failureStatus(message: String, code: Int?): BackendStatus {
        return BackendStatus(
            controlPlaneConnected = false,
            tunAttachReady = false,
            dataplaneReady = false,
            backendState = "FAILED",
            summary = message,
            errorCode = code?.toString(),
            errorMessage = message
        )
    }

    private suspend fun waitForRuntimeReady(): BackendResult {
        repeat(RUNTIME_READY_ATTEMPTS) { attempt ->
            when (val status = HostConnectApi.getStatus()) {
                is ApiResult.Success -> {
                    Log.i(TAG, "runtime ready after attempts=${attempt + 1}: ${status.data.debugSummary()}")
                    return BackendResult.ok()
                }

                is ApiResult.Failure -> {
                    if (attempt == 0 || attempt == RUNTIME_READY_ATTEMPTS - 1) {
                        Log.i(TAG, "runtime not ready attempt=${attempt + 1}: ${status.message}")
                    }
                }
            }
            delay(RUNTIME_READY_DELAY_MS)
        }
        return BackendResult.failure(message = "Runtime start timed out")
    }

    private suspend fun logTunAttachPaths(context: Context) {
        val runtimeDir = File(context.filesDir, "ugreenconnect/runtime")
        val hostTunFdSocket = File(runtimeDir, "tun-fd.sock")
        val coreTunSocket = File(runtimeDir, "core-tun.sock")
        val hostStatusSummary = status(context).summary.ifBlank { "status-fetch-failed" }
        Log.i(
            TAG,
            "attachTun: model=core-bridge-only hostStatus=$hostStatusSummary " +
                "coreTunSocket=${coreTunSocket.absolutePath} exists=${coreTunSocket.exists()} " +
                "hostTunFdSocket=${hostTunFdSocket.absolutePath} exists=${hostTunFdSocket.exists()} " +
                "coreBridgeAttachInvoked=true hostTunApiAttachFallback=false"
        )
    }
}
