package com.oceanbluecloud.ugreenconnect.storage

import com.alibaba.fastjson.JSON

object AuthStore {

    private val emailRegex = Regex("[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\\.[A-Za-z]{2,}")

    // 当前是否处于登录状态
    private const val KEY_LOGGED_IN = "auth.logged_in"
    // 登录表单中是否勾选“记住密码”
    private const val KEY_REMEMBER_PASSWORD = "auth.remember_password"
    // 记住的用户名
    private const val KEY_USERNAME = "auth.username"
    // 记住的密码
    private const val KEY_PASSWORD = "auth.password"
    // 账号信息 JSON 缓存
    private const val KEY_ACCOUNT_INFO = "auth.account_info"
    // 用户是否勾选并接受协议
    private const val KEY_AGREEMENT_ACCEPTED = "auth.agreement_accepted"
    // 终端码缓存
    private const val KEY_TERMINAL_CODE = "auth.terminal_code"
    // 应用语言标记（如 zh/en）
    private const val KEY_APP_LANGUAGE_TAG = "app.language_tag"
    // 上次切换语言时间戳（毫秒）
    private const val KEY_LANGUAGE_SWITCH_TIMESTAMP = "app.language_switch_timestamp"
    // 用户是否接受过隐私弹窗
    private const val KEY_PRIVACY_DIALOG_ACCEPTED = "app.privacy_dialog_accepted"

    fun isLoggedIn(): Boolean = MmkvStore.getBoolean(KEY_LOGGED_IN, false)

    fun setLoggedIn(loggedIn: Boolean) {
        MmkvStore.putBoolean(KEY_LOGGED_IN, loggedIn)
    }

    fun shouldRememberPassword(): Boolean {
        return MmkvStore.getBoolean(KEY_REMEMBER_PASSWORD, false)
    }

    fun getRememberedUsername(): String {
        return sanitizeUsername(MmkvStore.getString(KEY_USERNAME).orEmpty())
    }

    fun getRememberedPassword(): String {
        return MmkvStore.getString(KEY_PASSWORD).orEmpty()
    }

    fun isAgreementAccepted(): Boolean {
        return MmkvStore.getBoolean(KEY_AGREEMENT_ACCEPTED, false)
    }

    fun setAgreementAccepted(accepted: Boolean) {
        MmkvStore.putBoolean(KEY_AGREEMENT_ACCEPTED, accepted)
    }

    fun saveAccountInfo(accountJson: String) {
        MmkvStore.putString(KEY_ACCOUNT_INFO, accountJson)
    }

    fun getAccountInfo(): String {
        return MmkvStore.getString(KEY_ACCOUNT_INFO).orEmpty()
    }

    fun saveTerminalCode(terminalCode: String) {
        MmkvStore.putString(KEY_TERMINAL_CODE, terminalCode)
    }

    fun getTerminalCode(): String {
        return MmkvStore.getString(KEY_TERMINAL_CODE).orEmpty()
    }

    fun setAppLanguageTag(tag: String?) {
        if (tag.isNullOrBlank()) {
            MmkvStore.remove(KEY_APP_LANGUAGE_TAG)
        } else {
            MmkvStore.putString(KEY_APP_LANGUAGE_TAG, tag)
        }
    }

    fun getAppLanguageTag(): String {
        return MmkvStore.getString(KEY_APP_LANGUAGE_TAG).orEmpty()
    }

    fun saveLanguageSwitchTimestamp(timestampMillis: Long = System.currentTimeMillis()) {
        MmkvStore.putLong(KEY_LANGUAGE_SWITCH_TIMESTAMP, timestampMillis)
    }

    fun getLanguageSwitchTimestamp(): Long {
        return MmkvStore.getLong(KEY_LANGUAGE_SWITCH_TIMESTAMP, 0L)
    }

    fun hasAcceptedPrivacyDialog(): Boolean {
        return MmkvStore.getBoolean(KEY_PRIVACY_DIALOG_ACCEPTED, false)
    }

    fun setPrivacyDialogAccepted(accepted: Boolean) {
        MmkvStore.putBoolean(KEY_PRIVACY_DIALOG_ACCEPTED, accepted)
    }

    fun getDisplayName(): String {
        val accountJson = getAccountInfo()
        if (accountJson.isBlank()) {
            return getRememberedUsername()
        }
        return runCatching {
            val json = JSON.parseObject(accountJson)
            json.getString("nickname")
                ?: json.getString("nickName")
                ?: json.getString("name")
                ?: json.getString("accountName")
                ?: json.getString("username")
                ?: json.getString("userName")
                ?: json.getString("account")
                ?: getRememberedUsername()
        }.getOrDefault(getRememberedUsername())
    }

    fun saveLoginForm(
        username: String,
        password: String,
        rememberPassword: Boolean
    ) {
        MmkvStore.putBoolean(KEY_REMEMBER_PASSWORD, rememberPassword)
        if (rememberPassword) {
            MmkvStore.putString(KEY_USERNAME, sanitizeUsername(username))
            MmkvStore.putString(KEY_PASSWORD, password)
        } else {
            MmkvStore.remove(KEY_USERNAME)
            MmkvStore.remove(KEY_PASSWORD)
        }
    }

    fun sanitizeUsername(username: String): String {
        val normalized = username.replace("\r\n", "\n").replace('\r', '\n')
        emailRegex.find(normalized)?.value?.let { return it }
        return normalized.lineSequence()
            .map { it.trim() }
            .firstOrNull { it.isNotEmpty() }
            .orEmpty()
    }

    fun logout() {
        setLoggedIn(false)
        MmkvStore.remove(KEY_ACCOUNT_INFO)
    }
}
