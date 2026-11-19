package com.oceanbluecloud.ugreenconnect.vpn

import java.io.IOException

internal const val LOCAL_SOCKET_BIND_RETRY_COUNT = 6
internal const val LOCAL_SOCKET_BIND_RETRY_DELAY_MS = 80L

internal fun shouldRetryLocalServerSocketBind(error: Throwable): Boolean {
    return error is IOException &&
        error.message.orEmpty().contains("Address already in use", ignoreCase = true)
}

internal inline fun <T> bindLocalServerSocketWithRetry(
    retryCount: Int = LOCAL_SOCKET_BIND_RETRY_COUNT,
    retryDelayMs: Long = LOCAL_SOCKET_BIND_RETRY_DELAY_MS,
    onRetry: (Throwable, Int) -> Unit = { _, _ -> },
    block: () -> T
): T {
    require(retryCount > 0) { "retryCount must be > 0" }
    repeat(retryCount) { attempt ->
        try {
            return block()
        } catch (error: Throwable) {
            val currentAttempt = attempt + 1
            val shouldRetry = currentAttempt < retryCount &&
                shouldRetryLocalServerSocketBind(error)
            if (!shouldRetry) {
                throw error
            }
            onRetry(error, currentAttempt)
            Thread.sleep(retryDelayMs)
        }
    }
    error("unreachable")
}
