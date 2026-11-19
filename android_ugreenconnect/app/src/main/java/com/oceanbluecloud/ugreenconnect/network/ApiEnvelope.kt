package com.oceanbluecloud.ugreenconnect.network

import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.JSONObject

data class ApiEnvelope(
    val code: Int? = null,
    val message: String? = null,
    val data: Any? = null
) {
    fun isSuccess(): Boolean {
        return code == 0 || code == 200
    }

    fun dataAsString(): String? {
        return when (val payload = data) {
            is String -> payload
            is JSONObject -> {
                payload.getString("terminalCode")
                    ?: payload.getString("terminal_code")
                    ?: payload.getString("code")
                    ?: payload.toJSONString()
            }
            else -> payload?.toString()
        }
    }

    fun dataAsJsonObject(): JSONObject? {
        return when (val payload = data) {
            is JSONObject -> payload
            is String -> runCatching { JSON.parseObject(payload) }.getOrNull()
            else -> null
        }
    }
}

fun parseApiEnvelope(body: String): ApiEnvelope? {
    return runCatching {
        val jsonObject = JSON.parseObject(body)
        ApiEnvelope(
            code = jsonObject.getInteger("code"),
            message = jsonObject.getString("message"),
            data = jsonObject.get("data")
        )
    }.getOrNull()
}
