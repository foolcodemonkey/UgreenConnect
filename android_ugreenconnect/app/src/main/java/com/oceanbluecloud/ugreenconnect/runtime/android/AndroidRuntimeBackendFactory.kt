package com.oceanbluecloud.ugreenconnect.runtime.android

/** Central switch point for Android runtime backend selection. */
internal object AndroidRuntimeBackendFactory {
    fun create(): AndroidRuntimeBackend {
        return NativeAndroidRuntimeBackend()
    }
}
