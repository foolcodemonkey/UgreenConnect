package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.ApiConfig
import java.io.File
import java.io.IOException
object UgreenConnectHostProcess {

    private const val TAG = "UgreenConnectHostProcess"

    @Volatile
    private var process: Process? = null

    @Throws(IOException::class)
    fun ensureRunning(context: Context) {
        synchronized(this) {
            if (process?.isAlive == true) {
                return
            }
            UgreenConnectRuntimeDiagnostics.logNativePreflight(context)
            val baseDir = UgreenConnectRuntimeInstaller.ensureInstalled(context)
            val bins = UgreenConnectNativeBins.resolve(context)
            process = startHost(context, baseDir, bins)
            Log.i(TAG, "mihomo-host process started, alive=${process?.isAlive == true}")
        }
    }

    fun isRunning(): Boolean {
        return synchronized(this) {
            process?.isAlive == true
        }
    }

    fun stop() {
        synchronized(this) {
            val current = process
            if (current != null) {
                current.destroy()
                Log.i(TAG, "mihomo-host stopped, exit=${current.waitFor()}")
            }
            process = null
        }
    }

    private fun startHost(context: Context, baseDir: File, bins: UgreenConnectNativeBins.Paths): Process {
        val runtimeDir = File(baseDir, "runtime")
        val logDir = File(baseDir, "log")
        logDir.mkdirs()

        val configFile = File(runtimeDir, "config.yaml")
        val mqttConfigFile = File(runtimeDir, "mqtt-gateway.json")
        val controllerSocket = File(runtimeDir, "mihomo-controller.sock")

        require(configFile.isFile) { "Missing config.yaml at ${configFile.absolutePath}" }
        require(mqttConfigFile.isFile) {
            "Missing mqtt-gateway.json at ${mqttConfigFile.absolutePath}"
        }

        val bootstrapFile = UgreenConnectHostBootstrap.write(baseDir, bins)
        val runtimePath = runtimeDir.absolutePath
        val hostArgs = mutableListOf(
            "-host-api", "127.0.0.1:19090",
            "-home-dir", runtimePath,
            "-runtime-dir", runtimePath,
            "-log-dir", logDir.absolutePath,
            "-config", configFile.absolutePath,
            "-core-bin", bins.core.absolutePath,
            "-parent-pid", android.os.Process.myPid().toString(),
            "-mqtt-gateway-config", mqttConfigFile.absolutePath,
            "-mqtt-gateway-base-url", "http://127.0.0.1:18092",
            "-mqtt-gateway-autostart",
            "-controller-type", "unix",
            "-controller", controllerSocket.absolutePath,
            "-business-api-base-url", ApiConfig.getRemoteBaseUrl(),
            "-ctrl-api-base-url", "http://ctrl.v4.oceanbluecloud.com"
        )

        val hostSecret = ApiConfig.getHostApiSecret().trim()
        if (hostSecret.isNotEmpty()) {
            hostArgs += listOf("-host-api-secret", hostSecret)
        }

        Log.i(
            TAG,
            "Starting mihomo-host from ${bins.host.absolutePath}, bootstrap=${bootstrapFile.absolutePath}, " +
                "core=${bins.core.absolutePath}, mqttConfig=${mqttConfigFile.absolutePath}"
        )
        return startViaLinker(
            bins = bins,
            args = hostArgs,
            workingDir = baseDir,
            bootstrapFile = bootstrapFile,
            runtimeDir = runtimeDir,
            logDir = logDir,
            configFile = configFile,
            mqttConfigFile = mqttConfigFile
        ).also { started ->
            Thread {
                runCatching {
                    val exitCode = started.waitFor()
                    Log.w(TAG, "mihomo-host exited with code=$exitCode")
                    UgreenConnectHostLog.dumpRecentLogs(context, maxLines = 80)
                }.onFailure { error ->
                    Log.e(TAG, "mihomo-host wait failed", error)
                }
            }.apply {
                isDaemon = true
                start()
            }
        }
    }

    private fun startViaLinker(
        bins: UgreenConnectNativeBins.Paths,
        args: List<String>,
        workingDir: File,
        bootstrapFile: File,
        runtimeDir: File,
        logDir: File,
        configFile: File,
        mqttConfigFile: File
    ): Process {
        val linker = File("/system/bin/linker64")
        val command = if (linker.isFile) {
            listOf(linker.absolutePath, bins.host.absolutePath) + args
        } else {
            listOf(bins.host.absolutePath) + args
        }
        return ProcessBuilder(command)
            .directory(workingDir)
            .redirectErrorStream(true)
            .apply {
                environment().putAll(
                    mapOf(
                        "UGREENCONNECT_BOOTSTRAP_FILE" to bootstrapFile.absolutePath,
                        "UGREENCONNECT_CORE_BIN" to bins.core.absolutePath,
                        "UGREENCONNECT_HOME_DIR" to runtimeDir.absolutePath,
                        "UGREENCONNECT_RUNTIME_DIR" to runtimeDir.absolutePath,
                        "UGREENCONNECT_LOG_DIR" to logDir.absolutePath,
                        "UGREENCONNECT_CONFIG_PATH" to configFile.absolutePath,
                        "UGREENCONNECT_MQTT_CONFIG" to mqttConfigFile.absolutePath,
                        "UGREENCONNECT_HOST_API_SECRET" to ApiConfig.getHostApiSecret(),
                        "UGREENCONNECT_BUSINESS_API_BASE_URL" to ApiConfig.getRemoteBaseUrl(),
                        "UGREENCONNECT_CTRL_API_BASE_URL" to "http://ctrl.v4.oceanbluecloud.com",
                        "UGREENCONNECT_VPN_PROTECT_SOCKET" to "ugreenconnect_vpn_protect",
                        "UGREENCONNECT_VPN_OWNER_UID_SOCKET" to "ugreenconnect_vpn_owner_uid",
                        "UGREENCONNECT_EXEC_LOG" to "1"
                    )
                )
            }
            .start()
    }
}
