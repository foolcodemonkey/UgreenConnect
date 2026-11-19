package com.oceanbluecloud.ugreenconnect.network.api

import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult

object HeartbeatApi {

    suspend fun heartbeat(): ApiResult<Unit> {
        val headers = buildAuthorizationHeaders()
        if (headers.isEmpty()) {
            return ApiResult.Failure(message = "Access token unavailable.")
        }

        return when (val response = ApiManager.head(
            path = "/heartbeat",
            headers = headers
        )) {
            is ApiResult.Success -> {
                val businessCode = response.data.headers.findHeaderValue("code")?.toIntOrNull()
                val businessMessage = response.data.headers.findHeaderValue("message")

                when {
                    businessCode != null && businessCode == 0 -> ApiResult.Success(
                        data = Unit,
                        code = response.data.code,
                        headers = response.data.headers
                    )

                    businessCode != null -> ApiResult.Failure(
                        code = businessCode,
                        message = businessMessage ?: "Heartbeat failed with code $businessCode.",
                        headers = response.data.headers
                    )

                    response.data.isSuccessful -> {
                    ApiResult.Success(
                        data = Unit,
                        code = response.data.code,
                        headers = response.data.headers
                    )

                    }

                    else -> ApiResult.Failure(
                        code = response.data.code,
                        message = "Heartbeat failed with HTTP ${response.data.code}.",
                        headers = response.data.headers
                    )
                }
            }

            is ApiResult.Failure -> response
        }
    }

    private fun Map<String, String>.findHeaderValue(name: String): String? {
        return entries.firstOrNull { it.key.equals(name, ignoreCase = true) }
            ?.value
            ?.substringBefore(';')
            ?.trim()
            ?.takeIf { it.isNotEmpty() }
    }
}
