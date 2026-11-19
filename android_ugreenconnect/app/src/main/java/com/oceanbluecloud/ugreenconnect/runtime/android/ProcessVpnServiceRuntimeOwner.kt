package com.oceanbluecloud.ugreenconnect.runtime.android

import android.app.Activity
import android.content.Context
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn

class VpnServiceRuntimeOwner(
    private val controller: VpnServiceRuntimeController = VpnServiceRuntimeController()
) : AndroidRuntimeOwner {

    override suspend fun prepare(activity: Activity): BackendResult {
        return if (UgreenConnectVpn.prepareSuspend(activity)) {
            BackendResult.ok()
        } else {
            BackendResult.failure(message = "VPN permission denied")
        }
    }

    override suspend fun startRuntime(context: Context): BackendResult {
        return controller.startRuntime(context)
    }

    override suspend fun connectDataplane(context: Context): VpnServiceRuntimeSnapshot {
        return controller.connectDataplane(context)
    }

    override suspend fun disconnect(context: Context): VpnServiceRuntimeSnapshot {
        return controller.disconnect(context)
    }

    override suspend fun restore(context: Context): VpnServiceRuntimeSnapshot {
        return controller.restore(context)
    }

    override suspend fun shutdown(context: Context): BackendResult {
        return controller.shutdown(context)
    }
}

internal fun BackendStatus.toVpnServiceRuntimeSnapshot(
    tunEstablished: Boolean
): VpnServiceRuntimeSnapshot {
    val dataplaneReady = dataplaneReady && tunEstablished
    val lifecycle = when {
        dataplaneReady -> VpnServiceRuntimeLifecycle.ConnectedDataplane
        controlPlaneConnected -> VpnServiceRuntimeLifecycle.ConnectedControlOnly
        errorMessage != null -> VpnServiceRuntimeLifecycle.Failed
        else -> VpnServiceRuntimeLifecycle.Idle
    }
    return VpnServiceRuntimeSnapshot(
        lifecycle = lifecycle,
        controlPlaneReady = controlPlaneConnected,
        tunEstablished = tunEstablished,
        tunAttachReady = tunAttachReady,
        dataplaneReady = dataplaneReady,
        backendState = backendState,
        summary = summary,
        errorCode = errorCode,
        errorMessage = errorMessage
    )
}

internal fun VpnServiceRuntimeSnapshot.toConnectionSnapshot(): AndroidConnectionSnapshot {
    val phase = when (lifecycle) {
        VpnServiceRuntimeLifecycle.ConnectedDataplane -> AndroidConnectionPhase.ConnectedDataplane
        VpnServiceRuntimeLifecycle.ConnectedControlOnly -> AndroidConnectionPhase.ConnectedControlOnly
        VpnServiceRuntimeLifecycle.Failed -> AndroidConnectionPhase.Failed
        VpnServiceRuntimeLifecycle.Disconnecting -> AndroidConnectionPhase.Disconnecting
        VpnServiceRuntimeLifecycle.StartingRuntime -> AndroidConnectionPhase.StartingRuntime
        VpnServiceRuntimeLifecycle.EstablishingTun -> AndroidConnectionPhase.StartingTunnel
        VpnServiceRuntimeLifecycle.AttachingDataplane -> AndroidConnectionPhase.AttachingTun
        VpnServiceRuntimeLifecycle.Preparing -> AndroidConnectionPhase.PreparingVpn
        VpnServiceRuntimeLifecycle.Revoked,
        VpnServiceRuntimeLifecycle.Idle -> AndroidConnectionPhase.Idle
    }
    return AndroidConnectionSnapshot(
        phase = phase,
        dataplaneReady = dataplaneReady,
        backendState = backendState,
        backendSummary = summary,
        lastError = errorMessage
    )
}
