package com.oceanbluecloud.ugreenconnect.network

enum class ApiRequestMode(
    val storageValue: String
) {
    SERVER_ONLY("server_only"),
    LOCAL_ONLY("local_only"),
    LOCAL_SHARED_REPLACE("local_shared_replace");

    companion object {
        fun fromStorageValue(value: String?): ApiRequestMode {
            return values().firstOrNull { it.storageValue == value } ?: SERVER_ONLY
        }
    }
}
