package com.oceanbluecloud.ugreenconnect.network

import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.TypeReference

sealed interface ApiResult<out T> {

    data class Success<T>(
        val data: T,
        val code: Int,
        val headers: Map<String, String>
    ) : ApiResult<T>

    data class Failure(
        val code: Int? = null,
        val message: String,
        val errorBody: String? = null,
        val headers: Map<String, String> = emptyMap(),
        val throwable: Throwable? = null
    ) : ApiResult<Nothing>
}

data class ApiHeadResponse(
    val code: Int,
    val isSuccessful: Boolean,
    val headers: Map<String, String>
)

inline fun <reified T> ApiResult<String>.toObjectResult(): ApiResult<T> {
    return when (this) {
        is ApiResult.Success -> {
            try {
                val parsed = JSON.parseObject<T>(
                    data,
                    object : TypeReference<T>() {}.type
                )
                ApiResult.Success(
                    data = parsed,
                    code = code,
                    headers = headers
                )
            } catch (throwable: Throwable) {
                ApiResult.Failure(
                    code = code,
                    message = throwable.message ?: "JSON parse failed.",
                    errorBody = data,
                    headers = headers,
                    throwable = throwable
                )
            }
        }

        is ApiResult.Failure -> this
    }
}

/**
 * True when the failure is likely temporary (background network freeze, VPN handover, etc.).
 * These must not trigger forced logout.
 */
fun ApiResult.Failure.isTransientNetworkError(): Boolean {
    val error = throwable
    if (error is java.io.IOException && code == null) {
        return true
    }
    if (error is java.net.SocketTimeoutException ||
        error is java.net.ConnectException ||
        error is java.net.UnknownHostException
    ) {
        return true
    }
    val normalized = message.lowercase()
    return normalized == "timeout" ||
        normalized.contains("timed out") ||
        normalized.contains("failed to connect") ||
        normalized.contains("unable to resolve host")
}

/** Only explicit auth/business failures should kick the user back to login. */
fun ApiResult.Failure.shouldInvalidateSession(): Boolean {
    if (isTransientNetworkError()) {
        return false
    }
    when (code) {
        401, 403 -> return true
    }
    return code != null && code != 0
}
