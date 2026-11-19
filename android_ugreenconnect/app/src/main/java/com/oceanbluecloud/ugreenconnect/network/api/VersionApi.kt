package com.oceanbluecloud.ugreenconnect.network.api

import com.oceanbluecloud.ugreenconnect.BuildConfig
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult

object VersionApi {

    private const val DEFAULT_APP = "UGREEN_CONNECT"
    private const val DEFAULT_PLATFORM = "ANDROID"

    /** Debug 下返回固定版本，便于联调 UI；Release 走真实接口 */
    private val debugMockVersionBody: String
        get() = """{"code":0,"message":"ok","data":"1.0.1"}"""

    suspend fun getLatestVersion(
        app: String = DEFAULT_APP,
        platform: String = DEFAULT_PLATFORM
    ): ApiResult<String> {
        if (BuildConfig.DEBUG) {
            return ApiResult.Success(
                data = debugMockVersionBody,
                code = 200,
                headers = emptyMap()
            )
        }
        return ApiManager.get(
            path = "/version/$app/$platform"
        )
    }
}
