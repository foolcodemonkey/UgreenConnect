package com.oceanbluecloud.ugreenconnect

import android.app.Application
import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.ApiConfig
import com.oceanbluecloud.ugreenconnect.network.ApiRequestMode
import com.oceanbluecloud.ugreenconnect.runtime.UgreenConnectRuntimeInstaller
import com.oceanbluecloud.ugreenconnect.runtime.android.AndroidConnectionManager
import com.oceanbluecloud.ugreenconnect.storage.MmkvStore

class UgreenConnectApp : Application() {
    companion object {
        private const val TAG = "UgreenConnectApp"
    }

    override fun onCreate() {
        super.onCreate()
        MmkvStore.init(this)
        ApiConfig.init(this)
        UgreenConnectRuntimeInstaller.ensureInstalled(this)
        UgreenConnectRuntimeInstaller.refreshRuntimeConfig(this)
        if (BuildConfig.DEBUG) {
            // Ensure local host routing is used during device debugging.
            ApiConfig.setRequestMode(ApiRequestMode.LOCAL_SHARED_REPLACE)
            ApiConfig.setHostApiSecret("dev-host-secret")
        }
        Log.i(
            TAG,
            "ApiConfig initialized. localBaseUrl=${ApiConfig.getLocalBaseUrl()}, mode=${ApiConfig.getRequestMode().storageValue}, hostSecretLength=${ApiConfig.getHostApiSecret().length}"
        )
        AndroidConnectionManager.preheatRuntimeOnStartup(this)
    }
}
