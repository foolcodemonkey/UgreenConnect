package com.oceanbluecloud.ugreenconnect.network.api

import android.util.Log
import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult

object HostTunApi {

    private const val TAG = "UgreenConnectTunAttach"
    private const val ATTACH_PATH = "/api/host/tun/attach"
    private const val DETACH_PATH = "/api/host/tun/detach"

    suspend fun attach(): ApiResult<Unit> {
        Log.i(TAG, "POST $ATTACH_PATH")
        val result = mapHostSimpleResponse(ApiManager.postLocal(ATTACH_PATH))
        when (result) {
            is ApiResult.Success -> Log.i(TAG, "tun attach OK")
            is ApiResult.Failure -> Log.e(
                TAG,
                "tun attach FAIL code=${result.code} message=${result.message} body=${result.errorBody}",
                result.throwable
            )
        }
        return result
    }

    suspend fun detach(): ApiResult<Unit> {
        return mapHostSimpleResponse(ApiManager.postLocal(DETACH_PATH))
    }

    private fun mapHostSimpleResponse(result: ApiResult<String>): ApiResult<Unit> {
        return when (result) {
            is ApiResult.Success -> {
                val code = parseHostCode(result.data)
                if (code == null || code == 0) {
                    ApiResult.Success(Unit, result.code, result.headers)
                } else {
                    ApiResult.Failure(
                        code = result.code,
                        message = parseHostMessage(result.data),
                        errorBody = result.data,
                        headers = result.headers
                    )
                }
            }

            is ApiResult.Failure -> ApiResult.Failure(
                code = result.code,
                message = result.message,
                errorBody = result.errorBody,
                headers = result.headers,
                throwable = result.throwable
            )
        }
    }

    private fun parseHostCode(body: String): Int? {
        return runCatching {
            JSON.parseObject(body).getIntValue("code")
        }.getOrNull()
    }

    private fun parseHostMessage(body: String): String {
        return runCatching {
            JSON.parseObject(body).getString("message")
        }.getOrElse { body }
    }
}
