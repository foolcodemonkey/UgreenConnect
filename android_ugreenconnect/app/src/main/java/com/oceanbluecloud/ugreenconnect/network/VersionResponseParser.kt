package com.oceanbluecloud.ugreenconnect.network

import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.JSONObject

/**
 * 从版本接口返回体中解析「最新版本号」字符串（兼容多种 data 形态）。
 */
fun parseLatestVersionString(body: String): String? {
    val envelope = parseApiEnvelope(body)
    if (envelope != null && envelope.isSuccess()) {
        val fromEnvelope = when (val data = envelope.data) {
            is String -> data.trim().takeIf { it.isNotBlank() }
            is JSONObject -> extractVersionFromJson(data)
            else -> envelope.dataAsString()?.trim()?.takeIf { it.isNotBlank() }
        }
        if (!fromEnvelope.isNullOrBlank()) {
            return fromEnvelope
        }
    }
    return runCatching {
        val obj = JSON.parseObject(body)
        extractVersionFromJson(obj)
    }.getOrNull()
}

private fun extractVersionFromJson(obj: JSONObject): String? {
    val keys = listOf(
        "version",
        "latestVersion",
        "latest_version",
        "versionName",
        "version_name",
        "ver",
        "clientVersion",
        "client_version"
    )
    for (key in keys) {
        val v = obj.getString(key)?.trim()
        if (!v.isNullOrBlank()) {
            return v
        }
    }
    return null
}

/**
 * 语义化比较版本号。
 * @return 大于 0 表示 [left] 比 [right] 新；0 表示相等；小于 0 表示 [left] 更旧。
 */
fun compareSemanticVersions(left: String, right: String): Int {
    val a = normalizeVersionTokens(left)
    val b = normalizeVersionTokens(right)
    val n = maxOf(a.size, b.size)
    for (i in 0 until n) {
        val da = a.getOrElse(i) { 0 }
        val db = b.getOrElse(i) { 0 }
        if (da != db) {
            return da.compareTo(db)
        }
    }
    return 0
}

private fun normalizeVersionTokens(raw: String): List<Int> {
    val cleaned = raw.trim()
        .removePrefix("V")
        .removePrefix("v")
    if (cleaned.isBlank()) {
        return emptyList()
    }
    val firstSegment = cleaned.split(Regex("[-_\\s+]")).firstOrNull().orEmpty()
    return firstSegment.split('.')
        .mapNotNull { part ->
            part.filter { it.isDigit() }.toIntOrNull()
        }
}

fun isRemoteVersionNewer(installedVersion: String, remoteVersion: String): Boolean {
    if (remoteVersion.isBlank()) {
        return false
    }
    return compareSemanticVersions(remoteVersion, installedVersion) > 0
}
