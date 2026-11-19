package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import android.util.Log
import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.JSONObject
import com.oceanbluecloud.ugreenconnect.BuildConfig
import com.oceanbluecloud.ugreenconnect.network.ApiManager
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.util.concurrent.TimeUnit

/**
 * Logs whether host / core / mqtt health are up, and dumps native file checks + log tails on failure.
 * Filter Logcat with tag: UgreenConnectRuntimeDiag
 */
object UgreenConnectRuntimeDiagnostics {

    private const val TAG = "UgreenConnectRuntimeDiag"
    private const val MQTT_GATEWAY_BASE_URL = "http://127.0.0.1:18092"
    private const val MANIFEST_FILE = "host-runtime.json"

    private val probeClient: OkHttpClient by lazy {
        OkHttpClient.Builder()
            .connectTimeout(3, TimeUnit.SECONDS)
            .readTimeout(3, TimeUnit.SECONDS)
            .build()
    }

    fun logNativePreflight(context: Context) {
        val baseDir = File(context.filesDir, "ugreenconnect")
        val runtimeDir = File(baseDir, "runtime")
        val logDir = File(baseDir, "log")
        Log.i(TAG, "===== native preflight =====")
        Log.i(TAG, "baseDir=${baseDir.absolutePath}")
        Log.i(TAG, "runtimeDir=${runtimeDir.absolutePath}, exists=${runtimeDir.isDirectory}")
        Log.i(TAG, "logDir=${logDir.absolutePath}, exists=${logDir.isDirectory}")
        listOf("config.yaml", "mqtt-gateway.json").forEach { name ->
            val file = File(runtimeDir, name)
            Log.i(
                TAG,
                "runtime/$name: exists=${file.isFile}, size=${file.lengthOrZero()}, path=${file.absolutePath}"
            )
        }
        if (BuildConfig.UGREENCONNECT_ENABLE_NATIVE_RUNTIME) {
            val libDir = context.applicationInfo.nativeLibraryDir.orEmpty()
            logNativeBin("runtime", File(libDir, "libugreenconnect_runtime.so"))
        } else {
            runCatching {
                val bins = UgreenConnectNativeBins.resolve(context)
                logNativeBin("host", bins.host)
                logNativeBin("core", bins.core)
            }.onFailure { error ->
                Log.e(TAG, "native bins check failed: ${error.message}", error)
            }
        }
        logManifestFile(File(runtimeDir, MANIFEST_FILE))
    }

    suspend fun report(context: Context, reason: String = "scheduled") = withContext(Dispatchers.IO) {
        Log.i(TAG, "===== runtime diagnostics ($reason) =====")
        logNativePreflight(context)

        val hostProcessAlive = UgreenConnectHostProcess.isRunning()
        Log.i(TAG, "java host process alive=$hostProcessAlive")

        when (val health = ApiManager.get("/health")) {
            is ApiResult.Success -> {
                lastHostHealthOk = true
                Log.i(TAG, "host /health: OK code=${health.code}")
            }
            is ApiResult.Failure -> {
                lastHostHealthOk = false
                Log.e(
                    TAG,
                    "host /health: FAIL code=${health.code}, message=${health.message}, body=${health.errorBody}"
                )
            }
        }

        when (val hostStatus = ApiManager.get("/host/status")) {
            is ApiResult.Success -> logHostStatusBody("host /host/status", hostStatus.data)
            is ApiResult.Failure -> Log.e(
                TAG,
                "host /host/status: FAIL code=${hostStatus.code}, message=${hostStatus.message}, body=${hostStatus.errorBody}"
            )
        }

        when (val runtimeStatus = ApiManager.get("/runtime/status")) {
            is ApiResult.Success -> logRuntimeStatusBody(runtimeStatus.data)
            is ApiResult.Failure -> Log.e(
                TAG,
                "host /runtime/status: FAIL code=${runtimeStatus.code}, message=${runtimeStatus.message}, body=${runtimeStatus.errorBody}"
            )
        }

        probeMqttGateway()
        logManifestFile(File(context.filesDir, "ugreenconnect/runtime/$MANIFEST_FILE"))
        summarize(context, hostProcessAlive)
        UgreenConnectHostLog.dumpRecentLogs(context, maxLines = 60)
        Log.i(TAG, "===== end diagnostics ($reason) =====")
    }

    private fun summarize(context: Context, hostProcessAlive: Boolean) {
        val manifest = readManifest(File(context.filesDir, "ugreenconnect/runtime/$MANIFEST_FILE"))
        val corePid = manifest?.getIntValue("corePid") ?: 0
        val hostState = manifest?.getString("state").orEmpty()
        val lastError = manifest?.getString("lastError").orEmpty()
        val restartCount = manifest?.getIntValue("restartCount") ?: 0

        val coreOk = corePid > 0
        val mqttOk = lastMqttProbeOk
        val hostApiOk = lastHostHealthOk

        val summary = buildString {
            append("SUMMARY: ")
            append("javaHost=$hostProcessAlive")
            append(", hostApi=$hostApiOk")
            append(", corePid=$corePid")
            append(", coreRunning=$coreOk")
            append(", hostState=$hostState")
            append(", mqttGateway=$mqttOk")
            if (restartCount > 0) append(", coreRestartCount=$restartCount")
            if (lastError.isNotBlank()) append(", lastError=$lastError")
        }

        when {
            !hostProcessAlive -> Log.e(TAG, "$summary -> HOST_PROCESS_NOT_RUNNING (check UgreenConnectHostService / linker64)")
            !hostApiOk -> Log.e(TAG, "$summary -> HOST_API_UNREACHABLE (see host.log tail below)")
            !coreOk -> Log.e(TAG, "$summary -> CORE_NOT_RUNNING (corePid=0, see core.log / host.log)")
            !mqttOk -> Log.w(TAG, "$summary -> MQTT_GATEWAY_DOWN (host may still run; see host.log for mqtt-gateway wakeup)")
            else -> Log.i(TAG, "$summary -> ALL_COMPONENTS_LOOK_OK")
        }
    }

    @Volatile
    private var lastMqttProbeOk: Boolean = false

    @Volatile
    private var lastHostHealthOk: Boolean = false

    private fun probeMqttGateway() {
        val url = "$MQTT_GATEWAY_BASE_URL/healthz"
        runCatching {
            probeClient.newCall(Request.Builder().url(url).get().build()).execute().use { response ->
                val body = response.body?.string().orEmpty()
                lastMqttProbeOk = response.isSuccessful
                if (response.isSuccessful) {
                    Log.i(TAG, "mqtt GET /healthz: OK code=${response.code}, body=${body.take(200)}")
                } else {
                    Log.e(
                        TAG,
                        "mqtt GET /healthz: FAIL code=${response.code}, body=${body.take(200)}"
                    )
                }
            }
        }.onFailure { error ->
            lastMqttProbeOk = false
            Log.e(TAG, "mqtt GET /healthz: ERROR ${error.message} (is mihomo-mqtt-gateway started by host?)", error)
        }
    }

    private fun logHostStatusBody(label: String, body: String?) {
        if (body.isNullOrBlank()) {
            Log.w(TAG, "$label: empty body")
            return
        }
        val root = runCatching { JSON.parseObject(body) }.getOrNull()
        val data = root?.getJSONObject("data")
        if (data == null) {
            Log.w(TAG, "$label: raw=$body")
            return
        }
        Log.i(
            TAG,
            "$label: state=${data.getString("state")}, corePid=${data.getIntValue("corePid")}, " +
                "hostPid=${data.getIntValue("hostPid")}, restartCount=${data.getIntValue("restartCount")}, " +
                "lastError=${data.getString("lastError")}, controller=${data.getString("controllerAddr")}"
        )
    }

    private fun logRuntimeStatusBody(body: String?) {
        if (body.isNullOrBlank()) {
            Log.w(TAG, "host /runtime/status: empty body")
            return
        }
        val root = runCatching { JSON.parseObject(body) }.getOrNull()
        val data = root?.getJSONObject("data")
        if (data == null) {
            Log.w(TAG, "host /runtime/status: raw=$body")
            return
        }
        Log.i(
            TAG,
            "host /runtime/status: hostState=${data.getString("hostState")}, coreState=${data.getString("coreState")}, " +
                "corePid=${data.getIntValue("corePid")}, hostPid=${data.getIntValue("hostPid")}, " +
                "loginState=${data.getBoolean("loginState")}, lastError=${data.getString("lastError")}, " +
                "controller=${data.getString("controller")}"
        )
    }

    private fun logNativeBin(role: String, file: File) {
        val executable = file.canExecute()
        Log.i(
            TAG,
            "bin $role: path=${file.absolutePath}, exists=${file.isFile}, size=${file.lengthOrZero()}, executable=$executable"
        )
    }

    private fun logManifestFile(file: File) {
        if (!file.isFile) {
            Log.w(TAG, "manifest $MANIFEST_FILE: not found at ${file.absolutePath}")
            return
        }
        val json = readManifest(file)
        if (json == null) {
            Log.w(TAG, "manifest $MANIFEST_FILE: unreadable at ${file.absolutePath}")
            return
        }
        Log.i(
            TAG,
            "manifest $MANIFEST_FILE: state=${json.getString("state")}, corePid=${json.getIntValue("corePid")}, " +
                "hostPid=${json.getIntValue("hostPid")}, restartCount=${json.getIntValue("restartCount")}, " +
                "lastError=${json.getString("lastError")}, coreBin=${json.getString("coreBin")}"
        )
    }

    private fun readManifest(file: File): JSONObject? {
        return runCatching {
            JSON.parseObject(file.readText())
        }.getOrNull()
    }

    private fun File.lengthOrZero(): Long = if (isFile) length() else 0L
}
