package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context
import android.util.Log
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.util.concurrent.atomic.AtomicLong

/**
 * VpnService-owned runtime controller.
 *
 * This keeps connect/disconnect/shutdown execution serialized and gives the
 * Android owner a single place to invalidate stale work. UgreenConnectVpnService
 * owns TUN lifecycle and native fd attach; this controller only sequences the
 * user-visible connect/disconnect flow.
 */
class VpnServiceRuntimeController(
    private val backend: AndroidRuntimeBackend = AndroidRuntimeBackendFactory.create(),
    private val startTunnel: suspend (Context) -> Boolean = { UgreenConnectVpn.startTunnel(it) },
    private val stopTunnel: (Context) -> Unit = { UgreenConnectVpn.stop(it) },
    private val tunEstablished: () -> Boolean = { UgreenConnectVpn.isEstablished() },
    private val currentTunFd: () -> Int = { UgreenConnectVpn.getTunFd() }
) {
    private val operationMutex = Mutex()
    private val generation = AtomicLong(0)

    suspend fun startRuntime(context: Context): BackendResult = operationMutex.withLock {
        val current = nextGeneration()
        val result = backend.ensureRuntimeStarted(context)
        if (!isCurrent(current)) {
            return@withLock BackendResult.failure(message = "Runtime start superseded")
        }
        result
    }

    suspend fun connectDataplane(context: Context): VpnServiceRuntimeSnapshot =
        operationMutex.withLock {
            val current = nextGeneration()
            val tunnelStarted = startTunnel(context)
            if (!tunnelStarted || !isCurrent(current)) {
                return@withLock failureSnapshot(
                    lifecycle = VpnServiceRuntimeLifecycle.EstablishingTun,
                    result = BackendResult.failure(
                        message = UgreenConnectVpn.getLastError().orEmpty().ifBlank {
                            "VPN tunnel start failed"
                        }
                    ),
                    tunEstablished = tunEstablished()
                )
            }

            val status = backend.verifyDataplane(context)
            if (!status.dataplaneReady || !isCurrent(current)) {
                detachAndCloseTun(context)
                return@withLock failureSnapshot(
                    lifecycle = VpnServiceRuntimeLifecycle.AttachingDataplane,
                    result = BackendResult.failure(
                        message = status.errorMessage ?: status.summary.ifBlank {
                            "native tunnel verification failed"
                        }
                    ),
                    tunEstablished = tunEstablished()
                )
            }

            status.toVpnServiceRuntimeSnapshot(tunEstablished = tunEstablished())
        }

    suspend fun disconnect(context: Context): VpnServiceRuntimeSnapshot =
        operationMutex.withLock {
            nextGeneration()
            detachAndCloseTun(context)
            val result = backend.disconnectControlPlane(context)
            if (result.success) {
                VpnServiceRuntimeSnapshot(
                    lifecycle = VpnServiceRuntimeLifecycle.Idle,
                    cleanupState = RuntimeCleanupState.Clean
                )
            } else {
                failureSnapshot(
                    lifecycle = VpnServiceRuntimeLifecycle.Disconnecting,
                    result = result,
                    tunEstablished = tunEstablished(),
                    cleanupState = RuntimeCleanupState.Failed
                )
            }
        }

    suspend fun restore(context: Context): VpnServiceRuntimeSnapshot =
        operationMutex.withLock {
            backend.status(context)
                .toVpnServiceRuntimeSnapshot(tunEstablished = tunEstablished())
        }

    suspend fun shutdown(context: Context): BackendResult = operationMutex.withLock {
        nextGeneration()
        detachAndCloseTun(context)
        backend.shutdownRuntime(context)
    }

    private suspend fun detachAndCloseTun(context: Context) {
        runCatching { backend.detachTun(context) }
            .onFailure { error -> Log.w(TAG, "detachTun failed during owner cleanup", error) }
        runCatching { stopTunnel(context) }
            .onFailure { error -> Log.w(TAG, "stopTunnel failed during owner cleanup", error) }
    }

    private fun nextGeneration(): Long = generation.incrementAndGet()

    private fun isCurrent(expected: Long): Boolean = generation.get() == expected

    private fun failureSnapshot(
        lifecycle: VpnServiceRuntimeLifecycle,
        result: BackendResult,
        tunEstablished: Boolean,
        cleanupState: RuntimeCleanupState = RuntimeCleanupState.Clean
    ): VpnServiceRuntimeSnapshot {
        return VpnServiceRuntimeSnapshot(
            lifecycle = VpnServiceRuntimeLifecycle.Failed.takeIf { result.message.isNotBlank() } ?: lifecycle,
            tunEstablished = tunEstablished,
            cleanupState = cleanupState,
            backendState = "FAILED",
            summary = result.message,
            errorCode = result.code?.toString(),
            errorMessage = result.message
        )
    }

    private companion object {
        private const val TAG = "VpnServiceRuntimeController"
    }
}
