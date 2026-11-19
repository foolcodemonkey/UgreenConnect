package com.oceanbluecloud.ugreenconnect.network.api

import com.alibaba.fastjson.JSON

data class HostConnectStatusData(
    val state: String? = null,
    val errorCode: String? = null,
    val errorMessage: String? = null,
    val updatedAt: String? = null,
    val connecting: Boolean = false,
    val androidTunAttachReady: Boolean = false,
    val routeTableReady: Boolean = false,
    val localNELReady: Boolean = false,
    val localNELUpdatedAt: String? = null,
    val localNELPendingReason: String? = null,
    val routeFinalizeWaitingOn: String? = null,
    val androidTunAttachMode: String? = null,
    val androidTunAttachBlockReason: String? = null,
    /** Serial number of the active acceleration edge node, e.g. "0080ab0e7608e4c2cc1a759ed0569fa7". */
    val accSN: String? = null,
    /** Human-readable label of the acceleration group, e.g. "US", "HK". */
    val accGroupLabel: String? = null,
)

/**
 * Host connect/status APIs return {"status":"ok|error","message":"...","data":{...}}.
 * FastJSON cannot instantiate Kotlin generic [HostResponse]; parse manually.
 */
fun parseHostConnectStatusData(body: String): HostConnectStatusData? {
    val root = runCatching { JSON.parseObject(body) }.getOrNull() ?: return null
    if (!root.getString("status").equals("ok", ignoreCase = true)) {
        return null
    }
    val data = root.getJSONObject("data") ?: return null
    return HostConnectStatusData(
        state = data.getString("state"),
        errorCode = data.getString("errorCode"),
        errorMessage = data.getString("errorMessage"),
        updatedAt = data.getString("updatedAt"),
        connecting = data.getBooleanValue("connecting"),
        androidTunAttachReady = data.getBooleanValue("androidTunAttachReady"),
        routeTableReady = data.getBooleanValue("routeTableReady"),
        localNELReady = data.getBooleanValue("localNELReady"),
        localNELUpdatedAt = data.getString("localNELUpdatedAt"),
        localNELPendingReason = data.getString("localNELPendingReason"),
        routeFinalizeWaitingOn = data.getString("routeFinalizeWaitingOn"),
        androidTunAttachMode = data.getString("androidTunAttachMode"),
        androidTunAttachBlockReason = data.getString("androidTunAttachBlockReason"),
        accSN = data.getString("accSN"),
        accGroupLabel = data.getString("accGroupLabel"),
    )
}

fun HostConnectStatusData.isControlPlaneReady(): Boolean {
    val stateValue = state.orEmpty()
    return stateValue.equals("CONNECTED", ignoreCase = true) ||
        stateValue.equals("CONNECTED_CONTROL", ignoreCase = true)
}

fun HostConnectStatusData.isAndroidTunAttachReadyNow(): Boolean = androidTunAttachReady

fun HostConnectStatusData.isAndroidDataplaneConnected(): Boolean {
    // androidTunAttachMode == "attached" is the single authority for "data is flowing":
    // - old process path: set when state==CONNECTED and hasTunFD
    // - native runtime path: set when Core's bridge is physically attached even if Host
    //   control-plane is still in an intermediate state (e.g. FETCHING_LINKS)
    // state==CONNECTED alone is no longer sufficient because in the native path the bridge
    // can be attached before Host finishes connecting.
    return androidTunAttachMode.orEmpty().equals("attached", ignoreCase = true)
}

fun HostConnectStatusData.connectionPhase(): String {
    return when {
        isAndroidDataplaneConnected() -> "DATAPLANE_CONNECTED"
        isAndroidTunAttachReadyNow() -> "DATAPLANE_ATTACH_READY"
        isControlPlaneReady() -> "CONTROL_READY"
        connecting -> "CONNECTING"
        state.orEmpty().isBlank() -> "UNKNOWN"
        else -> state.orEmpty().uppercase()
    }
}

fun HostConnectStatusData.debugSummary(): String {
    return buildString {
        append("state=")
        append(state.orEmpty().ifBlank { "UNKNOWN" })
        append(", code=")
        append(errorCode.orEmpty().ifBlank { "-" })
        append(", connecting=")
        append(connecting)
        append(", ready=")
        append(androidTunAttachReady)
        append(", routeReady=")
        append(routeTableReady)
        append(", localNELReady=")
        append(localNELReady)
        append(", mode=")
        append(androidTunAttachMode.orEmpty().ifBlank { "-" })
        val block = androidTunAttachBlockReason.orEmpty()
            .ifBlank { localNELPendingReason.orEmpty() }
            .ifBlank { errorMessage.orEmpty() }
        if (block.isNotBlank()) {
            append(", block=")
            append(block)
        }
    }
}

fun parseHostConnectErrorMessage(body: String): String {
    val root = runCatching { JSON.parseObject(body) }.getOrNull()
        ?: return "Host response parse failed"
    val data = root.getJSONObject("data")
    return root.getString("message")
        ?: data?.getString("errorMessage")
        ?: data?.getString("state")?.let { "state=$it" }
        ?: "Host API status=${root.getString("status")}"
}
