package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context
import android.os.ParcelFileDescriptor
import android.util.Log
import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.JSONObject
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectDataplaneSpecStore

object UgreenConnectNativeTunnel {
    private const val TAG = "UgreenConnectNativeTunnel"

    fun attach(context: Context, tunFd: Int): BackendResult {
        return attach(
            context = context,
            tunFd = tunFd,
            nativeRuntime = JniNativeRuntimeBackend(),
            tunFdDuplicator = AndroidNativeTunnelFdDuplicator
        )
    }

    internal fun attach(
        context: Context,
        tunFd: Int,
        nativeRuntime: NativeRuntimeBackend,
        tunFdDuplicator: NativeTunnelFdDuplicator
    ): BackendResult {
        if (tunFd < 0) {
            return BackendResult.failure(
                message = "native tunnel attach requires a valid VpnService tun fd",
                code = NativeAndroidRuntimeError.InvalidTunFd.code
            )
        }
        val spec = UgreenConnectDataplaneSpecStore.load(context).getOrElse { error ->
            return BackendResult.failure(
                message = error.message ?: "native tunnel dataplane spec missing",
                code = NativeAndroidRuntimeError.DataplaneSpecMissing.code,
                cause = error
            )
        }
        val nativeTunFd = runCatching { tunFdDuplicator.duplicate(tunFd) }.getOrElse { error ->
            return BackendResult.failure(
                message = error.message ?: "native tunnel failed to duplicate VpnService tun fd",
                code = NativeAndroidRuntimeError.InvalidTunFd.code,
                cause = error
            )
        }

        val result = runCatching {
            nativeRuntime.startTunnel(
                dataplaneSpecJson = JSON.toJSONString(spec),
                tunFd = nativeTunFd,
                capabilitiesJson = buildCapabilitiesJson()
            )
        }.getOrElse { error ->
            closeNativeTunFdQuietly(nativeTunFd, tunFdDuplicator)
            return BackendResult.failure(
                message = error.message ?: "native tunnel attach failed",
                code = NativeAndroidRuntimeError.TunAttachFailed.code,
                cause = error
            )
        }
        if (!result.success && result.code == NativeRuntimeError.LibraryUnavailable.code) {
            closeNativeTunFdQuietly(nativeTunFd, tunFdDuplicator)
        }
        return result
    }

    fun detach(): BackendResult {
        return JniNativeRuntimeBackend().stopTunnel()
    }

    private fun buildCapabilitiesJson(): String {
        return JSONObject().apply {
            put("owner", "VpnService")
            put("fdOwnership", "native-owns-duplicated-fd")
            put("protectSocket", true)
            put("ownerUid", true)
        }.toJSONString()
    }

    private fun closeNativeTunFdQuietly(fd: Int, tunFdDuplicator: NativeTunnelFdDuplicator) {
        if (fd < 0) return
        runCatching {
            tunFdDuplicator.close(fd)
        }.onFailure { error ->
            Log.w(TAG, "failed to close untransferred native tun fd=$fd", error)
        }
    }
}

internal fun interface NativeTunnelFdDuplicator {
    fun duplicate(fd: Int): Int

    fun close(fd: Int) {
        if (fd >= 0) {
            ParcelFileDescriptor.adoptFd(fd).close()
        }
    }
}

internal object AndroidNativeTunnelFdDuplicator : NativeTunnelFdDuplicator {
    override fun duplicate(fd: Int): Int {
        val duplicate = ParcelFileDescriptor.fromFd(fd)
        val detached = duplicate.detachFd()
        require(detached >= 0) { "invalid duplicated tun fd=$detached" }
        return detached
    }
}
