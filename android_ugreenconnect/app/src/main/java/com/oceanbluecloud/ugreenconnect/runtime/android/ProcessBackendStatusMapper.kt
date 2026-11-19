package com.oceanbluecloud.ugreenconnect.runtime.android

import com.oceanbluecloud.ugreenconnect.network.api.HostConnectStatusData
import com.oceanbluecloud.ugreenconnect.network.api.debugSummary
import com.oceanbluecloud.ugreenconnect.network.api.isAndroidDataplaneConnected
import com.oceanbluecloud.ugreenconnect.network.api.isAndroidTunAttachReadyNow
import com.oceanbluecloud.ugreenconnect.network.api.isControlPlaneReady

internal fun HostConnectStatusData.toBackendStatus(): BackendStatus {
    val attachBlock = androidTunAttachBlockReason.orEmpty()
        .ifBlank { localNELPendingReason.orEmpty() }
        .ifBlank { errorMessage.orEmpty() }
    return BackendStatus(
        controlPlaneConnected = isControlPlaneReady(),
        tunAttachReady = isAndroidTunAttachReadyNow(),
        dataplaneReady = isAndroidDataplaneConnected(),
        backendState = state.orEmpty().ifBlank { "UNKNOWN" },
        attachMode = androidTunAttachMode.orEmpty(),
        summary = debugSummary(),
        errorCode = errorCode,
        errorMessage = attachBlock.ifBlank { null }
    )
}
