package com.oceanbluecloud.ugreenconnect.network.api

import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.parseApiEnvelope
import com.oceanbluecloud.ugreenconnect.security.RsaEncryption
import com.oceanbluecloud.ugreenconnect.storage.AuthStore

object LoginApi {

    private const val TAG = "LoginApi"
    private const val APP = "UGREEN_CONNECT"
    private const val ENTERPRISE = ""
    private const val ACCOUNT_TYPE = 3
    private const val PLATFORM = "ANDROID"

    suspend fun login(
        context: Context,
        username: String,
        password: String
    ): ApiResult<String> {
        val sanitizedUsername = AuthStore.sanitizeUsername(username)
        if (sanitizedUsername.isBlank()) {
            return ApiResult.Failure(message = "请输入账号")
        }
        if (sanitizedUsername != username) {
            Log.w(
                TAG,
                "Username sanitized before login. rawLength=${username.length}, sanitized=$sanitizedUsername"
            )
        }

        val terminalCodeResult = TerminalApi.getTerminalCode(
            context = context,
            app = APP
        )

        val terminalCode = when (terminalCodeResult) {
            is ApiResult.Success -> terminalCodeResult.data
            is ApiResult.Failure -> return terminalCodeResult
        }
        AuthStore.saveTerminalCode(terminalCode)

        // 加密密码，确保安全传输；如果加密失败，直接返回错误结果
        // runCatching 是 Kotlin 标准库提供的一个函数，用于捕获代码块中的异常并返回一个 Result 对象；getOrElse 则是在发生异常时提供一个默认值或处理逻辑
        val encryptedPassword = runCatching {
            RsaEncryption.encrypt(password)
        }.getOrElse { throwable ->
            return ApiResult.Failure(
                message = throwable.message ?: "Password encryption failed.",
                throwable = throwable
            )
        }

        val response = ApiManager.post(
            path = "/login",
            body = LoginRequest(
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

        return when (response) {
            is ApiResult.Success -> {
                val envelope = parseApiEnvelope(response.data)
                if (envelope == null || envelope.isSuccess()) {
                    envelope?.dataAsJsonObject()?.let { payload ->
                        updateTokenSession(payload)
                    }
                    response
                } else {
                    ApiResult.Failure(
                        code = envelope.code ?: response.code,
                        message = envelope.message ?: "登录失败",
                        errorBody = response.data,
                        headers = response.headers
                    )
                }
            }

            is ApiResult.Failure -> response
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

data class LoginRequest(
    val app: String,
    val enterprise: String,
    val accountType: Int,
    val username: String,
    val password: String,
    val platform: String,
    val terminalCode: String,
    val version: String
)
