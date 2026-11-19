package com.oceanbluecloud.ugreenconnect.runtime.android

import android.util.Log
import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.JSONObject

/**
 * Minimal JNI-backed runtime contract for the eventual Android .so.
 *
 * The implementation behind this interface may call JNI, but callers should
 * treat it exactly like any other backend. Android lifecycle ownership stays in
 * AndroidRuntimeOwner / UgreenConnectVpnService.
 */
interface NativeRuntimeBackend {
    fun registerCapabilities(capabilities: NativeRuntimeCapabilities): BackendResult
    fun startRuntime(bootstrapJson: String): BackendResult
    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    fun syncSession(sessionJson: String): BackendResult
    fun connectControlPlane(): BackendStatus
    fun startTunnel(dataplaneSpecJson: String, tunFd: Int, capabilitiesJson: String): BackendResult
    fun stopTunnel(): BackendResult
    fun connect(dataplaneSpecJson: String, tunFd: Int): BackendResult
    fun disconnect(): BackendResult
    fun stopRuntime(): BackendResult
    fun status(): BackendStatus
}

data class NativeRuntimeCapabilities(
    val protectSocketCapability: NativeProtectSocketCapability,
    val ownerUidCapability: NativeOwnerUidCapability? = null
)

fun interface NativeProtectSocketCapability {
    fun protect(fd: Int): Boolean
}

fun interface NativeOwnerUidCapability {
    fun ownerUid(protocol: Int, sourceAddress: String, sourcePort: Int, destinationAddress: String, destinationPort: Int): Int?
}

internal object NativeRuntimeBridge {
    private const val TAG = "NativeRuntimeBridge"
    private const val LIBRARY_NAME = "ugreenconnect_runtime"

    @Volatile
    private var loadResult: BackendResult? = null

    fun load(): BackendResult {
        loadResult?.let { return it }
        return synchronized(this) {
            loadResult ?: runCatching {
                System.loadLibrary(LIBRARY_NAME)
                BackendResult.ok("native runtime library loaded")
            }.getOrElse { error ->
                Log.w(TAG, "native runtime library unavailable", error)
                BackendResult.failure(
                    message = "native runtime library unavailable",
                    code = NativeRuntimeError.LibraryUnavailable.code,
                    cause = error
                )
            }.also {
                loadResult = it
            }
        }
    }

    external fun nativeRegisterCapabilities(capabilityJson: String): String
    external fun nativeStartRuntime(bootstrapJson: String): String
    @Deprecated("Auth session sync is owned by UgreenConnectHost; use nativeLogin instead.")
    external fun nativeSyncSession(sessionJson: String): String
    external fun nativeLogin(loginJson: String): String
    external fun nativeLogout(): String
    external fun nativeRefreshToken(): String
    external fun nativeAuthStatus(): String
    external fun nativeGetAccount(): String
    external fun nativeHeartbeat(): String
    external fun nativeConnectControlPlane(): String
    external fun nativeStartTunnel(dataplaneSpecJson: String, tunFd: Int, capabilitiesJson: String): String
    external fun nativeStopTunnel(): String
    external fun nativeConnect(dataplaneSpecJson: String, tunFd: Int): String
    external fun nativeDisconnect(): String
    external fun nativeStopRuntime(): String
    external fun nativeStatus(): String
}

class JniNativeRuntimeBackend : NativeRuntimeBackend {
    override fun registerCapabilities(capabilities: NativeRuntimeCapabilities): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load

        val capabilityJson = JSONObject().apply {
            put("registrationMode", "jni-callback")
            put("protectSocket", true)
            put("ownerUid", capabilities.ownerUidCapability != null)
        }.toJSONString()
        return NativeRuntimeResponseParser.result(
            NativeRuntimeBridge.nativeRegisterCapabilities(capabilityJson)
        )
    }

    override fun startRuntime(bootstrapJson: String): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeStartRuntime(bootstrapJson))
    }

    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    override fun syncSession(sessionJson: String): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeSyncSession(sessionJson))
    }

    override fun connectControlPlane(): BackendStatus {
        val load = NativeRuntimeBridge.load()
        if (!load.success) {
            return BackendStatus(
                controlPlaneConnected = false,
                tunAttachReady = false,
                dataplaneReady = false,
                backendState = "UNAVAILABLE",
                summary = load.message,
                errorCode = NativeRuntimeError.LibraryUnavailable.name,
                errorMessage = load.message
            )
        }
        return NativeRuntimeResponseParser.status(NativeRuntimeBridge.nativeConnectControlPlane())
    }

    override fun startTunnel(dataplaneSpecJson: String, tunFd: Int, capabilitiesJson: String): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(
            NativeRuntimeBridge.nativeStartTunnel(dataplaneSpecJson, tunFd, capabilitiesJson)
        )
    }

    override fun stopTunnel(): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeStopTunnel())
    }

    override fun connect(dataplaneSpecJson: String, tunFd: Int): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(
            NativeRuntimeBridge.nativeConnect(dataplaneSpecJson, tunFd)
        )
    }

    override fun disconnect(): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeDisconnect())
    }

    override fun stopRuntime(): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) return load
        return NativeRuntimeResponseParser.result(NativeRuntimeBridge.nativeStopRuntime())
    }

    override fun status(): BackendStatus {
        val load = NativeRuntimeBridge.load()
        if (!load.success) {
            return BackendStatus(
                controlPlaneConnected = false,
                tunAttachReady = false,
                dataplaneReady = false,
                backendState = "UNAVAILABLE",
                summary = load.message,
                errorCode = NativeRuntimeError.LibraryUnavailable.name,
                errorMessage = load.message
            )
        }
        return NativeRuntimeResponseParser.status(NativeRuntimeBridge.nativeStatus())
    }
}

internal enum class NativeRuntimeError(val code: Int) {
    LibraryUnavailable(9001),
    MalformedResponse(9002)
}

internal object NativeRuntimeResponseParser {
    fun result(payload: String): BackendResult {
        val json = parse(payload) ?: return malformedResult(payload)
        val success = json.getBooleanValue("success")
        val message = json.getString("message").orEmpty()
        val code = json.getInteger("code")
        return BackendResult(
            success = success,
            code = code,
            message = message.ifBlank { json.getString("summary").orEmpty() },
            data = jsonValueToString(json.get("data"))
        )
    }

    fun status(payload: String): BackendStatus {
        val json = parse(payload)
        if (json == null) {
            return BackendStatus(
                controlPlaneConnected = false,
                tunAttachReady = false,
                dataplaneReady = false,
                backendState = "FAILED",
                loginState = false,
                summary = "malformed native runtime response",
                errorCode = NativeRuntimeError.MalformedResponse.name,
                errorMessage = payload
            )
        }
        return BackendStatus(
            controlPlaneConnected = json.getBooleanValue("controlPlaneConnected"),
            tunAttachReady = json.getBooleanValue("tunAttachReady"),
            dataplaneReady = json.getBooleanValue("dataplaneReady"),
            backendState = json.getString("backendState").orEmpty(),
            loginState = json.getBooleanValue("loginState"),
            summary = json.getString("summary").orEmpty(),
            errorCode = json.getString("errorCode"),
            errorMessage = json.getString("errorMessage")
        )
    }

    private fun parse(payload: String): JSONObject? {
        return runCatching { JSON.parseObject(payload) }.getOrNull()
    }

    private fun jsonValueToString(value: Any?): String {
        return when (value) {
            null -> ""
            is String -> value
            else -> JSON.toJSONString(value)
        }
    }

    private fun malformedResult(payload: String): BackendResult {
        return BackendResult.failure(
            message = "malformed native runtime response: $payload",
            code = NativeRuntimeError.MalformedResponse.code
        )
    }
}
