package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import com.alibaba.fastjson.JSON
import com.oceanbluecloud.ugreenconnect.network.ApiConfig
import java.io.File

object UgreenConnectHostBootstrap {

    data class Bootstrap(
        val coreBin: String,
        val homeDir: String,
        val runtimeDir: String,
        val logDir: String,
        val configPath: String,
        val mqttGatewayConfig: String,
        val hostApiSecret: String,
        val businessApiBaseUrl: String,
        val ctrlApiBaseUrl: String = "http://ctrl.v4.oceanbluecloud.com",
        val controllerType: String,
        val controller: String
    )

    fun build(baseDir: File, bins: UgreenConnectNativeBins.Paths): Bootstrap {
        val runtimeDir = File(baseDir, "runtime")
        val logDir = File(baseDir, "log")
        val controllerSocket = File(runtimeDir, "mihomo-controller.sock")
        logDir.mkdirs()
        return Bootstrap(
            coreBin = bins.core.absolutePath,
            homeDir = runtimeDir.absolutePath,
            runtimeDir = runtimeDir.absolutePath,
            logDir = logDir.absolutePath,
            configPath = File(runtimeDir, "config.yaml").absolutePath,
            mqttGatewayConfig = File(runtimeDir, "mqtt-gateway.json").absolutePath,
            hostApiSecret = ApiConfig.getHostApiSecret(),
            businessApiBaseUrl = ApiConfig.getRemoteBaseUrl(),
            controllerType = "unix",
            controller = controllerSocket.absolutePath
        )
    }

    fun buildJson(baseDir: File, bins: UgreenConnectNativeBins.Paths): String {
        return JSON.toJSONString(build(baseDir, bins))
    }

    fun buildNativeJson(baseDir: File): String {
        val runtimeDir = File(baseDir, "runtime")
        val logDir = File(baseDir, "log")
        val controllerSocket = File(runtimeDir, "mihomo-controller.sock")
        logDir.mkdirs()
        return JSON.toJSONString(
            Bootstrap(
                coreBin = "",
                homeDir = runtimeDir.absolutePath,
                runtimeDir = runtimeDir.absolutePath,
                logDir = logDir.absolutePath,
                configPath = File(runtimeDir, "config.yaml").absolutePath,
                mqttGatewayConfig = File(runtimeDir, "mqtt-gateway.json").absolutePath,
                hostApiSecret = ApiConfig.getHostApiSecret(),
                businessApiBaseUrl = ApiConfig.getRemoteBaseUrl(),
                ctrlApiBaseUrl = "http://ctrl.v4.oceanbluecloud.com",
                controllerType = "unix",
                controller = controllerSocket.absolutePath
            )
        )
    }

    fun write(baseDir: File, bins: UgreenConnectNativeBins.Paths): File {
        val bootstrap = build(baseDir, bins)
        val file = File(baseDir, "host-bootstrap.json")
        file.writeText(JSON.toJSONString(bootstrap))
        return file
    }
}
