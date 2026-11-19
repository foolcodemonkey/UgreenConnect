package com.oceanbluecloud.ugreenconnect.runtime.android

import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.util.Log
import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.api.LoginRequest
import com.oceanbluecloud.ugreenconnect.network.api.TerminalApi
import com.oceanbluecloud.ugreenconnect.security.RsaEncryption
import com.oceanbluecloud.ugreenconnect.storage.AuthStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

internal object AndroidHostAuth {
    private const val TAG = "AndroidHostAuth"
    private const val APP = "UGREEN_CONNECT"
    private const val ENTERPRISE = ""
    private const val ACCOUNT_TYPE = 3
    private const val PLATFORM = "ANDROID"

    suspend fun login(
        context: Context,
        username: String,
        password: String
    ): BackendResult = withContext(Dispatchers.IO) {
        val sanitizedUsername = AuthStore.sanitizeUsername(username)
        if (sanitizedUsername.isBlank()) {
            return@withContext BackendResult.failure(message = "请输入账号")
        }
        val terminalCode = when (val result = TerminalApi.getTerminalCode(context, APP)) {
            is ApiResult.Success -> result.data
            is ApiResult.Failure -> return@withContext BackendResult.failure(
                code = result.code,
                message = result.message,
                cause = result.throwable
            )
        }
        AuthStore.saveTerminalCode(terminalCode)
        val encryptedPassword = runCatching {
            RsaEncryption.encrypt(password)
        }.getOrElse { throwable ->
            return@withContext BackendResult.failure(
                message = throwable.message ?: "Password encryption failed.",
                cause = throwable
            )
        }
        val loginJson = JSON.toJSONString(
            LoginRequest(
                app = APP,
                enterprise = ENTERPRISE,
                accountType = ACCOUNT_TYPE,
                username = sanitizedUsername,
                password = encryptedPassword,
                platform = PLATFORM,
                terminalCode = terminalCode,
                version = getVersionName(context)
            )
        )
        callNativeResult { NativeRuntimeBridge.nativeLogin(loginJson) }.also { result ->
            AuthStore.setLoggedIn(result.success)
        }
    }

    suspend fun logout(): BackendResult = withContext(Dispatchers.IO) {
        callNativeResult { NativeRuntimeBridge.nativeLogout() }.also { result ->
            if (result.success) {
                AuthStore.logout()
            }
        }
    }

    suspend fun refreshToken(): BackendResult = withContext(Dispatchers.IO) {
        callNativeResult { NativeRuntimeBridge.nativeRefreshToken() }
    }

    suspend fun authStatus(): BackendStatus = withContext(Dispatchers.IO) {
        val load = NativeRuntimeBridge.load()
        if (!load.success) {
            return@withContext BackendStatus(
                controlPlaneConnected = false,
                tunAttachReady = false,
                dataplaneReady = false,
                backendState = "UNAVAILABLE",
                loginState = false,
                summary = load.message,
                errorCode = NativeRuntimeError.LibraryUnavailable.name,
                errorMessage = load.message
            )
        }
        NativeRuntimeResponseParser.status(NativeRuntimeBridge.nativeAuthStatus()).also {
            AuthStore.setLoggedIn(it.loginState)
        }
    }

    suspend fun getAccount(): BackendResult = withContext(Dispatchers.IO) {
        callNativeResult { NativeRuntimeBridge.nativeGetAccount() }.also { result ->
            if (result.success && result.data.isNotBlank()) {
                AuthStore.saveAccountInfo(result.data)
            }
        }
    }

    suspend fun heartbeat(): BackendResult = withContext(Dispatchers.IO) {
        callNativeResult { NativeRuntimeBridge.nativeHeartbeat() }
    }

    private fun callNativeResult(block: () -> String): BackendResult {
        val load = NativeRuntimeBridge.load()
        if (!load.success) {
            return load
        }
        return runCatching {
            NativeRuntimeResponseParser.result(block())
        }.getOrElse { throwable ->
            Log.w(TAG, "native host auth call failed", throwable)
            BackendResult.failure(
                message = throwable.message ?: "native host auth call failed",
                cause = throwable
            )
        }
    }

    private fun getVersionName(context: Context): String {
        return runCatching {
            val packageInfo = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                context.packageManager.getPackageInfo(
                    context.packageName,
                    PackageManager.PackageInfoFlags.of(0)
                )
            } else {
                @Suppress("DEPRECATION")
                context.packageManager.getPackageInfo(context.packageName, 0)
            }
            packageInfo.versionName ?: "1.0.0"
        }.getOrDefault("1.0.0")
    }
}
