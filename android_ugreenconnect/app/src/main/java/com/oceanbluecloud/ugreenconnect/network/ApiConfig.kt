package com.oceanbluecloud.ugreenconnect.network

import android.content.Context
import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.storage.MmkvStore
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl

object ApiConfig {

    private const val CONFIG_ASSET_FILE = "api_route_config.json"
    private const val KEY_REMOTE_BASE_URL = "network.remote_base_url"
    private const val KEY_LOCAL_BASE_URL = "network.local_base_url"
    private const val KEY_HOST_API_SECRET = "network.host_api_secret"
    private const val KEY_REQUEST_MODE = "network.request_mode"
    private const val DEFAULT_REMOTE_BASE_URL = "http://app.v4.oceanbluecloud.com"
    private const val DEFAULT_LOCAL_BASE_URL = "http://127.0.0.1:19090"
    private const val API_PREFIX = "/api"
    private const val HEALTH_PATH = "/health"

    private val passthroughPrefixes = listOf(
        "/api/",
        "/host/",
        "/runtime/"
    )

    private val defaultLocalExactPaths = setOf(
        HEALTH_PATH
    )

    private val defaultLocalPrefixPaths = listOf(
        "/api/host/",
        "/api/ctrl/",
        "/api/msg/",
        "/host/",
        "/runtime/"
    )

    @Volatile
    private var fileConfig: ApiRouteFileConfig? = null

    fun init(context: Context) {
        fileConfig = runCatching {
            context.assets.open(CONFIG_ASSET_FILE).bufferedReader().use { reader ->
                JSON.parseObject(reader.readText(), ApiRouteFileConfig::class.java)
            }
        }.getOrNull()
    }

    fun setBaseUrl(baseUrl: String) {
        setRemoteBaseUrl(baseUrl)
    }

    fun getBaseUrl(): String {
        return getRemoteBaseUrl()
    }

    fun getApiPrefix(): String = API_PREFIX

    fun getHealthPath(): String = HEALTH_PATH

    fun setRemoteBaseUrl(baseUrl: String) {
        MmkvStore.putString(KEY_REMOTE_BASE_URL, normalizeBaseUrl(baseUrl))
    }

    fun getRemoteBaseUrl(): String {
        val configValue = fileConfig?.remoteBaseUrl?.takeIf { it.isNotBlank() }
        if (configValue != null) {
            return normalizeBaseUrl(configValue)
        }
        return MmkvStore.getString(KEY_REMOTE_BASE_URL, DEFAULT_REMOTE_BASE_URL)
            ?: DEFAULT_REMOTE_BASE_URL
    }

    fun setLocalBaseUrl(baseUrl: String) {
        MmkvStore.putString(KEY_LOCAL_BASE_URL, normalizeBaseUrl(baseUrl))
    }

    fun getLocalBaseUrl(): String {
        val configValue = fileConfig?.localBaseUrl?.takeIf { it.isNotBlank() }
        if (configValue != null) {
            return normalizeBaseUrl(configValue)
        }
        return MmkvStore.getString(KEY_LOCAL_BASE_URL, DEFAULT_LOCAL_BASE_URL)
            ?: DEFAULT_LOCAL_BASE_URL
    }

    fun setHostApiSecret(secret: String) {
        MmkvStore.putString(KEY_HOST_API_SECRET, secret.trim())
    }

    fun getHostApiSecret(): String {
        val configValue = fileConfig?.hostApiSecret
        if (configValue != null) {
            return configValue.trim()
        }
        return MmkvStore.getString(KEY_HOST_API_SECRET, "") ?: ""
    }

    fun setRequestMode(mode: ApiRequestMode) {
        MmkvStore.putString(KEY_REQUEST_MODE, mode.storageValue)
    }

    fun getRequestMode(): ApiRequestMode {
        val configValue = fileConfig?.requestMode
        if (!configValue.isNullOrBlank()) {
            return ApiRequestMode.fromStorageValue(configValue)
        }
        return ApiRequestMode.fromStorageValue(MmkvStore.getString(KEY_REQUEST_MODE))
    }

    data class RequestTarget(
        val baseUrl: String,
        val normalizedPath: String,
        val useHostApiSecret: Boolean
    )

    // 构建完整的 API URL，自动添加 base URL 和 API 前缀，并附加查询参数
    fun buildApiUrl(
        path: String,
        queryParams: Map<String, Any?> = emptyMap()
    ): HttpUrl {
        val target = resolveRequestTarget(path)
        return buildApiUrl(target, queryParams)
    }

    fun buildApiUrl(
        target: RequestTarget,
        queryParams: Map<String, Any?> = emptyMap()
    ): HttpUrl {
        val urlBuilder = (target.baseUrl.removeSuffix("/") + target.normalizedPath)
            .toHttpUrl()
            .newBuilder()

        queryParams.forEach { (key, value) ->
            if (value != null) {
                urlBuilder.addQueryParameter(key, value.toString())
            }
        }
        return urlBuilder.build()
    }

    fun resolveRequestTarget(path: String): RequestTarget {
        val normalizedPath = normalizeApiPath(path)
        val useLocalTarget = when (getRequestMode()) {
            ApiRequestMode.SERVER_ONLY -> false
            ApiRequestMode.LOCAL_ONLY -> true
            ApiRequestMode.LOCAL_SHARED_REPLACE -> supportsLocalRequest(normalizedPath)
        }
        val baseUrl = if (useLocalTarget) getLocalBaseUrl() else getRemoteBaseUrl()
        return RequestTarget(
            baseUrl = baseUrl,
            normalizedPath = normalizedPath,
            useHostApiSecret = useLocalTarget && normalizedPath != HEALTH_PATH
        )
    }

    fun supportsLocalRequest(path: String): Boolean {
        val normalizedPath = normalizeApiPath(path)
        return normalizedPath in resolveLocalExactPaths() ||
            resolveLocalPrefixPaths().any { normalizedPath.startsWith(it) }
    }

    // 确保路径以 "/" 开头；对已知本地路由保持原样，其余默认补成 "/api/*"
    fun normalizeApiPath(path: String): String {
        val trimmedPath = path.trim()
        require(trimmedPath.isNotBlank()) { "Path can not be blank." }

        val normalizedPath = if (trimmedPath.startsWith("/")) trimmedPath else "/$trimmedPath"
        return if (
            normalizedPath == HEALTH_PATH ||
            passthroughPrefixes.any { normalizedPath.startsWith(it) }
        ) {
            normalizedPath
        } else {
            "$API_PREFIX$normalizedPath"
        }
    }

    private fun normalizeBaseUrl(baseUrl: String): String {
        require(baseUrl.isNotBlank()) { "Base URL can not be blank." }
        return baseUrl.trim().removeSuffix("/")
    }

    private fun resolveLocalExactPaths(): Set<String> {
        val configuredPaths = fileConfig?.localExactPaths
            ?.mapNotNull(::normalizeConfigPathOrNull)
            ?.toSet()
            ?.takeIf { it.isNotEmpty() }
        return configuredPaths ?: defaultLocalExactPaths
    }

    private fun resolveLocalPrefixPaths(): List<String> {
        val configuredPaths = fileConfig?.localPrefixPaths
            ?.mapNotNull(::normalizeConfigPathOrNull)
            ?.distinct()
            ?.takeIf { it.isNotEmpty() }
        return configuredPaths ?: defaultLocalPrefixPaths
    }

    private fun normalizeConfigPathOrNull(path: String?): String? {
        val value = path?.trim().orEmpty()
        if (value.isEmpty()) {
            return null
        }
        return normalizeApiPath(value)
    }
}

data class ApiRouteFileConfig(
    val requestMode: String? = null,
    val remoteBaseUrl: String? = null,
    val localBaseUrl: String? = null,
    val hostApiSecret: String? = null,
    val localExactPaths: List<String>? = null,
    val localPrefixPaths: List<String>? = null
)
