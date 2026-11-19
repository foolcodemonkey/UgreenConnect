package com.oceanbluecloud.ugreenconnect.runtime.android

data class BackendResult(
    val success: Boolean,
    val code: Int? = null,
    val message: String = "",
    val data: String = "",
    val cause: Throwable? = null
) {
    companion object {
        fun ok(message: String = "") = BackendResult(success = true, message = message)

        fun failure(
            message: String,
            code: Int? = null,
            cause: Throwable? = null
        ) = BackendResult(
            success = false,
            code = code,
            message = message,
            cause = cause
        )
    }
}

data class BackendStatus(
    val controlPlaneConnected: Boolean,
    val tunAttachReady: Boolean,
    val dataplaneReady: Boolean,
    val backendState: String,
    val loginState: Boolean = false,
    val attachMode: String = "",
    val summary: String = "",
    val errorCode: String? = null,
    val errorMessage: String? = null
)

enum class AndroidConnectionPhase {
    Idle,
    StartingRuntime,
    SyncingSession,
    ConnectingControlPlane,
    WaitingTunAttachReady,
    PreparingVpn,
    StartingTunnel,
    AttachingTun,
    VerifyingDataplane,
    ConnectedControlOnly,
    ConnectedDataplane,
    Disconnecting,
    Failed
}

enum class RuntimeReadyState {
    INITIALIZING,
    READY,
    FAILED
}

data class AndroidConnectionSnapshot(
    val phase: AndroidConnectionPhase = AndroidConnectionPhase.Idle,
    val dataplaneReady: Boolean = false,
    val backendState: String = "",
    val backendSummary: String = "",
    val lastError: String? = null
)
