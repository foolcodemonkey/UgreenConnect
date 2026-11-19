package com.oceanbluecloud.ugreenconnect.network.api

import android.os.SystemClock
import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import kotlinx.coroutines.delay

object HostConnectApi {
    private const val TAG = "HostConnectApi"

    private const val CONNECT_PATH = "/api/host/connect"
    private const val DISCONNECT_PATH = "/api/host/disconnect"
    private const val STATUS_PATH = "/api/host/status"
    private const val STOP_CORE_PATH = "/host/stop"
    private const val SHUTDOWN_HOST_PATH = "/host/shutdown"
    private const val POLL_INTERVAL_MS = 500L
    private const val POLL_TIMEOUT_MS = 120_000L
    private const val DISCONNECT_WAIT_MS = 30_000L
    private const val CONNECT_START_GRACE_MS = 5_000L

    private val TERMINAL_SUCCESS_STATES = setOf(
        "CONNECTED",
        "CONNECTED_CONTROL"
    )

    /** Mid-connect states: must disconnect before a new connect attempt. */
    private val STALE_CONNECT_STATES = setOf(
        "APPLYING_CORE_CONFIG",
        "BUILDING_CORE_YAML",
        "NC_LINK_CONNECTING",
        "NC_LINK_ACTIVE",
        "RESOLVING_NEL",
        "FETCHING_LINKS",
        "REGISTERING_DEVICE",
        "DISCONNECTING",
        "STOPPING_CORE",
        "STOPPING_LINK_MANAGER",
        "STOPPING_DATA_PLANE",
        "RESETTING_RUNTIME"
    )

    private val TERMINAL_FAILURE_STATES = setOf(
        "DEGRADED",
        "NC_LINK_FAILED"
    )

    private val IDLE_STATES = setOf(
        "DISCONNECTED",
        "IDLE",
        ""
    )

    enum class AndroidDataplaneDecision {
        CONNECTED,
        WAITING,
        FAILED
    }

    enum class ConnectPollDecision {
        RETURN_ATTACH_READY,
        RETURN_CONNECTED,
        RETURN_FAILURE,
        KEEP_WAITING
    }

    fun classifyAndroidDataplaneStatus(status: HostConnectStatusData): AndroidDataplaneDecision {
        val state = status.state.orEmpty().uppercase()
        return when {
            status.isAndroidDataplaneConnected() -> AndroidDataplaneDecision.CONNECTED
            state in IDLE_STATES || state in TERMINAL_FAILURE_STATES -> AndroidDataplaneDecision.FAILED
            else -> AndroidDataplaneDecision.WAITING
        }
    }

    fun classifyConnectPollStatus(
        status: HostConnectStatusData,
        sawConnectProgress: Boolean,
        elapsedMs: Long
    ): ConnectPollDecision {
        val state = status.state.orEmpty().uppercase()
        return when {
            status.isAndroidDataplaneConnected() -> ConnectPollDecision.RETURN_CONNECTED
            status.isAndroidTunAttachReadyNow() -> ConnectPollDecision.RETURN_ATTACH_READY
            state in TERMINAL_FAILURE_STATES -> ConnectPollDecision.RETURN_FAILURE
            shouldFailPendingStatus(status) -> ConnectPollDecision.RETURN_FAILURE
            state in IDLE_STATES && (sawConnectProgress || elapsedMs >= CONNECT_START_GRACE_MS) ->
                ConnectPollDecision.RETURN_FAILURE
            else -> ConnectPollDecision.KEEP_WAITING
        }
    }

    private fun shouldFailPendingStatus(status: HostConnectStatusData): Boolean {
        val code = status.errorCode.orEmpty().uppercase()
        return (code == "ROUTE_TABLE_PENDING" || code == "LOCAL_NEL_PENDING") &&
            !status.connecting
    }

    private fun localOkUnit(): ApiResult.Success<Unit> =
        ApiResult.Success(data = Unit, code = 0, headers = emptyMap())

    /**
     * Ensures host is idle before a new connect (fixes reconnect after app kill / stuck DISCONNECTING).
     */
    suspend fun ensureDisconnected(): ApiResult<Unit> {
        when (val status = getStatus()) {
            is ApiResult.Success -> {
                val state = status.data.state.orEmpty().uppercase()
                if (state in IDLE_STATES) {
                    return localOkUnit()
                }
                if (state in TERMINAL_SUCCESS_STATES || state in STALE_CONNECT_STATES) {
                    // CONNECTED or stuck mid-connect (e.g. APPLYING_CORE_CONFIG) → force reset.
                } else if (state in TERMINAL_FAILURE_STATES) {
                    return localOkUnit()
                }
            }
            is ApiResult.Failure -> return localOkUnit()
        }
        when (val disc = disconnect()) {
            is ApiResult.Failure ->
                if (disc.throwable == null) {
                    return ApiResult.Failure(message = disc.message)
                }
            is ApiResult.Success -> Unit
        }
        val deadline = SystemClock.elapsedRealtime() + DISCONNECT_WAIT_MS
        while (SystemClock.elapsedRealtime() < deadline) {
            when (val status = getStatus()) {
                is ApiResult.Success -> {
                    val state = status.data.state.orEmpty().uppercase()
                    if (state in IDLE_STATES) {
                        return localOkUnit()
                    }
                }
                is ApiResult.Failure -> return localOkUnit()
            }
            delay(POLL_INTERVAL_MS)
        }
        return ApiResult.Failure(message = "Host 断开超时，请重启 App 后再试")
    }

    /**
     * Kicks async connect on host, then polls [STATUS_PATH] until a terminal state.
     * Avoids OkHttp read timeout while host runs register/ctrl/NC handshake.
     */
    suspend fun connect(): ApiResult<HostConnectStatusData> {
        when (val prep = ensureDisconnected()) {
            is ApiResult.Failure -> {
                // Host stuck in DISCONNECTING: still kick connect so user is not blocked forever.
                if (!prep.message.contains("断开超时")) {
                    return ApiResult.Failure(message = prep.message)
                }
            }
            is ApiResult.Success -> Unit
        }
        when (val kick = mapHostResponse(ApiManager.postLocal(CONNECT_PATH))) {
            is ApiResult.Failure -> {
                if (kick.throwable == null) {
                    return kick
                }
            }
            is ApiResult.Success -> Unit
        }
        return pollConnectStatus()
    }

    suspend fun disconnect(): ApiResult<HostConnectStatusData> {
        return mapHostResponse(ApiManager.postLocal(DISCONNECT_PATH))
    }

    suspend fun stopCore(): ApiResult<Unit> {
        return when (val result = ApiManager.postLocal(STOP_CORE_PATH)) {
            is ApiResult.Success -> ApiResult.Success(
                data = Unit,
                code = result.code,
                headers = result.headers
            )
            is ApiResult.Failure -> {
                val detail = result.errorBody
                    ?.takeIf { it.isNotBlank() }
                    ?.let { parseHostConnectErrorMessage(it) }
                ApiResult.Failure(
                    code = result.code,
                    message = detail?.takeIf { it.isNotBlank() } ?: result.message,
                    errorBody = result.errorBody,
                    headers = result.headers,
                    throwable = result.throwable
                )
            }
        }
    }

    /**
     * 请求 Host 优雅退出（停 core + 关闭 host runtime）。
     * 失败/超时由调用方决定后续是否走 stopService 兜底。
     */
    suspend fun shutdownHost(): ApiResult<Unit> {
        return when (val result = ApiManager.postLocal(SHUTDOWN_HOST_PATH)) {
            is ApiResult.Success -> ApiResult.Success(
                data = Unit,
                code = result.code,
                headers = result.headers
            )
            is ApiResult.Failure -> {
                val detail = result.errorBody
                    ?.takeIf { it.isNotBlank() }
                    ?.let { parseHostConnectErrorMessage(it) }
                ApiResult.Failure(
                    code = result.code,
                    message = detail?.takeIf { it.isNotBlank() } ?: result.message,
                    errorBody = result.errorBody,
                    headers = result.headers,
                    throwable = result.throwable
                )
            }
        }
    }

    suspend fun getStatus(): ApiResult<HostConnectStatusData> {
        return mapHostResponse(ApiManager.getLocal(STATUS_PATH))
    }

    private suspend fun pollConnectStatus(): ApiResult<HostConnectStatusData> {
        val pollStartedAt = SystemClock.elapsedRealtime()
        val deadline = SystemClock.elapsedRealtime() + POLL_TIMEOUT_MS
        var lastStatus: HostConnectStatusData? = null
        var lastSummary = ""
        var sawConnectProgress = false
        while (SystemClock.elapsedRealtime() < deadline) {
            when (val status = getStatus()) {
                is ApiResult.Success -> {
                    lastStatus = status.data
                    val state = status.data.state.orEmpty().uppercase()
                    val summary = status.data.debugSummary()
                    if (summary != lastSummary) {
                        Log.i(TAG, "connect poll: $summary")
                        lastSummary = summary
                    }
                    if (state !in IDLE_STATES) {
                        sawConnectProgress = true
                    }
                    if (status.data.isAndroidTunAttachReadyNow()) {
                        Log.i(TAG, "connect ready for Android TUN attach: $summary")
                        return status
                    }
                    if (status.data.isAndroidDataplaneConnected()) {
                        Log.i(TAG, "connect already has Android dataplane: $summary")
                        return status
                    }
                    if (state in TERMINAL_FAILURE_STATES) {
                        return ApiResult.Failure(
                            code = status.code,
                            message = status.data.errorMessage?.takeIf { it.isNotBlank() }
                                ?: "Host 连接失败 ($state)",
                            errorBody = status.data.errorCode
                        )
                    }
                    if (state in IDLE_STATES) {
                        if (!sawConnectProgress &&
                            SystemClock.elapsedRealtime() - pollStartedAt < CONNECT_START_GRACE_MS
                        ) {
                            delay(POLL_INTERVAL_MS)
                            continue
                        }
                        return ApiResult.Failure(
                            message = "Host 连接已中断 (state=$state)"
                        )
                    }
                }
                is ApiResult.Failure -> Unit
            }
            delay(POLL_INTERVAL_MS)
        }
        val state = lastStatus?.debugSummary().orEmpty().ifBlank { "TIMEOUT" }
        return ApiResult.Failure(
            message = "Host 连接超时 (lastState=$state)"
        )
    }

    private fun mapHostResponse(result: ApiResult<String>): ApiResult<HostConnectStatusData> {
        return when (result) {
            is ApiResult.Success -> {
                val data = parseHostConnectStatusData(result.data)
                if (data != null) {
                    ApiResult.Success(
                        data = data,
                        code = result.code,
                        headers = result.headers
                    )
                } else {
                    ApiResult.Failure(
                        code = result.code,
                        message = parseHostConnectErrorMessage(result.data),
                        errorBody = result.data,
                        headers = result.headers
                    )
                }
            }

            is ApiResult.Failure -> {
                val body = result.errorBody.orEmpty()
                val data = body.takeIf { it.isNotBlank() }?.let { parseHostConnectStatusData(it) }
                if (data != null) {
                    ApiResult.Success(
                        data = data,
                        code = result.code ?: 200,
                        headers = result.headers
                    )
                } else {
                    val detail = body.takeIf { it.isNotBlank() }?.let { parseHostConnectErrorMessage(it) }
                    ApiResult.Failure(
                        code = result.code,
                        message = detail?.takeIf { it.isNotBlank() } ?: result.message,
                        errorBody = result.errorBody,
                        headers = result.headers,
                        throwable = result.throwable
                    )
                }
            }
        }
    }
}
