package com.oceanbluecloud.ugreenconnect.network

import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.Headers
import okhttp3.JavaNetCookieJar
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.logging.HttpLoggingInterceptor
import java.net.CookieManager
import java.net.CookiePolicy
import java.util.concurrent.TimeUnit

object ApiManager {

    private const val CONNECT_TIMEOUT_SECONDS = 15L
    private const val READ_TIMEOUT_SECONDS = 15L
    private const val WRITE_TIMEOUT_SECONDS = 15L

    /** mihomo-host connect/tun attach can restart core and exceed cloud API latency. */
    private const val LOCAL_CONNECT_TIMEOUT_SECONDS = 10L
    private const val LOCAL_READ_TIMEOUT_SECONDS = 120L
    private const val LOCAL_WRITE_TIMEOUT_SECONDS = 30L
    private const val LOCAL_CALL_TIMEOUT_SECONDS = 150L
    private const val ENABLE_HTTP_LOG = true

    private val jsonMediaType = "application/json; charset=utf-8".toMediaType()

    @Volatile
    private var commonHeaders: Map<String, String> = emptyMap()

    private val cookieManager = CookieManager().apply {
        setCookiePolicy(CookiePolicy.ACCEPT_ALL)
    }

    // by lazy 只有在第一次访问 httpClient 时才会创建 OkHttpClient 实例，这样可以避免在 ApiManager 初始化时就创建实例，节省资源。
    // OkHttpClient是线程安全的，可以在多个线程之间共享一个实例。
    // 它内部管理连接池和线程池，能够高效地处理多个请求。
    // 因此，在ApiManager中使用单例模式创建一个OkHttpClient实例是合理的，可以避免不必要的资源浪费和性能问题。
    private val httpClient: OkHttpClient by lazy {
        buildHttpClient(
            connectTimeoutSeconds = CONNECT_TIMEOUT_SECONDS,
            readTimeoutSeconds = READ_TIMEOUT_SECONDS,
            writeTimeoutSeconds = WRITE_TIMEOUT_SECONDS,
            protectFromVpn = true,
        )
    }

    private val localHttpClient: OkHttpClient by lazy {
        buildHttpClient(
            connectTimeoutSeconds = LOCAL_CONNECT_TIMEOUT_SECONDS,
            readTimeoutSeconds = LOCAL_READ_TIMEOUT_SECONDS,
            writeTimeoutSeconds = LOCAL_WRITE_TIMEOUT_SECONDS,
            callTimeoutSeconds = LOCAL_CALL_TIMEOUT_SECONDS,
            protectFromVpn = true,
        )
    }

    private fun buildHttpClient(
        connectTimeoutSeconds: Long,
        readTimeoutSeconds: Long,
        writeTimeoutSeconds: Long,
        callTimeoutSeconds: Long? = null,
        protectFromVpn: Boolean,
    ): OkHttpClient {
        val builder = OkHttpClient.Builder()
            .connectTimeout(connectTimeoutSeconds, TimeUnit.SECONDS)
            .readTimeout(readTimeoutSeconds, TimeUnit.SECONDS)
            .writeTimeout(writeTimeoutSeconds, TimeUnit.SECONDS)
            .cookieJar(JavaNetCookieJar(cookieManager))
            .addInterceptor(buildLoggingInterceptor())
        if (callTimeoutSeconds != null) {
            builder.callTimeout(callTimeoutSeconds, TimeUnit.SECONDS)
        }
        if (protectFromVpn) {
            UgreenConnectVpn.protectingSocketFactoryOrNull()?.let { builder.socketFactory(it) }
        }
        return builder.build()
    }

    fun setCommonHeader(key: String, value: String?) {
        commonHeaders = commonHeaders.toMutableMap().apply {
            if (value.isNullOrBlank()) {
                remove(key)
            } else {
                put(key, value)
            }
        }
    }

    fun setCommonHeaders(headers: Map<String, String>) {
        commonHeaders = headers.filterValues { it.isNotBlank() }
    }

    fun clearCommonHeader(key: String) {
        commonHeaders = commonHeaders.toMutableMap().apply {
            remove(key)
        }
    }

    suspend fun get(
        path: String,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<String> {
        val target = ApiConfig.resolveRequestTarget(path)
        val request = Request.Builder()
            .url(ApiConfig.buildApiUrl(target, queryParams))
            .headers(buildHeaders(target, headers))
            .get()
            .build()
        return executeForBody(request)
    }

    suspend fun post(
        path: String,
        body: Any? = null,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<String> {
        val target = ApiConfig.resolveRequestTarget(path)
        val request = Request.Builder()
            .url(ApiConfig.buildApiUrl(target, queryParams))
            .headers(buildHeaders(target, headers))
            .post(buildRequestBody(body))
            .build()
        return executeForBody(request)
    }

    /** Always call local mihomo-host (e.g. sync auth session after cloud login). */
    suspend fun postLocal(
        path: String,
        body: Any? = null,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<String> {
        val target = localHostTarget(path)
        val request = Request.Builder()
            .url(ApiConfig.buildApiUrl(target, queryParams))
            .headers(buildHeaders(target, headers))
            .post(buildRequestBody(body))
            .build()
        return executeForBody(request, localHttpClient)
    }

    suspend fun getLocal(
        path: String,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<String> {
        val target = localHostTarget(path)
        val request = Request.Builder()
            .url(ApiConfig.buildApiUrl(target, queryParams))
            .headers(buildHeaders(target, headers))
            .get()
            .build()
        return executeForBody(request, localHttpClient)
    }

    suspend fun head(
        path: String,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<ApiHeadResponse> {
        val target = ApiConfig.resolveRequestTarget(path)
        val request = Request.Builder()
            .url(ApiConfig.buildApiUrl(target, queryParams))
            .headers(buildHeaders(target, headers))
            .head()
            .build()
        return executeForHead(request)
    }

    // reified 必须配合 inline 函数使用
    // 使用 reified T 可以在运行时获取 T 的类型信息，这对于 JSON 解析非常有用，因为 JSON 解析库通常需要知道目标类型才能正确地将 JSON 字符串转换为对象。
    // 如果不使用 reified，T 的类型信息在编译时会被擦除，导致无法正确解析 JSON。
    // 通过将 getObject 和 postObject 定义为 inline 函数，并使用 reified T，我们可以在调用这些函数时直接指定目标类型，而不需要额外传递 Class<T> 或 TypeReference<T>，使得 API 使用起来更加简洁和方便。
    suspend inline fun <reified T> getObject(
        path: String,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<T> {
        return get(path, queryParams, headers).toObjectResult()
    }

    suspend inline fun <reified T> postObject(
        path: String,
        body: Any? = null,
        queryParams: Map<String, Any?> = emptyMap(),
        headers: Map<String, String> = emptyMap()
    ): ApiResult<T> {
        return post(path, body, queryParams, headers).toObjectResult()
    }

    private suspend fun executeForBody(
        request: Request,
        client: OkHttpClient = httpClient
    ): ApiResult<String> {
        return withContext(Dispatchers.IO) {
            runCatching {
                client.newCall(request).execute().use { response ->
                    val headers = response.headers.toSimpleMap()
                    val bodyString = response.body?.string().orEmpty()
                    if (response.isSuccessful) {
                        ApiResult.Success(
                            data = bodyString,
                            code = response.code,
                            headers = headers
                        )
                    } else {
                        ApiResult.Failure(
                            code = response.code,
                            message = response.message.ifBlank { "HTTP ${response.code}" },
                            errorBody = bodyString,
                            headers = headers
                        )
                    }
                }
            }.getOrElse { throwable ->
                ApiResult.Failure(
                    message = throwable.message ?: "HTTP request failed.",
                    throwable = throwable
                )
            }
        }
    }

    private suspend fun executeForHead(request: Request): ApiResult<ApiHeadResponse> {
        return withContext(Dispatchers.IO) {
            runCatching {
                httpClient.newCall(request).execute().use { response ->
                    ApiResult.Success(
                        data = ApiHeadResponse(
                            code = response.code,
                            isSuccessful = response.isSuccessful,
                            headers = response.headers.toSimpleMap()
                        ),
                        code = response.code,
                        headers = response.headers.toSimpleMap()
                    )
                }
            }.getOrElse { throwable ->
                ApiResult.Failure(
                    message = throwable.message ?: "HTTP HEAD request failed.",
                    throwable = throwable
                )
            }
        }
    }

    private fun localHostTarget(path: String): ApiConfig.RequestTarget {
        return ApiConfig.RequestTarget(
            baseUrl = ApiConfig.getLocalBaseUrl(),
            normalizedPath = ApiConfig.normalizeApiPath(path),
            useHostApiSecret = true
        )
    }

    private fun buildHeaders(
        target: ApiConfig.RequestTarget,
        headers: Map<String, String>
    ): Headers {
        val mergedHeaders = linkedMapOf(
            "Accept" to "application/json",
            "Content-Type" to "application/json"
        )
        commonHeaders.forEach { (key, value) ->
            mergedHeaders[key] = value
        }
        headers.forEach { (key, value) ->
            mergedHeaders[key] = value
        }
        if (target.useHostApiSecret) {
            val secret = ApiConfig.getHostApiSecret().trim()
            if (secret.isNotEmpty()) {
                mergedHeaders["Authorization"] = "Bearer $secret"
            } else {
                mergedHeaders.remove("Authorization")
            }
        } else if (target.normalizedPath == ApiConfig.getHealthPath()) {
            mergedHeaders.remove("Authorization")
        }
        return Headers.headersOf(*mergedHeaders.flatMap { listOf(it.key, it.value) }.toTypedArray())
    }

    // buildRequestBody 函数根据传入的 body 参数类型构建 RequestBody 对象；
    // 如果 body 是 null，返回一个空的 RequestBody；
    // 如果 body 是 String，直接转换为 RequestBody；
    // 否则，将 body 转换为 JSON 字符串后再转换为 RequestBody。
    private fun buildRequestBody(body: Any?): RequestBody {
        return when (body) {
            null -> ByteArray(0).toRequestBody()
            is String -> body.toRequestBody(jsonMediaType)
            else -> JSON.toJSONString(body).toRequestBody(jsonMediaType)
        }
    }

    // HttpLoggingInterceptor 是 OkHttp 提供的一个拦截器，用于在开发和调试阶段记录 HTTP 请求和响应的详细信息。它可以帮助开发者快速定位问题，了解请求和响应的内容，以及分析网络通信的性能。
    private fun buildLoggingInterceptor(): HttpLoggingInterceptor {
        return HttpLoggingInterceptor().apply {
            level = if (ENABLE_HTTP_LOG) {
                HttpLoggingInterceptor.Level.BODY
            } else {
                HttpLoggingInterceptor.Level.NONE
            }
        }
    }

    // eg: Headers(headersOf("Set-Cookie", "token=abc123; Path=/; HttpOnly"))
    private fun Headers.toSimpleMap(): Map<String, String> {
        return names().associateWith { name ->
            values(name).joinToString(separator = "; ")
        }
    }
}
