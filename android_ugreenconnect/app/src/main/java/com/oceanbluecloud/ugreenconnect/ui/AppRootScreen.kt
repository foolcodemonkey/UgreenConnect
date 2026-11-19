package com.oceanbluecloud.ugreenconnect.ui

import android.app.Activity
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.os.SystemClock
import android.util.Log
import androidx.appcompat.app.AppCompatDelegate
import androidx.core.os.LocaleListCompat
import androidx.compose.foundation.Image
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.width
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.oceanbluecloud.ugreenconnect.R
import com.oceanbluecloud.ugreenconnect.network.ApiResult
import com.oceanbluecloud.ugreenconnect.network.isRemoteVersionNewer
import com.oceanbluecloud.ugreenconnect.network.parseLatestVersionString
import com.oceanbluecloud.ugreenconnect.network.api.HeartbeatManager
import com.oceanbluecloud.ugreenconnect.network.api.HeartbeatEvent
import com.oceanbluecloud.ugreenconnect.runtime.android.AndroidConnectionManager
import com.oceanbluecloud.ugreenconnect.runtime.android.AndroidHostAuth
import com.oceanbluecloud.ugreenconnect.runtime.android.BackendResult
import com.oceanbluecloud.ugreenconnect.runtime.android.RuntimeReadyState
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn
import com.oceanbluecloud.ugreenconnect.vpn.UgreenConnectVpn.findActivity
import com.oceanbluecloud.ugreenconnect.network.api.VersionApi
import com.oceanbluecloud.ugreenconnect.storage.AuthStore
import com.oceanbluecloud.ugreenconnect.ui.common.AppToastType
import com.oceanbluecloud.ugreenconnect.ui.common.showAppToast
import com.oceanbluecloud.ugreenconnect.ui.login.LoginScreen
import com.oceanbluecloud.ugreenconnect.ui.login.PrivacyAgreementDialog
import com.oceanbluecloud.ugreenconnect.ui.main.MainHomeScreen
import com.oceanbluecloud.ugreenconnect.ui.setting.SettingScreen
import com.oceanbluecloud.ugreenconnect.ui.splash.SplashScreen
import androidx.compose.material3.Text
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import java.util.Locale

private val BottomBarPadding = 108.dp
private val BottomBarInactiveColor = Color(0xFF8EC4FF)
private val BottomBarActiveColor = Color(0xFF20A8FF)
private const val SPLASH_DURATION_MILLIS = 500L
private const val APP_ROOT_TAG = "AppRootScreen"
private const val LOGIN_TIMEOUT_MILLIS = 15_000L
private const val VERSION_CHECK_THROTTLE_MS = 10_000L
private const val LANGUAGE_SWITCH_THROTTLE_MS = 5_000L
private const val LANG_TAG_ZH = "zh"
private const val LANG_TAG_EN = "en"

internal data class LogoutCleanupResult(
    val logoutResult: BackendResult,
    val cleanupWarning: String?
)

internal suspend fun cleanupThenHostLogout(
    context: Context,
    cleanup: suspend (Context) -> String? = { AndroidConnectionManager.cleanupAfterLogout(it) },
    logout: suspend () -> BackendResult = { AndroidHostAuth.logout() }
): LogoutCleanupResult {
    val cleanupWarning = cleanup(context)
    return LogoutCleanupResult(
        logoutResult = logout(),
        cleanupWarning = cleanupWarning
    )
}

private fun getInstalledVersionName(context: Context): String {
    return runCatching {
        val packageManager = context.packageManager
        val packageName = context.packageName
        val packageInfo = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            packageManager.getPackageInfo(
                packageName,
                PackageManager.PackageInfoFlags.of(0)
            )
        } else {
            @Suppress("DEPRECATION")
            packageManager.getPackageInfo(packageName, 0)
        }
        packageInfo.versionName ?: "1.0.0"
    }.getOrDefault("1.0.0")
}

private fun isSystemChinese(context: Context): Boolean {
    val locale = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
        context.resources.configuration.locales.get(0)
    } else {
        @Suppress("DEPRECATION")
        context.resources.configuration.locale
    }
    return locale?.language?.startsWith("zh", ignoreCase = true) == true
}

private fun resolveInitialUseChinese(context: Context): Boolean {
    val storedTag = AuthStore.getAppLanguageTag()
    if (storedTag.isNotBlank()) {
        return storedTag.startsWith("zh", ignoreCase = true)
    }
    return isSystemChinese(context)
}

private fun applyAppLanguage(
    useChinese: Boolean
) {
    val languageTag = if (useChinese) LANG_TAG_ZH else LANG_TAG_EN
    AuthStore.setAppLanguageTag(languageTag)
    AppCompatDelegate.setApplicationLocales(LocaleListCompat.forLanguageTags(languageTag))
}

private fun currentLanguageTag(): String {
    val appLocales = AppCompatDelegate.getApplicationLocales()
    if (!appLocales.isEmpty) {
        val appLocale = appLocales[0] ?: Locale.getDefault()
        return appLocale.language.lowercase(Locale.US)
    }
    return Locale.getDefault().language.lowercase(Locale.US)
}

@Composable
fun AppRootScreen() {
    var currentScreen by rememberSaveable {
        mutableStateOf(AppScreen.Login)
    }
    var showSplash by rememberSaveable { mutableStateOf(true) }
    var agreementAccepted by rememberSaveable { mutableStateOf(AuthStore.isAgreementAccepted()) }
    var showPrivacyDialog by rememberSaveable { mutableStateOf(!AuthStore.hasAcceptedPrivacyDialog()) }
    val hintClickConnect = stringResource(R.string.hint_click_connect)
    val hintConnecting = stringResource(R.string.hint_connecting)
    val hintConnectFailed = stringResource(R.string.hint_connect_failed)
    val hintVpnPermissionDenied = stringResource(R.string.hint_vpn_permission_denied)
    val hintVpnTunnelFailed = stringResource(R.string.hint_vpn_tunnel_failed)
    val hintConnectSuccessDataplane = stringResource(R.string.hint_connect_success_dataplane)
    val hintTunFdSendFailed = stringResource(R.string.hint_tun_fd_send_failed)
    val hintTunAttachFailed = stringResource(R.string.hint_tun_attach_failed)
    val hintTokenRefreshFailed = stringResource(R.string.hint_token_refresh_failed)
    val loginButtonLoading = stringResource(R.string.login_button_loading)
    val loginButton = stringResource(R.string.login_button)
    val loginTimeout = stringResource(R.string.login_timeout)
    val loginFailedRetry = stringResource(R.string.login_failed_retry)
    val logoutButton = stringResource(R.string.logout_button)
    val versionChecking = stringResource(R.string.version_checking)
    val versionLatest = stringResource(R.string.version_latest)
    val versionUpdateAction = stringResource(R.string.version_update_action)
    val versionThrottleTip = stringResource(R.string.version_throttle_tip)
    val versionCheckFailed = stringResource(R.string.version_check_failed)
    val languageSwitchThrottleTip = stringResource(R.string.language_switch_throttle_tip)
    val sessionExpiredMessage = stringResource(R.string.session_expired_message)

    val context = LocalContext.current
    val runtimeReadyState by AndroidConnectionManager.runtimeReadyState.collectAsState()
    val runtimeReadyMessage by AndroidConnectionManager.runtimeReadyMessage.collectAsState()
    var terminalHint by rememberSaveable { mutableStateOf(hintClickConnect) }
    var terminalRequesting by rememberSaveable { mutableStateOf(false) }
    /** 仅数据面就绪（TUN attach 成功）时为 true；控制面 CONNECTED 但 VPN 失败时不算「已连接」。 */
    var terminalDataplaneReady by rememberSaveable { mutableStateOf(false) }
    val hintDisconnecting = stringResource(R.string.hint_disconnecting)
    val hintDisconnected = stringResource(R.string.hint_disconnected)
    val hintDisconnectFailed = stringResource(R.string.hint_disconnect_failed)
    var installedVersion by rememberSaveable { mutableStateOf("") }
    var versionStatusText by rememberSaveable { mutableStateOf("") }
    var versionActionText by rememberSaveable { mutableStateOf("") }
    var versionRequesting by rememberSaveable { mutableStateOf(false) }
    val versionCheckCooldownUntilElapsed = remember { mutableLongStateOf(0L) }
    var loginRequesting by rememberSaveable { mutableStateOf(false) }
    var accountDisplayName by rememberSaveable { mutableStateOf(AuthStore.getDisplayName()) }
    var useChinese by rememberSaveable { mutableStateOf(resolveInitialUseChinese(context)) }
    var logoutRequesting by rememberSaveable { mutableStateOf(false) }
    var quitAppRequesting by rememberSaveable { mutableStateOf(false) }
    val connectionMessages = AndroidConnectionManager.Messages(
        connectFailed = hintConnectFailed,
        vpnPermissionDenied = hintVpnPermissionDenied,
        vpnTunnelFailed = hintVpnTunnelFailed,
        connectSuccessDataplane = hintConnectSuccessDataplane,
        tunFdSendFailed = hintTunFdSendFailed,
        tunAttachFailed = hintTunAttachFailed,
        tokenRefreshFailed = hintTokenRefreshFailed,
        disconnectFailed = hintDisconnectFailed,
        disconnected = hintDisconnected
    )
    val coroutineScope = rememberCoroutineScope()
    val navigateToLogin: () -> Unit = {
        UgreenConnectVpn.stop(context)
        HeartbeatManager.stop()
        AuthStore.logout()
        com.oceanbluecloud.ugreenconnect.network.ApiManager.clearCommonHeader("Authorization")
        currentScreen = AppScreen.Login
        terminalHint = hintClickConnect
        terminalDataplaneReady = false
        accountDisplayName = AuthStore.getDisplayName()
        logoutRequesting = false
        loginRequesting = false
    }

    // 应用启动时，检查并应用语言设置，获取已安装版本信息，并显示欢迎界面。
    LaunchedEffect(Unit) {
        val expectedTag = if (useChinese) LANG_TAG_ZH else LANG_TAG_EN
        val currentTag = currentLanguageTag()
        if (!currentTag.startsWith(expectedTag, ignoreCase = true)) {
            applyAppLanguage(useChinese)
            return@LaunchedEffect
        }

        val name = getInstalledVersionName(context)
        if (installedVersion.isBlank()) {
            installedVersion = name
        }
        if (versionStatusText.isBlank()) {
            versionStatusText = context.getString(R.string.version_current_format, name)
        }
    }

    // 显示欢迎界面一段时间，并在用户同意隐私政策后，进入登录界面。同时根据登录状态控制心跳机制的启动和停止。
    LaunchedEffect(showSplash) {
        if (!showSplash) {
            return@LaunchedEffect
        }
        delay(SPLASH_DURATION_MILLIS)
        showSplash = false
    }

    // MMKV 仍登录但 Compose 状态被系统回收时，避免误回到登录页。
    LaunchedEffect(showSplash) {
        if (!showSplash && AuthStore.isLoggedIn() && currentScreen == AppScreen.Login) {
            currentScreen = AppScreen.Network
        }
    }

    // 进程重建后：仅当 Host 已连接且 VPN TUN 仍在时，才恢复「再点断开」。
    LaunchedEffect(currentScreen) {
        if (currentScreen != AppScreen.Network) {
            return@LaunchedEffect
        }
        val snapshot = AndroidConnectionManager.restore(context)
        terminalDataplaneReady = snapshot.dataplaneReady
        Log.i(
            APP_ROOT_TAG,
            "restore network page: ${snapshot.backendSummary}, terminalDataplaneReady=$terminalDataplaneReady"
        )
    }

    // 当欢迎界面结束且用户已登录时，启动心跳机制以保持会话活跃；否则停止心跳机制。
    LaunchedEffect(showSplash, currentScreen) {
        if (!showSplash && currentScreen != AppScreen.Login && AuthStore.isLoggedIn()) {
            HeartbeatManager.start()
        } else {
            HeartbeatManager.stop()
        }
    }

    // 订阅心跳事件，当会话无效时，自动登出并返回登录界面，同时显示提示信息。
    LaunchedEffect(Unit) {
        // 这里使用collectLatest是为了确保在收到新的心跳事件时，能够取消之前的处理逻辑，避免出现重复的提示或导航行为。
        HeartbeatManager.events.collectLatest { event ->
            when (event) {
                is HeartbeatEvent.SessionInvalid -> {
                    navigateToLogin()
                    showAppToast(
                        context = context,
                        message = event.message.ifBlank { sessionExpiredMessage },
                        type = AppToastType.Warning
                    )
                }
            }
        }
    }

    Box(modifier = Modifier.fillMaxSize()) {
        when {
            showSplash -> SplashScreen()

            currentScreen == AppScreen.Login -> LoginScreen(
                initialAccount = AuthStore.getRememberedUsername(),
                initialPassword = AuthStore.getRememberedPassword(),
                initialRememberPassword = AuthStore.shouldRememberPassword(),
                initialAgreementAccepted = agreementAccepted,
                isLoggingIn = loginRequesting || runtimeReadyState != RuntimeReadyState.READY,
                loginButtonText = when {
                    loginRequesting -> loginButtonLoading
                    runtimeReadyState == RuntimeReadyState.FAILED -> runtimeReadyMessage.ifBlank { "Runtime 初始化失败" }
                    runtimeReadyState == RuntimeReadyState.INITIALIZING -> loginButtonLoading
                    else -> loginButton
                },
                onAgreementCheckedChange = {
                    agreementAccepted = it
                    AuthStore.setAgreementAccepted(it)
                },
                onLoginClick = { account, password, rememberPassword ->
                    if (loginRequesting) {
                        return@LoginScreen
                    }
                    coroutineScope.launch {
                        if (runtimeReadyState != RuntimeReadyState.READY) {
                            showAppToast(
                                context = context,
                                message = runtimeReadyMessage.ifBlank { "Runtime 初始化中" },
                                type = AppToastType.Warning
                            )
                            return@launch
                        }
                        loginRequesting = true
                        val runtimeReady = AndroidConnectionManager.ensureRuntimeReady(context)
                        if (!runtimeReady.success) {
                            showAppToast(
                                context = context,
                                message = runtimeReady.message.ifBlank { "Runtime 初始化失败" },
                                type = AppToastType.Warning
                            )
                            loginRequesting = false
                            return@launch
                        }
                        val result = withTimeoutOrNull(LOGIN_TIMEOUT_MILLIS) {
                            AndroidHostAuth.login(
                                context = context,
                                username = account,
                                password = password
                            )
                        } ?: BackendResult.failure(message = loginTimeout)

                        if (result.success) {
                            AuthStore.saveLoginForm(
                                username = account,
                                password = password,
                                rememberPassword = rememberPassword
                            )
                            val bootstrap = AndroidConnectionManager.afterLogin(context)
                            if (bootstrap.message.isNotBlank()) {
                                Log.w(
                                    APP_ROOT_TAG,
                                    "Runtime bootstrap after login warning: ${bootstrap.message}"
                                )
                            }
                            currentScreen = AppScreen.Network
                            loginRequesting = false
                            accountDisplayName = account
                            val accountResult = AndroidHostAuth.getAccount()
                            accountDisplayName = if (accountResult.success) {
                                AuthStore.getDisplayName()
                            } else {
                                account
                            }
                            return@launch
                        } else {
                            Log.w(
                                APP_ROOT_TAG,
                                "native host login failed: code=${result.code}, message=${result.message}"
                            )
                            showAppToast(
                                context = context,
                                message = result.message.ifBlank { loginFailedRetry },
                                type = AppToastType.Warning
                            )
                        }
                        loginRequesting = false
                    }
                }
            )

            currentScreen == AppScreen.Network -> MainHomeScreen(
                contentBottomPadding = BottomBarPadding,
                connectHint = terminalHint,
                isConnecting = terminalRequesting,
                onConnectClick = {
                    if (terminalRequesting) {
                        return@MainHomeScreen
                    }
                    coroutineScope.launch {
                        try {
                        if (terminalDataplaneReady) {
                            terminalRequesting = true
                            terminalHint = hintDisconnecting
                            val result = AndroidConnectionManager.disconnectSession(
                                context = context,
                                messages = connectionMessages
                            )
                            terminalHint = result.message
                            terminalDataplaneReady = result.dataplaneReady
                            return@launch
                        }

                        terminalRequesting = true
                        terminalHint = hintConnecting

                        val activity = context.findActivity()
                        if (activity == null) {
                            terminalHint = hintVpnPermissionDenied
                            terminalRequesting = false
                            return@launch
                        }
                        val result = AndroidConnectionManager.connect(
                            activity = activity,
                            messages = connectionMessages
                        )
                        terminalHint = result.message
                        terminalDataplaneReady = result.dataplaneReady
                        } finally {
                            terminalRequesting = false
                        }
                    }
                }
            )

            else -> SettingScreen(
                userName = accountDisplayName,
                versionStatusText = versionStatusText,
                updateActionText = versionActionText,
                isUpdating = versionRequesting,
                useChinese = useChinese,
                logoutButtonText = logoutButton,
                isLoggingOut = logoutRequesting,
                contentBottomPadding = BottomBarPadding,
                onVersionUpdateClick = {
                    if (versionRequesting) {
                        return@SettingScreen
                    }
                    val now = SystemClock.elapsedRealtime()
                    if (now < versionCheckCooldownUntilElapsed.longValue) {
                        showAppToast(
                            context = context,
                            message = versionThrottleTip,
                            type = AppToastType.Warning
                        )
                        return@SettingScreen
                    }
                    coroutineScope.launch {
                        versionRequesting = true
                        versionStatusText = versionChecking
                        versionActionText = ""
                        when (val result = VersionApi.getLatestVersion()) {
                            is ApiResult.Success -> {
                                val latest = parseLatestVersionString(result.data).orEmpty()
                                val local = installedVersion.ifBlank {
                                    getInstalledVersionName(context).also { installedVersion = it }
                                }
                                if (latest.isBlank()) {
                                    versionStatusText = versionLatest
                                    versionActionText = ""
                                } else if (isRemoteVersionNewer(local, latest)) {
                                    versionStatusText = context.getString(R.string.version_found_format, latest)
                                    versionActionText = versionUpdateAction
                                } else {
                                    versionStatusText = versionLatest
                                    versionActionText = ""
                                }
                            }

                            is ApiResult.Failure -> {
                                versionStatusText = context.getString(
                                    R.string.version_check_failed_current_format,
                                    installedVersion.ifBlank { getInstalledVersionName(context) }
                                )
                                versionActionText = ""
                                showAppToast(
                                    context = context,
                                    message = result.message.ifBlank { versionCheckFailed },
                                    type = AppToastType.Warning
                                )
                            }
                        }
                        versionRequesting = false
                        versionCheckCooldownUntilElapsed.longValue =
                            SystemClock.elapsedRealtime() + VERSION_CHECK_THROTTLE_MS
                    }
                },
                onLanguageCheckedChange = { checked ->
                    if (checked == useChinese) {
                        return@SettingScreen
                    }
                    val now = System.currentTimeMillis()
                    val lastSwitchTs = AuthStore.getLanguageSwitchTimestamp()
                    if (now - lastSwitchTs < LANGUAGE_SWITCH_THROTTLE_MS) {
                        showAppToast(
                            context = context,
                            message = languageSwitchThrottleTip,
                            type = AppToastType.Warning
                        )
                        return@SettingScreen
                    }
                    useChinese = checked
                    AuthStore.saveLanguageSwitchTimestamp(now)
                    applyAppLanguage(checked)
                },
                onLogoutClick = {
                    if (logoutRequesting) {
                        return@SettingScreen
                    }
                    coroutineScope.launch {
                        logoutRequesting = true
                        HeartbeatManager.stop()
                        val logoutFlow = cleanupThenHostLogout(context)
                        val cleanupWarning = logoutFlow.cleanupWarning
                        val logoutResult = logoutFlow.logoutResult
                        if (!logoutResult.success) {
                            logoutRequesting = false
                            showAppToast(
                                context = context,
                                message = logoutResult.message.ifBlank { "退出登录失败" },
                                type = AppToastType.Warning
                            )
                            if (!cleanupWarning.isNullOrBlank()) {
                                showAppToast(
                                    context = context,
                                    message = "后台清理未完全成功：$cleanupWarning",
                                    type = AppToastType.Warning
                                )
                            }
                            return@launch
                        }
                        navigateToLogin()
                        if (!cleanupWarning.isNullOrBlank()) {
                            showAppToast(
                                context = context,
                                message = "已退出登录，但后台清理未完全成功：$cleanupWarning",
                                type = AppToastType.Warning
                            )
                        }
                    }
                },
                onQuitAppClick = {
                    if (quitAppRequesting) {
                        return@SettingScreen
                    }
                    coroutineScope.launch {
                        quitAppRequesting = true
                        try {
                            HeartbeatManager.stop()
                            AndroidConnectionManager.cleanupAfterLogout(context)?.let { cleanupWarning ->
                                Log.w(APP_ROOT_TAG, "Quit app cleanup warning: $cleanupWarning")
                            }
                            val logoutResult = withTimeoutOrNull(LOGIN_TIMEOUT_MILLIS) {
                                AndroidHostAuth.logout()
                            }
                            if (logoutResult == null) {
                                Log.w(APP_ROOT_TAG, "Quit app logout request timed out")
                            } else if (!logoutResult.success) {
                                Log.w(
                                    APP_ROOT_TAG,
                                    "Quit app logout request failed: ${logoutResult.message}"
                                )
                            }
                            AuthStore.logout()
                            com.oceanbluecloud.ugreenconnect.network.ApiManager.clearCommonHeader("Authorization")
                            AndroidConnectionManager.shutdownRuntime(context)
                        } finally {
                            (context as? Activity)?.finishAffinity()
                        }
                    }
                }
            )
        }

        if (!showSplash && currentScreen == AppScreen.Login && showPrivacyDialog) {
            PrivacyAgreementDialog(
                onDisagree = {
                    (context as? Activity)?.finishAffinity()
                },
                onAgree = {
                    showPrivacyDialog = false
                    agreementAccepted = true
                    AuthStore.setPrivacyDialogAccepted(true)
                    AuthStore.setAgreementAccepted(true)
                }
            )
        }

        if (!showSplash && currentScreen != AppScreen.Login) {
            AppBottomMenu(
                currentScreen = currentScreen,
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .navigationBarsPadding()
                    .padding(horizontal = 30.dp, vertical = 28.dp),
                onNetworkClick = { currentScreen = AppScreen.Network },
                onSettingClick = { currentScreen = AppScreen.Setting }
            )
        }
    }
}

private enum class AppScreen {
    Login,
    Network,
    Setting
}

@Composable
private fun AppBottomMenu(
    currentScreen: AppScreen,
    onNetworkClick: () -> Unit,
    onSettingClick: () -> Unit,
    modifier: Modifier = Modifier
) {
    Row(
        modifier = modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceAround,
        verticalAlignment = Alignment.CenterVertically
    ) {
        AppBottomMenuItem(
            iconRes = if (currentScreen == AppScreen.Network) {
                R.mipmap.icon_main_menu_network_visiable
            } else {
                R.mipmap.icon_main_menu_network_invisiable
            },
            label = stringResource(R.string.nav_network),
            labelColor = if (currentScreen == AppScreen.Network) {
                BottomBarActiveColor
            } else {
                BottomBarInactiveColor
            },
            onClick = onNetworkClick
        )

        AppBottomMenuItem(
            iconRes = if (currentScreen == AppScreen.Setting) {
                R.mipmap.icon_main_menu_setting_visiable
            } else {
                R.mipmap.icon_main_menu_setting_invisiable
            },
            label = stringResource(R.string.nav_settings),
            labelColor = if (currentScreen == AppScreen.Setting) {
                BottomBarActiveColor
            } else {
                BottomBarInactiveColor
            },
            onClick = onSettingClick
        )
    }
}

@Composable
private fun AppBottomMenuItem(
    iconRes: Int,
    label: String,
    labelColor: Color,
    onClick: () -> Unit
) {
    Column(
        modifier = Modifier
            .sizeIn(minWidth = 72.dp, minHeight = 52.dp)
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally
    ) {
        Image(
            painter = painterResource(id = iconRes),
            contentDescription = label,
            modifier = Modifier.size(28.dp),
            contentScale = ContentScale.Fit
        )
        Spacer(modifier = Modifier.size(4.dp))
        Text(
            text = label,
            color = labelColor,
            fontSize = 12.sp
        )
    }
}
