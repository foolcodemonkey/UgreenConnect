package com.oceanbluecloud.ugreenconnect

import android.os.Bundle
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.appcompat.app.AppCompatActivity
import com.oceanbluecloud.ugreenconnect.ui.AppRootScreen
import com.oceanbluecloud.ugreenconnect.ui.theme.UgreenConnectTheme
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn

class MainActivity : AppCompatActivity() {

    private val vpnPrepareLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        UgreenConnectVpn.onPrepareResult(result.resultCode)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        setTheme(R.style.Theme_UgreenConnect)
        super.onCreate(savedInstanceState)
        UgreenConnectVpn.bindPrepareLauncher { intent ->
            vpnPrepareLauncher.launch(intent)
        }
        setContent {
            UgreenConnectTheme(
                darkTheme = true,
                dynamicColor = false,
                transparentSystemBars = true
            ) {
                AppRootScreen()
            }
        }
    }
}
