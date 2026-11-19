package com.oceanbluecloud.ugreenconnect.network.api

import android.content.Context
import android.provider.Settings
import com.oceanbluecloud.ugreenconnect.network.ApiEnvelope
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.parseApiEnvelope
import com.oceanbluecloud.ugreenconnect.storage.AuthStore
import java.security.MessageDigest
import java.util.Locale

object TerminalApi {

    private const val DEFAULT_PLATFORM = "ANDROID"
    private const val DEFAULT_APP = "UGREEN_CONNECT"
    private const val TERMINAL_SALT = "kzAD9x@Ei8qidEH7xMPuXh^#CX%8@!t3fl8T*&tVy36LKBthber5p68SW9H3qG^p"

    suspend fun getTerminal(
        context: Context,
        app: String,
        platform: String = DEFAULT_PLATFORM
    ): ApiResult<String> {
        val deviceCode = getAndroidId(context)
        if (deviceCode.isBlank()) {
            return ApiResult.Failure(message = "Android ID unavailable.")
        }
        val sign = buildSign(
            app = app,
            platform = platform,
            deviceCode = deviceCode
        )

        return ApiManager.get(
            path = "/terminal",
            queryParams = linkedMapOf(
                "app" to app,
                "platform" to platform,
                "deviceCode" to deviceCode,
                "sign" to sign
            )
        )
    }

    suspend fun getTerminalCode(
        context: Context,
        app: String = DEFAULT_APP,
        platform: String = DEFAULT_PLATFORM
    ): ApiResult<String> {
        return when (val result = getTerminal(context, app, platform)) {
            is ApiResult.Success -> {
                val envelope = parseApiEnvelope(result.data)
                val terminalCode = envelope?.dataAsString().orEmpty()
                if (envelope != null && envelope.isSuccess() && terminalCode.isNotBlank()) {
                    AuthStore.saveTerminalCode(terminalCode)
                    ApiResult.Success(
                        data = terminalCode,
                        code = envelope.code ?: result.code,
                        headers = result.headers
                    )
                } else {
                    ApiResult.Failure(
                        code = envelope?.code ?: result.code,
                        message = envelope?.message ?: "Terminal code unavailable.",
                        errorBody = result.data,
                        headers = result.headers
                    )
                }
            }

            is ApiResult.Failure -> result
        }
    }

    private fun getAndroidId(context: Context): String {
        return Settings.Secure.getString(
            context.applicationContext.contentResolver,
            Settings.Secure.ANDROID_ID
        ).orEmpty()
    }

    private fun buildSign(
        app: String,
        platform: String,
        deviceCode: String
    ): String {
        return md5(app + platform + deviceCode + TERMINAL_SALT)
    }

    private fun md5(content: String): String {
        val digest = MessageDigest.getInstance("MD5").digest(content.toByteArray())
        return buildString(digest.size * 2) {
            digest.forEach { byte ->
                append(String.format(Locale.US, "%02x", byte))
            }
        }
    }
}
