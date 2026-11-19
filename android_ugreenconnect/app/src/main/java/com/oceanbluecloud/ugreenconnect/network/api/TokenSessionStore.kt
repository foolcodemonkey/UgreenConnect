package com.oceanbluecloud.ugreenconnect.network.api

import com.alibaba.fastjson.JSONObject

@Deprecated("Token/session persistence is owned by UgreenConnectHost.")
internal fun updateTokenSession(
    payload: JSONObject,
    updateLoginTimestamp: Boolean = true
) {
    @Suppress("UNUSED_VARIABLE")
    val ignored = payload
    @Suppress("UNUSED_VARIABLE")
    val ignoredTimestamp = updateLoginTimestamp
}
