package com.oceanbluecloud.ugreenconnect.storage

import android.content.Context
import com.alibaba.fastjson.JSON
import com.tencent.mmkv.MMKV

object MmkvStore {

    @Volatile
    private var defaultKv: MMKV? = null

    fun init(context: Context) {
        if (defaultKv != null) {
            return
        }
        MMKV.initialize(context.applicationContext)
        defaultKv = MMKV.defaultMMKV()
    }

    fun contains(key: String): Boolean = requireKv().containsKey(key)

    fun remove(key: String) {
        requireKv().removeValueForKey(key)
    }

    fun clearAll() {
        requireKv().clearAll()
    }

    fun allKeys(): Array<String>? = requireKv().allKeys()

    fun putString(key: String, value: String?): Boolean = requireKv().encode(key, value)

    fun getString(key: String, defaultValue: String? = null): String? {
        return requireKv().decodeString(key, defaultValue)
    }

    fun putInt(key: String, value: Int): Boolean = requireKv().encode(key, value)

    fun getInt(key: String, defaultValue: Int = 0): Int = requireKv().decodeInt(key, defaultValue)

    fun putLong(key: String, value: Long): Boolean = requireKv().encode(key, value)

    fun getLong(key: String, defaultValue: Long = 0L): Long = requireKv().decodeLong(key, defaultValue)

    fun putBoolean(key: String, value: Boolean): Boolean = requireKv().encode(key, value)

    fun getBoolean(key: String, defaultValue: Boolean = false): Boolean {
        return requireKv().decodeBool(key, defaultValue)
    }

    fun putFloat(key: String, value: Float): Boolean = requireKv().encode(key, value)

    fun getFloat(key: String, defaultValue: Float = 0f): Float {
        return requireKv().decodeFloat(key, defaultValue)
    }

    fun putDouble(key: String, value: Double): Boolean = requireKv().encode(key, value)

    fun getDouble(key: String, defaultValue: Double = 0.0): Double {
        return requireKv().decodeDouble(key, defaultValue)
    }

    fun putStringSet(key: String, value: Set<String>?): Boolean = requireKv().encode(key, value)

    fun getStringSet(key: String, defaultValue: Set<String>? = emptySet()): Set<String>? {
        return requireKv().decodeStringSet(key, defaultValue)
    }

    fun putBytes(key: String, value: ByteArray?): Boolean = requireKv().encode(key, value)

    fun getBytes(key: String, defaultValue: ByteArray? = null): ByteArray? {
        return requireKv().decodeBytes(key, defaultValue)
    }

    fun putObject(key: String, value: Any?): Boolean {
        if (value == null) {
            remove(key)
            return true
        }
        return putString(key, JSON.toJSONString(value))
    }

    inline fun <reified T> getObject(key: String, defaultValue: T? = null): T? {
        val json = getString(key) ?: return defaultValue
        return runCatching {
            JSON.parseObject(json, T::class.java)
        }.getOrDefault(defaultValue)
    }

    private fun requireKv(): MMKV {
        return defaultKv ?: MMKV.defaultMMKV().also {
            defaultKv = it
        }
    }
}
