package com.oceanbluecloud.ugreenconnect.network.api

import android.content.Context
import com.oceanbluecloud.ugreenconnect.network.ApiResult

/**
 * Deprecated migration stub.
 *
 * Host-owned auth means Android no longer builds or imports auth-session.json.
 */
@Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
object HostSessionSync {
    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    suspend fun syncSessionToHost(context: Context): ApiResult<Unit> {
        @Suppress("UNUSED_VARIABLE")
        val ignored = context
        return ApiResult.Failure(message = "Host session sync is deprecated.")
    }

    @Deprecated("Auth session sync is owned by UgreenConnectHost; use AndroidHostAuth.login instead.")
    fun writeAuthSessionFile(context: Context): Map<String, String> {
        @Suppress("UNUSED_VARIABLE")
        val ignored = context
        return emptyMap()
    }
}
