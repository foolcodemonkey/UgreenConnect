package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import android.content.res.AssetManager
import android.util.Log
import java.io.File
import java.io.FileNotFoundException

object UgreenConnectRuntimeInstaller {

    private const val TAG = "UgreenConnectRuntime"
    private const val ASSET_RUNTIME_ROOT = "ugreenconnect/runtime"
    private const val INSTALL_MARKER = ".runtime-install-complete"

    fun ensureInstalled(context: Context): File {
        val baseDir = File(context.filesDir, "ugreenconnect")
        val runtimeDir = File(baseDir, "runtime")
        val marker = File(baseDir, INSTALL_MARKER)
        if (marker.exists()) {
            return baseDir
        }

        copyAssetPath(context.assets, ASSET_RUNTIME_ROOT, runtimeDir)
        File(baseDir, "log").mkdirs()
        marker.writeText("ok")
        Log.i(TAG, "UgreenConnect runtime config installed at ${runtimeDir.absolutePath}")
        return baseDir
    }

    fun reinstall(context: Context): File {
        val baseDir = File(context.filesDir, "ugreenconnect")
        File(baseDir, "runtime").deleteRecursively()
        File(baseDir, INSTALL_MARKER).delete()
        return ensureInstalled(context)
    }

    /** Refresh runtime configs from assets (e.g. after APK update). */
    fun refreshRuntimeConfig(context: Context) {
        val runtimeDir = File(context.filesDir, "ugreenconnect/runtime")
        runtimeDir.mkdirs()
        copyAssetFile(context, "config.yaml", File(runtimeDir, "config.yaml"))
        copyAssetFile(context, "mqtt-gateway.json", File(runtimeDir, "mqtt-gateway.json"))
    }

    private fun copyAssetFile(context: Context, assetName: String, outFile: File) {
        runCatching {
            context.assets.open("$ASSET_RUNTIME_ROOT/$assetName").use { input ->
                outFile.outputStream().use { output ->
                    input.copyTo(output)
                }
            }
            Log.i(TAG, "Refreshed runtime/$assetName -> ${outFile.absolutePath}")
        }.onFailure { error ->
            Log.w(TAG, "Failed to refresh runtime/$assetName", error)
        }
    }

    private fun copyAssetPath(assetManager: AssetManager, assetPath: String, outFile: File) {
        val children = assetManager.list(assetPath)
        if (children.isNullOrEmpty()) {
            outFile.parentFile?.mkdirs()
            try {
                assetManager.open(assetPath).use { input ->
                    outFile.outputStream().use { output ->
                        input.copyTo(output)
                    }
                }
            } catch (notFound: FileNotFoundException) {
                if (!outFile.exists()) {
                    outFile.mkdirs()
                }
            }
            return
        }

        if (!outFile.exists() && !outFile.mkdirs()) {
            throw IllegalStateException("Failed to create directory: ${outFile.absolutePath}")
        }
        children.forEach { child ->
            copyAssetPath(assetManager, "$assetPath/$child", File(outFile, child))
        }
    }
}
