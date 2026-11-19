package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context
import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.api.HostSessionSync
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectHostBootstrap
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectRuntimeInstaller
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * AndroidRuntimeBackend adapter for the future VpnService-owned native runtime.
 *
 * Android now selects this backend directly. ProcessRuntimeBackend remains only
 * as legacy source, not as a runtime fallback.
 */
class NativeAndroidRuntimeBackend internal constructor(
    private val nativeRuntime: NativeRuntimeBackend = JniNativeRuntimeBackend()
) : AndroidRuntimeBackend {
    override fun preheatRuntime(context: Context) = Unit

    override suspend fun ensureRuntimeStarted(context: Context): BackendResult {
        return runCatching {
            val baseDir = UgreenConnectRuntimeInstaller.ensureInstalled(context)
            nativeRuntime.startRuntime(UgreenConnectHostBootstrap.buildNativeJson(baseDir))
        }.getOrElse { error ->
            BackendResult.failure(
                message = error.message ?: "native runtime bootstrap failed",
                code = NativeAndroidRuntimeError.BootstrapFailed.code,
                cause = error
            )
        }
    }

    override suspend fun preConnect(context: Context): BackendResult = BackendResult.ok()

    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    override suspend fun syncSession(context: Context): BackendResult {
        return runCatching {
            val payload = HostSessionSync.writeAuthSessionFile(context)
            nativeRuntime.syncSession(JSON.toJSONString(payload))
        }.getOrElse { error ->
            BackendResult.failure(
                message = error.message ?: "native runtime session sync failed",
                code = NativeAndroidRuntimeError.SessionSyncFailed.code,
                cause = error
            )
        }
    }

    override suspend fun connectControlPlane(context: Context): BackendStatus = withContext(Dispatchers.IO) {
        nativeRuntime.connectControlPlane()
    }

    override suspend fun status(context: Context): BackendStatus = nativeRuntime.status()

    override suspend fun startTunnel(context: Context): BackendResult = BackendResult.ok()

    override suspend fun stopTunnel(context: Context): BackendResult = BackendResult.ok()

    override suspend fun attachTun(context: Context, tunFd: Int): BackendResult {
        return BackendResult.failure(
            message = "native tunnel attach is owned by UgreenConnectVpnService",
            code = NativeAndroidRuntimeError.TunAttachFailed.code
        )
    }

    override suspend fun verifyDataplane(context: Context): BackendStatus = nativeRuntime.status()

    override suspend fun detachTun(context: Context): BackendResult = withContext(Dispatchers.IO) {
        runCatching {
            nativeRuntime.stopTunnel()
        }.getOrElse { error ->
            BackendResult.failure(
                message = error.message ?: "native tunnel detach failed",
                code = NativeAndroidRuntimeError.TunDetachFailed.code,
                cause = error
            )
        }
    }

    override suspend fun disconnectControlPlane(context: Context): BackendResult = nativeRuntime.disconnect()

    override suspend fun stopRuntimeCore(context: Context): BackendResult = nativeRuntime.stopRuntime()

    override suspend fun shutdownRuntime(context: Context): BackendResult = nativeRuntime.stopRuntime()

}

internal enum class NativeAndroidRuntimeError(val code: Int) {
    BootstrapFailed(9102),
    DataplaneSpecMissing(9103),
    InvalidTunFd(9104),
    SessionSyncFailed(9105),
    TunAttachFailed(9106),
    TunDetachFailed(9107)
}
