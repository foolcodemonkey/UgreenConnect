package com.oceanbluecloud.ugreenconnect.network.api

import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.parseApiEnvelope

object AuthApi {

    suspend fun logout(): ApiResult<String> {
        val response = ApiManager.post(
            path = "/logout",
            headers = buildAuthorizationHeaders()
        )
        return when (response) {
            is ApiResult.Success -> {
                val envelope = parseApiEnvelope(response.data)
                if (envelope == null || envelope.isSuccess()) {
                    response
                } else {
                    ApiResult.Failure(
                        code = envelope.code ?: response.code,
                        message = envelope.message ?: "退出登录失败",
                        errorBody = response.data,
                        headers = response.headers
                    )
                }
            }

            is ApiResult.Failure -> response
        }
    }

    suspend fun refreshToken(
        refreshToken: String = ""
    ): ApiResult<String> {
        if (refreshToken.isBlank()) {
            return ApiResult.Failure(message = "Refresh token unavailable.")
        }

        val response = ApiManager.post(
            path = "/token/refresh",
            body = mapOf("refreshToken" to refreshToken)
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
                        message = envelope.message ?: "刷新 token 失败",
                        errorBody = response.data,
                        headers = response.headers
                    )
                }
            }

            is ApiResult.Failure -> response
        }
    }

    suspend fun refreshTokenIfNeeded(
        currentTimestampMillis: Long = System.currentTimeMillis()
    ): ApiResult<Unit> {
        @Suppress("UNUSED_VARIABLE")
        val ignored = currentTimestampMillis

        return ApiResult.Failure(message = "Token refresh is owned by UgreenConnectHost.")
    }
}
