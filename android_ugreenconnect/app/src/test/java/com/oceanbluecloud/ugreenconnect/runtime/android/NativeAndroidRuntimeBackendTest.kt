package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.ContextWrapper
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectDataplaneSpec
import com.alibaba.fastjson.JSON
import java.io.File
import java.nio.file.Files
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class UgreenConnectNativeTunnelTest {

    @Test
    fun nativeRuntimeResponseParserResultPreservesSuccessData() {
        val result = NativeRuntimeResponseParser.result(
            """{"success":true,"code":0,"message":"ok","data":{"accountName":"alice"}}"""
        )

        assertTrue(result.success)
        assertEquals(0, result.code)
        assertEquals("ok", result.message)
        assertEquals("""{"accountName":"alice"}""", result.data)
    }

    @Test
    fun nativeRuntimeResponseParserResultPreservesFailureCodeAndMessage() {
        val result = NativeRuntimeResponseParser.result(
            """{"success":false,"code":401,"message":"session invalid"}"""
        )

        assertFalse(result.success)
        assertEquals(401, result.code)
        assertEquals("session invalid", result.message)
    }

    @Test
    fun attachTunPassesDuplicatedFdToNativeRuntime() = runBlocking {
        val native = RecordingNativeRuntime()
        val duplicator = RecordingTunFdDuplicator(duplicatedFd = 99)
        val context = tempContextWithDataplaneSpec()

        val result = UgreenConnectNativeTunnel.attach(
            context = context,
            tunFd = 42,
            nativeRuntime = native,
            tunFdDuplicator = duplicator
        )

        assertTrue(result.success)
        assertEquals(42, duplicator.duplicatedFrom)
        assertEquals(99, native.lastStartTunnelFd)
        assertTrue(duplicator.closed.isEmpty())
    }

    @Test
    fun attachTunLeavesDuplicatedFdWithNativeWhenNativeAttachReturnsFailure() = runBlocking {
        val native = RecordingNativeRuntime(connectResult = BackendResult.failure("attach failed"))
        val duplicator = RecordingTunFdDuplicator(duplicatedFd = 99)
        val context = tempContextWithDataplaneSpec()

        val result = UgreenConnectNativeTunnel.attach(
            context = context,
            tunFd = 42,
            nativeRuntime = native,
            tunFdDuplicator = duplicator
        )

        assertFalse(result.success)
        assertEquals(99, native.lastStartTunnelFd)
        assertTrue(duplicator.closed.isEmpty())
    }

    @Test
    fun attachTunClosesDuplicatedFdWhenNativeAttachThrowsBeforeTakingOwnership() = runBlocking {
        val native = RecordingNativeRuntime(startTunnelError = IllegalStateException("native crashed"))
        val duplicator = RecordingTunFdDuplicator(duplicatedFd = 99)
        val context = tempContextWithDataplaneSpec()

        val result = UgreenConnectNativeTunnel.attach(
            context = context,
            tunFd = 42,
            nativeRuntime = native,
            tunFdDuplicator = duplicator
        )

        assertFalse(result.success)
        assertEquals(listOf(99), duplicator.closed)
    }

    @Test
    fun nativeAndroidRuntimeBackendDetachTunCallsNativeStopTunnel() = runBlocking {
        val native = RecordingNativeRuntime()
        val backend = NativeAndroidRuntimeBackend(nativeRuntime = native)

        val result = backend.detachTun(ContextWrapper(null))

        assertTrue(result.success)
        assertEquals(1, native.stopTunnelCalls)
    }

    @Test
    fun dataplaneSpecTunnelIdentityKeyUsesHostHash() {
        val spec = UgreenConnectDataplaneSpec(hash = "host-hash")

        assertEquals("host-hash", spec.tunnelIdentityKey())
    }

    @Test
    fun dataplaneSpecTunnelIdentityKeyFallbackTracksTunIdentity() {
        val original = UgreenConnectDataplaneSpec(hash = "")
        val changed = original.copy(
            vpnSpec = original.vpnSpec.copy(
                ipv4Address = "100.63.1.46",
                ipv4PrefixLength = 32
            ),
            tunAttachSpec = original.tunAttachSpec.copy(
                gateway = "100.63.1.46"
            )
        )

        assertFalse(original.tunnelIdentityKey() == changed.tunnelIdentityKey())
    }

    private fun tempContextWithDataplaneSpec(): ContextWrapper {
        val filesDir = Files.createTempDirectory("ugreenconnect-native-backend-test").toFile()
        val specFile = File(filesDir, "ugreenconnect/runtime/dataplane-spec.json")
        specFile.parentFile?.mkdirs()
        specFile.writeText(JSON.toJSONString(UgreenConnectDataplaneSpec(version = 1L, hash = "test")))
        return object : ContextWrapper(null) {
            override fun getFilesDir(): File = filesDir
        }
    }

    private class RecordingTunFdDuplicator(
        private val duplicatedFd: Int
    ) : NativeTunnelFdDuplicator {
        var duplicatedFrom: Int? = null
        val closed = mutableListOf<Int>()

        override fun duplicate(fd: Int): Int {
            duplicatedFrom = fd
            return duplicatedFd
        }

        override fun close(fd: Int) {
            closed += fd
        }
    }

    private class RecordingNativeRuntime(
        private val connectResult: BackendResult = BackendResult.ok(),
        private val startTunnelError: Throwable? = null
    ) : NativeRuntimeBackend {
        var lastStartTunnelFd: Int? = null
        var stopTunnelCalls = 0

        override fun registerCapabilities(capabilities: NativeRuntimeCapabilities): BackendResult = BackendResult.ok()

        override fun startRuntime(bootstrapJson: String): BackendResult = BackendResult.ok()

        @Deprecated("Test implementation for deprecated syncSession.")
        override fun syncSession(sessionJson: String): BackendResult = BackendResult.ok()

        override fun connectControlPlane(): BackendStatus = okStatus()

        override fun startTunnel(
            dataplaneSpecJson: String,
            tunFd: Int,
            capabilitiesJson: String
        ): BackendResult {
            lastStartTunnelFd = tunFd
            startTunnelError?.let { throw it }
            return connectResult
        }

        override fun connect(dataplaneSpecJson: String, tunFd: Int): BackendResult {
            error("legacy connect should not be used for native tunnel attach")
        }

        override fun stopTunnel(): BackendResult {
            stopTunnelCalls += 1
            return BackendResult.ok()
        }

        override fun disconnect(): BackendResult = BackendResult.ok()

        override fun stopRuntime(): BackendResult = BackendResult.ok()

        override fun status(): BackendStatus = okStatus()

        private fun okStatus() = BackendStatus(
            controlPlaneConnected = true,
            tunAttachReady = true,
            dataplaneReady = true,
            backendState = "CONNECTED"
        )
    }
}
