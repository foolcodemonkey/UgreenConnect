package com.oceanbluecloud.ugreenconnect.network.api

// 模块内可以用，但外部无法访问
internal fun buildAuthorizationHeaders(
    accessToken: String = ""
): Map<String, String> {
    return if (accessToken.isBlank()) {
        emptyMap()
    } else {
        mapOf("Authorization" to "Bearer $accessToken")
    }
}
