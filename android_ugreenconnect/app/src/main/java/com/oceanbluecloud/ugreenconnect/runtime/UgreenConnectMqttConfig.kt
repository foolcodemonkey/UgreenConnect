package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import android.util.Log
import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.HostConnectivityProbe
import com.oceanbluecloud.ugreenconnect.service.UgreenConnectVpnService
import java.io.File

object UgreenConnectMqttConfig {

    private const val TAG = "UgreenConnectMqttConfig"

    private const val MQTT_USERNAME = "44e2457f1922d118345d93e45854ce94"
    private const val MQTT_PASSWORD = MQTT_USERNAME
    private const val MQTT_DEVICE_ID = "E123456"

    /** Ensure runtime mqtt-gateway.json has broker credentials (deviceId stays E123456 for MQTT). */
    fun applySessionToRuntimeFile(context: Context): Boolean {
        val configFile = File(context.filesDir, "ugreenconnect/runtime/mqtt-gateway.json")
        if (!configFile.isFile) {
            Log.w(TAG, "Skip mqtt config patch: ${configFile.absolutePath} missing")
            return false
        }

        val root = runCatching {
            JSON.parseObject(configFile.readText())
        }.getOrElse { error ->
            Log.e(TAG, "Failed to parse mqtt-gateway.json", error)
            return false
        } ?: return false

        var changed = false
        if (root.getString("username").orEmpty().trim() != MQTT_USERNAME) {
            root["username"] = MQTT_USERNAME
            changed = true
        }
        if (root.getString("password").orEmpty().trim() != MQTT_PASSWORD) {
            root["password"] = MQTT_PASSWORD
            changed = true
        }
        if (root.getString("deviceId").orEmpty().trim() != MQTT_DEVICE_ID) {
            root["deviceId"] = MQTT_DEVICE_ID
            changed = true
        }

        if (!changed) {
            return false
        }

        configFile.writeText(JSON.toJSONString(root, true))
        Log.i(
            TAG,
            "mqtt-gateway.json updated: deviceId=$MQTT_DEVICE_ID, username=${MQTT_USERNAME.take(8)}..."
        )
        return true
    }

    fun restartHostIfNeeded(context: Context) {
        if (!applySessionToRuntimeFile(context)) {
            return
        }
        runCatching {
            UgreenConnectVpnService.restartRuntimeProcess(context)
            HostConnectivityProbe.reportNow(context, reason = "after_mqtt_config_restart")
        }.onFailure { error ->
            Log.e(TAG, "Failed to restart host after mqtt config patch", error)
            UgreenConnectHostLog.dumpRecentLogs(context)
        }
    }
}
