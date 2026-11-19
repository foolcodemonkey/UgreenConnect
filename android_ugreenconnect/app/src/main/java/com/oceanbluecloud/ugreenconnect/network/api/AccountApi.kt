package com.oceanbluecloud.ugreenconnect.network.api

import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.parseApiEnvelope
import com.oceanbluecloud.ugreenconnect.storage.AuthStore

// object是定义单例的
object AccountApi {

    // sespend函数是Kotlin协程中的一种特殊函数，可以在其中执行异步操作而不阻塞线程
    suspend fun getAccount(): ApiResult<String> {
        val response = com.oceanbluecloud.ugreenconnect.network.ApiManager.get(
            path = "/account",
            headers = buildAuthorizationHeaders()
        )

        return when (response) {
            is ApiResult.Success -> {
                val envelope = parseApiEnvelope(response.data)
                if (envelope == null || envelope.isSuccess()) {
                    // let，空安全执行：意思是非空才执行
                    envelope?.data?.let { payload ->
                        val accountJson = if (payload is String) payload else JSON.toJSONString(payload)
                        AuthStore.saveAccountInfo(accountJson)
                    }
                    response
                } else {
                    ApiResult.Failure(
                        code = envelope.code ?: response.code,
                        message = envelope.message ?: "获取账号信息失败",
                        errorBody = response.data,
                        headers = response.headers
                    )
                }
            }

            is ApiResult.Failure -> response
        }
    }
}
