package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context

interface AndroidRuntimeBackend {
    fun preheatRuntime(context: Context)

    suspend fun ensureRuntimeStarted(context: Context): BackendResult
    suspend fun preConnect(context: Context): BackendResult
    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    suspend fun syncSession(context: Context): BackendResult
    suspend fun connectControlPlane(context: Context): BackendStatus
    suspend fun status(context: Context): BackendStatus
    suspend fun startTunnel(context: Context): BackendResult
    suspend fun stopTunnel(context: Context): BackendResult
    suspend fun attachTun(context: Context, tunFd: Int): BackendResult
    suspend fun verifyDataplane(context: Context): BackendStatus
    suspend fun detachTun(context: Context): BackendResult
    suspend fun disconnectControlPlane(context: Context): BackendResult
    suspend fun stopRuntimeCore(context: Context): BackendResult
    suspend fun shutdownRuntime(context: Context): BackendResult
}
