package com.oceanbluecloud.ugreenconnect.network

import android.content.Context
import android.util.Log
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostLog
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostProcess
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectRuntimeDiagnostics
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

object HostConnectivityProbe {

    private const val TAG = "HostConnectivityProbe"
    private const val MAX_HEALTH_ATTEMPTS = 20
    private const val HEALTH_RETRY_DELAY_MS = 500L
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val additionalCheckPaths = listOf(
        "/runtime/status",
        "/api/host/dataplane",
        "/api/host/message/status"
    )

    fun probeOnStartup(context: Context, initialDelayMs: Long = 6000L) {
        scope.launch {
            if (initialDelayMs > 0) {
                delay(initialDelayMs)
            }
            val localBaseUrl = ApiConfig.getLocalBaseUrl()
            val mode = ApiConfig.getRequestMode().storageValue
            Log.i(TAG, "Host probe start. localBaseUrl=$localBaseUrl, mode=$mode")

            if (!UgreenConnectHostProcess.isRunning()) {
                Log.e(TAG, "HOST_PROCESS_DEAD: mihomo-host is not running")
                UgreenConnectRuntimeDiagnostics.report(context, reason = "host_process_dead")
                return@launch
            }

            val healthOk = waitForHealthEndpoint()
            if (!healthOk) {
                Log.e(TAG, "HOST_UNREACHABLE: /health not ready after retries")
                UgreenConnectRuntimeDiagnostics.report(context, reason = "host_health_timeout")
                return@launch
            }
            Log.i(TAG, "Host health endpoint reachable.")
            UgreenConnectRuntimeDiagnostics.report(context, reason = "after_health_ok")

            when (val status = ApiManager.get("/api/host/status")) {
                is ApiResult.Success -> {
                    Log.i(TAG, "HOST_CONNECTED: /api/host/status success, code=${status.code}")
                    verifyAdditionalHostApis()
                    delay(3000)
                    UgreenConnectRuntimeDiagnostics.report(context, reason = "post_connect_checks")
                }

                is ApiResult.Failure -> {
                    if (status.code == 401 || status.code == 403) {
                        Log.e(
                            TAG,
                            "HOST_AUTH_FAILED: invalid host-api-secret, code=${status.code}, message=${status.message}"
                        )
                    } else {
                        Log.e(
                            TAG,
                            "HOST_UNREACHABLE: /api/host/status failed, code=${status.code}, message=${status.message}"
                        )
                    }
                    UgreenConnectRuntimeDiagnostics.report(context, reason = "host_status_failed")
                }
            }
        }
    }

    fun reportNow(context: Context, reason: String = "manual") {
        scope.launch {
            UgreenConnectRuntimeDiagnostics.report(context, reason = reason)
        }
    }

    internal fun isHostReachable(
        health: ApiResult<String>,
        hostStatus: ApiResult<String>? = null
    ): Boolean {
        return when (health) {
            is ApiResult.Success -> true
            is ApiResult.Failure -> health.code == 404 && hostStatus is ApiResult.Success
        }
    }

    private suspend fun waitForHealthEndpoint(): Boolean {
        repeat(MAX_HEALTH_ATTEMPTS) { attempt ->
            when (val health = ApiManager.get("/health")) {
                is ApiResult.Success -> return true
                is ApiResult.Failure -> {
                    if (health.code == 404) {
                        when (val hostStatus = ApiManager.get("/host/status")) {
                            is ApiResult.Success -> {
                                if (isHostReachable(health, hostStatus)) {
                                    Log.i(
                                        TAG,
                                        "Host reachable via /host/status fallback on attempt=${attempt + 1}"
                                    )
                                    return true
                                }
                            }

                            is ApiResult.Failure -> Unit
                        }
                    }
                }
            }
            delay(HEALTH_RETRY_DELAY_MS)
        }
        return false
    }

    private suspend fun verifyAdditionalHostApis() {
        additionalCheckPaths.forEach { path ->
            when (val result = ApiManager.get(path)) {
                is ApiResult.Success -> {
                    Log.i(TAG, "HOST_API_CHECK_PASS: path=$path, code=${result.code}")
                }

                is ApiResult.Failure -> {
                    Log.e(
                        TAG,
                        "HOST_API_CHECK_FAIL: path=$path, code=${result.code}, message=${result.message}"
                    )
                }
            }
        }
    }
}
