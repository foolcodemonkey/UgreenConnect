package com.oceanbluecloud.ugreenconnect.network.api

import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import kotlinx.coroutines.delay

object HostRuntimeAuthApi {

    private const val RUNTIME_STATUS_PATH = "/runtime/status"
    private const val LOGIN_STATE_POLL_DELAY_MS = 250L

    suspend fun getLoginState(): ApiResult<Boolean> {
        return when (val response = ApiManager.getLocal(RUNTIME_STATUS_PATH)) {
            is ApiResult.Success -> ApiResult.Success(
                data = parseLoginState(response.data),
                code = response.code,
                headers = response.headers
            )

            is ApiResult.Failure -> ApiResult.Failure(
                code = response.code,
                message = response.message,
                errorBody = response.errorBody,
                headers = response.headers,
                throwable = response.throwable
            )
        }
    }

    suspend fun awaitLoginState(
        expectedLoggedIn: Boolean,
        attempts: Int = 8
    ): ApiResult<Boolean> {
        repeat(attempts) { attempt ->
            when (val state = getLoginState()) {
                is ApiResult.Success -> {
                    if (state.data == expectedLoggedIn) {
                        return state
                    }
                }

                is ApiResult.Failure -> Unit
            }
            if (attempt < attempts - 1) {
                delay(LOGIN_STATE_POLL_DELAY_MS)
            }
        }
        return ApiResult.Failure(
            message = if (expectedLoggedIn) {
                "Host 仍未进入已登录状态"
            } else {
                "Host 仍未退出登录状态"
            }
        )
    }

    private fun parseLoginState(body: String): Boolean {
        return runCatching {
            val data = JSON.parseObject(body)?.getJSONObject("data") ?: return false
            data.getBooleanValue("loginState")
        }.getOrDefault(false)
    }
}
