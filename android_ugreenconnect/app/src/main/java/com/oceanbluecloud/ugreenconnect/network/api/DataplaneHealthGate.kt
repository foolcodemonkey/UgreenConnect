package com.oceanbluecloud.ugreenconnect.network.api

import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.ApiConfig
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import okhttp3.Headers
import okhttp3.OkHttpClient
import okhttp3.Request
import java.util.concurrent.TimeUnit

object DataplaneHealthGate {

    private const val TAG = "DataplaneHealthGate"
    private const val PROBE_ATTEMPTS = 2
    private const val PROBE_DELAY_MS = 500L
    private const val PROBE_TIMEOUT_SECONDS = 4L

    internal data class ProbeTarget(
        val label: String,
        val target: ApiConfig.RequestTarget,
        val headers: Map<String, String> = emptyMap()
    )

    data class ProbeSnapshot(
        val status: String,
        val targetLabel: String,
        val httpCode: Int? = null,
        val message: String = ""
    )

    private val probeClient: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .connectTimeout(PROBE_TIMEOUT_SECONDS, TimeUnit.SECONDS)
            .readTimeout(PROBE_TIMEOUT_SECONDS, TimeUnit.SECONDS)
            .writeTimeout(PROBE_TIMEOUT_SECONDS, TimeUnit.SECONDS)
            .callTimeout(PROBE_TIMEOUT_SECONDS, TimeUnit.SECONDS)
            .build()
    }

    @Volatile
    private var lastProbeSnapshot: ProbeSnapshot = ProbeSnapshot(
        status = "NOT_RUN",
        targetLabel = "-"
    )

    suspend fun confirmExternalReachability(): ApiResult<Unit> = withContext(Dispatchers.IO) {
        val targets = buildProbeTargets()
        var lastFailure: String? = null
        lastProbeSnapshot = ProbeSnapshot(status = "RUNNING", targetLabel = "-")
        repeat(PROBE_ATTEMPTS) { attempt ->
            for (target in targets) {
                val request = Request.Builder()
                    .url(ApiConfig.buildApiUrl(target.target))
                    .headers(buildHeaders(target.headers))
                    .head()
                    .build()
                runCatching {
                    probeClient.newCall(request).execute().use { response ->
                        val code = response.code
                        if (isReachableHttpCode(code)) {
                            lastProbeSnapshot = ProbeSnapshot(
                                status = "SUCCESS",
                                targetLabel = target.label,
                                httpCode = code,
                                message = "attempt=${attempt + 1}"
                            )
                            Log.i(TAG, "external probe ok: target=${target.label} code=$code attempt=${attempt + 1}")
                            return@withContext ApiResult.Success(
                                data = Unit,
                                code = code,
                                headers = response.headers.toSimpleMap()
                            )
                        }
                        lastFailure = "probe ${target.label} returned HTTP $code"
                        lastProbeSnapshot = ProbeSnapshot(
                            status = "HTTP_FAILURE",
                            targetLabel = target.label,
                            httpCode = code,
                            message = lastFailure.orEmpty()
                        )
                    }
                }.onFailure { error ->
                    lastFailure = "probe ${target.label} failed: ${error.message.orEmpty().ifBlank { error::class.java.simpleName }}"
                    lastProbeSnapshot = ProbeSnapshot(
                        status = "EXCEPTION",
                        targetLabel = target.label,
                        message = lastFailure.orEmpty()
                    )
                    Log.w(TAG, lastFailure ?: "probe failed", error)
                }
            }
            if (attempt < PROBE_ATTEMPTS - 1) {
                delay(PROBE_DELAY_MS)
            }
        }
        lastProbeSnapshot = ProbeSnapshot(
            status = "FAILED",
            targetLabel = lastProbeSnapshot.targetLabel,
            httpCode = lastProbeSnapshot.httpCode,
            message = lastFailure ?: "External dataplane probe failed"
        )
        ApiResult.Failure(
            message = lastFailure ?: "External dataplane probe failed"
        )
    }

    fun lastProbeSnapshot(): ProbeSnapshot = lastProbeSnapshot

    internal fun buildProbeTargets(
        remoteBaseUrl: String = ApiConfig.getRemoteBaseUrl(),
        authHeaders: Map<String, String> = buildAuthorizationHeaders()
    ): List<ProbeTarget> {
        val targets = mutableListOf<ProbeTarget>()
        if (authHeaders.isNotEmpty()) {
            targets += ProbeTarget(
                label = "heartbeat",
                target = ApiConfig.RequestTarget(
                    baseUrl = remoteBaseUrl,
                    normalizedPath = ApiConfig.normalizeApiPath("/heartbeat"),
                    useHostApiSecret = false
                ),
                headers = authHeaders
            )
        }
        targets += ProbeTarget(
            label = "root",
            target = ApiConfig.RequestTarget(
                baseUrl = remoteBaseUrl,
                normalizedPath = "/",
                useHostApiSecret = false
            )
        )
        return targets
    }

    internal fun isReachableHttpCode(code: Int): Boolean = code in 100..599

    private fun buildHeaders(headers: Map<String, String>): Headers {
        if (headers.isEmpty()) {
            return Headers.Builder().build()
        }
        return Headers.headersOf(*headers.flatMap { listOf(it.key, it.value) }.toTypedArray())
    }

    private fun Headers.toSimpleMap(): Map<String, String> {
        return names().associateWith { name -> values(name).joinToString(separator = "; ") }
    }
}
