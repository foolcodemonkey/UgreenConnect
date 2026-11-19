package com.oceanbluecloud.ugreenconnect.runtime

import android.content.Context
import android.util.Log
import java.io.File

object UgreenConnectHostLog {

    private const val TAG = "UgreenConnectHostLog"

    private val logFileNames = listOf(
        "host.log",
        "core.log"
    )

    fun dumpRecentLogs(context: Context, maxLines: Int = 40) {
        val logDir = File(context.filesDir, "ugreenconnect/log")
        if (!logDir.isDirectory) {
            Log.w(TAG, "log dir missing: ${logDir.absolutePath}")
            return
        }
        logDir.listFiles()
            ?.filter { it.isFile && it.extension == "log" }
            ?.sortedBy { it.name }
            ?.forEach { file ->
                dumpLogFile(file, maxLines)
            }
            ?: logFileNames.forEach { name ->
                dumpLogFile(File(logDir, name), maxLines)
            }
    }

    private fun dumpLogFile(file: File, maxLines: Int) {
        if (!file.isFile) {
            Log.w(TAG, "${file.name} not found at ${file.absolutePath}")
            return
        }
        Log.w(TAG, "----- ${file.name} size=${file.length()} path=${file.absolutePath} -----")
        val lines = runCatching { file.readLines() }.getOrDefault(emptyList())
        val tail = lines.takeLast(maxLines)
        if (tail.isEmpty()) {
            Log.w(TAG, "(empty)")
        } else {
            tail.forEach { line ->
                Log.w(TAG, line)
            }
        }
    }
}
