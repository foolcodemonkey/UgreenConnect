package com.oceanbluecloud.ugreenconnect.runtime.android

import android.app.Activity
import android.content.Context

/**
 * Android runtime lifecycle owner contract.
 *
 * This is the VpnService-facing ownership layer, not the JNI surface. A future
 * UgreenConnectVpnService implementation should own TUN fd lifecycle, runtime
 * scope, rollback, and cleanup here, while delegating process/native details to
 * an AndroidRuntimeBackend.
 */
interface AndroidRuntimeOwner {
    suspend fun prepare(activity: Activity): BackendResult
    suspend fun startRuntime(context: Context): BackendResult
    suspend fun connectDataplane(context: Context): VpnServiceRuntimeSnapshot
    suspend fun disconnect(context: Context): VpnServiceRuntimeSnapshot
    suspend fun restore(context: Context): VpnServiceRuntimeSnapshot
    suspend fun shutdown(context: Context): BackendResult
}

data class VpnServiceRuntimeSnapshot(
    val lifecycle: VpnServiceRuntimeLifecycle = VpnServiceRuntimeLifecycle.Idle,
    val controlPlaneReady: Boolean = false,
    val tunEstablished: Boolean = false,
    val tunAttachReady: Boolean = false,
    val dataplaneReady: Boolean = false,
    val cleanupState: RuntimeCleanupState = RuntimeCleanupState.Clean,
    val backendState: String = "",
    val summary: String = "",
    val errorCode: String? = null,
    val errorMessage: String? = null
)

enum class VpnServiceRuntimeLifecycle {
    Idle,
    Preparing,
    StartingRuntime,
    EstablishingTun,
    AttachingDataplane,
    ConnectedControlOnly,
    ConnectedDataplane,
    Disconnecting,
    Revoked,
    Failed
}

enum class RuntimeCleanupState {
    Clean,
    DetachingTun,
    StoppingRuntime,
    Failed
}
