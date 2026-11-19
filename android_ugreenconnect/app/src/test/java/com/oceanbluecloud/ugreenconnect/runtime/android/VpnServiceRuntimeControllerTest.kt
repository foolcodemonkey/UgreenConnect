package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context
import android.content.ContextWrapper
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Test

class VpnServiceRuntimeControllerTest {

    @Test
    fun disconnect_runsDetachBeforeTunnelCloseAndControlDisconnect() = runBlocking {
        val backend = RecordingBackend()
        val tunnelCalls = mutableListOf<String>()
        val controller = VpnServiceRuntimeController(
            backend = backend,
            stopTunnel = { tunnelCalls += "stopTunnel" },
            tunEstablished = { true }
        )

        val snapshot = controller.disconnect(context = nullContext)

        assertEquals(VpnServiceRuntimeLifecycle.Idle, snapshot.lifecycle)
        assertEquals(
            listOf("detachTun", "disconnectControlPlane"),
            backend.calls
        )
        assertEquals(
            listOf("stopTunnel"),
            tunnelCalls
        )
    }

    @Test
    fun connectDataplane_verifyFailureClosesTunBeforeReturningFailure() = runBlocking {
        val backend = RecordingBackend(
            status = BackendStatus(
                controlPlaneConnected = true,
                tunAttachReady = true,
                dataplaneReady = false,
                backendState = "CONNECTED",
                summary = "verify failed"
            )
        )
        val tunnelCalls = mutableListOf<String>()
        val controller = VpnServiceRuntimeController(
            backend = backend,
            startTunnel = {
                tunnelCalls += "startTunnel"
                true
            },
            stopTunnel = { tunnelCalls += "stopTunnel" },
            tunEstablished = { true },
            currentTunFd = { 42 }
        )

        val snapshot = controller.connectDataplane(context = nullContext)

        assertEquals(VpnServiceRuntimeLifecycle.Failed, snapshot.lifecycle)
        assertEquals("verify failed", snapshot.errorMessage)
        assertEquals(null, backend.lastAttachTunFd)
        assertEquals(
            listOf("verifyDataplane", "detachTun"),
            backend.calls
        )
        assertEquals(
            listOf("startTunnel", "stopTunnel"),
            tunnelCalls
        )
    }

    @Test
    fun connectDataplane_doesNotDelegateTunnelAttachToBackend() = runBlocking {
        val backend = RecordingBackend()
        val tunnelCalls = mutableListOf<String>()
        val controller = VpnServiceRuntimeController(
            backend = backend,
            startTunnel = {
                tunnelCalls += "startTunnel"
                true
            },
            stopTunnel = { tunnelCalls += "stopTunnel" },
            tunEstablished = { true },
            currentTunFd = { 42 }
        )

        val snapshot = controller.connectDataplane(context = nullContext)

        assertEquals(VpnServiceRuntimeLifecycle.ConnectedDataplane, snapshot.lifecycle)
        assertEquals(
            listOf("verifyDataplane"),
            backend.calls
        )
        assertEquals(
            listOf("startTunnel"),
            tunnelCalls
        )
    }

    @Test
    fun restoreRequiresTunForDataplaneReady() = runBlocking {
        val backend = RecordingBackend(
            status = BackendStatus(
                controlPlaneConnected = true,
                tunAttachReady = true,
                dataplaneReady = true,
                backendState = "CONNECTED"
            )
        )
        val controller = VpnServiceRuntimeController(backend, tunEstablished = { false })

        val snapshot = controller.restore(context = nullContext)

        assertEquals(VpnServiceRuntimeLifecycle.ConnectedControlOnly, snapshot.lifecycle)
        assertFalse(snapshot.dataplaneReady)
    }

    private class RecordingBackend(
        private val attachResult: BackendResult = BackendResult.ok(),
        private val status: BackendStatus = BackendStatus(
            controlPlaneConnected = true,
            tunAttachReady = true,
            dataplaneReady = true,
            backendState = "CONNECTED"
        )
    ) : AndroidRuntimeBackend {
        val calls = mutableListOf<String>()
        var lastAttachTunFd: Int? = null

        override fun preheatRuntime(context: Context) {
            calls += "preheatRuntime"
        }

        override suspend fun ensureRuntimeStarted(context: Context): BackendResult {
            calls += "ensureRuntimeStarted"
            return BackendResult.ok()
        }

        override suspend fun preConnect(context: Context): BackendResult {
            calls += "preConnect"
            return BackendResult.ok()
        }

        @Deprecated("Test implementation for deprecated syncSession.")
        override suspend fun syncSession(context: Context): BackendResult {
            calls += "syncSession"
            return BackendResult.ok()
        }

        override suspend fun connectControlPlane(context: Context): BackendStatus {
            calls += "connectControlPlane"
            return status
        }

        override suspend fun status(context: Context): BackendStatus {
            calls += "status"
            return status
        }

        override suspend fun startTunnel(context: Context): BackendResult {
            calls += "startTunnel"
            return BackendResult.ok()
        }

        override suspend fun stopTunnel(context: Context): BackendResult {
            calls += "stopTunnel"
            return BackendResult.ok()
        }

        override suspend fun attachTun(context: Context, tunFd: Int): BackendResult {
            calls += "attachTun"
            lastAttachTunFd = tunFd
            return attachResult
        }

        override suspend fun verifyDataplane(context: Context): BackendStatus {
            calls += "verifyDataplane"
            return status
        }

        override suspend fun detachTun(context: Context): BackendResult {
            calls += "detachTun"
            return BackendResult.ok()
        }

        override suspend fun disconnectControlPlane(context: Context): BackendResult {
            calls += "disconnectControlPlane"
            return BackendResult.ok()
        }

        override suspend fun stopRuntimeCore(context: Context): BackendResult {
            calls += "stopRuntimeCore"
            return BackendResult.ok()
        }

        override suspend fun shutdownRuntime(context: Context): BackendResult {
            calls += "shutdownRuntime"
            return BackendResult.ok()
        }
    }

    private companion object {
        val nullContext: Context = ContextWrapper(null)
    }
}
