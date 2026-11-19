package com.oceanbluecloud.ugreenconnect.ui.setting

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Divider
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.tooling.preview.Preview
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.oceanbluecloud.ugreenconnect.R
import com.oceanbluecloud.ugreenconnect.ui.theme.UgreenConnectTheme

private val PanelColor = Color(0x80211F25)
private val DividerColor = Color(0x24FFFFFF)
private val MainTextColor = Color(0xFFF5F5F5)
private val SecondaryTextColor = Color(0xFFCBCBCB)
private val HighlightColor = Color(0xFF20A8FF)
private val BadgeColor = Color(0x2AFFFFFF)
private val LogoutPanelColor = Color(0xA5222124)
private val EmphasisGroupColor = Color(0x1FFFFFFF)

private val NickName = "NICKNAME"
private val Password = "PASSWORD"
private val Language = "LANGUAGE"
private val Version = "VERSION"
private val Agreement = "AGREEMENT"
private val Privacy = "PRIVACY"
private val AboutUS = "ABOUTUS"
private val Customer = "CUSTOMER"

/** 设置页「名称」展示上限（超出则截断，仍配合 Text 省略号适配窄屏） */
private const val MaxDisplayedUserNameChars = 24

private fun clippedDisplayUserName(raw: String): String {
    if (raw.length <= MaxDisplayedUserNameChars) return raw
    return raw.take(MaxDisplayedUserNameChars - 1) + "\u2026"
}

@Composable
fun SettingScreen(
    modifier: Modifier = Modifier,
    userName: String = "",
    versionStatusText: String = "",
    updateActionText: String = "",
    isUpdating: Boolean = false,
    useChinese: Boolean = true,
    logoutButtonText: String = "",
    isLoggingOut: Boolean = false,
    contentBottomPadding: androidx.compose.ui.unit.Dp = 0.dp,
    onPasswordManagerClick: () -> Unit = {},
    onVersionUpdateClick: () -> Unit = {},
    onLanguageCheckedChange: (Boolean) -> Unit = {},
    onUserAgreementClick: () -> Unit = {},
    onPrivacyClick: () -> Unit = {},
    onAboutClick: () -> Unit = {},
    onCustomerServiceClick: () -> Unit = {},
    onLogoutClick: () -> Unit = {},
    onQuitAppClick: () -> Unit = {}
) {
    var showLogoutDialog by rememberSaveable { mutableStateOf(false) }
    val resolvedVersionStatusText = if (versionStatusText.isBlank()) {
        stringResource(R.string.version_current_format, "1.0.0")
    } else {
        versionStatusText
    }
    val resolvedUpdateActionText = if (updateActionText.isBlank()) {
        stringResource(R.string.version_update_action)
    } else {
        updateActionText
    }
    val resolvedLogoutButtonText = if (logoutButtonText.isBlank()) {
        stringResource(R.string.logout_button)
    } else {
        logoutButtonText
    }

    Box(
        modifier = modifier.fillMaxSize()
    ) {
        Image(
            painter = painterResource(id = R.mipmap.icon_app_setting_bg),
            contentDescription = null,
            modifier = Modifier.fillMaxSize(),
            contentScale = ContentScale.Crop
        )

        Column(
            modifier = Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(
                    start = 16.dp,
                    top = 18.dp,
                    end = 16.dp,
                    bottom = contentBottomPadding + 28.dp
                ),
            horizontalAlignment = Alignment.CenterHorizontally
        ) {
            Spacer(modifier = Modifier.height(68.dp))

            Text(
                text = stringResource(R.string.setting_title),
                color = MainTextColor,
                fontSize = 22.sp,
                fontWeight = FontWeight.Bold
            )

            Spacer(modifier = Modifier.height(36.dp))

            SettingGroup(
                backgroundColor = EmphasisGroupColor
            ) {
                SettingValueRow(
                    badgeText = NickName,
                    title = stringResource(R.string.setting_name),
                    trailing = {
                        Text(
                            text = clippedDisplayUserName(userName),
                            color = MainTextColor,
                            fontSize = 16.sp,
                            modifier = Modifier.fillMaxWidth(),
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            softWrap = false,
                            textAlign = TextAlign.End
                        )
                    }
                )
//                GroupDivider()
//                SettingChevronRow(
//                    badgeText = Password,
//                    title = "密码管理",
//                    onClick = onPasswordManagerClick
//                )
                GroupDivider()
                SettingValueRow(
                    badgeText = Language,
                    title = stringResource(R.string.setting_language),
                    trailing = {
                        LanguageSwitch(
                            checked = useChinese,
                            onCheckedChange = onLanguageCheckedChange
                        )
                    }
                )
                GroupDivider()
                SettingVersionRow(
                    versionStatusText = resolvedVersionStatusText,
                    updateActionText = resolvedUpdateActionText,
                    isUpdating = isUpdating,
                    onVersionRowClick = onVersionUpdateClick
                )
            }

            Spacer(modifier = Modifier.height(28.dp))

            SettingGroup(
                backgroundColor = EmphasisGroupColor
            ) {
                SettingChevronRow(
                    badgeText = Agreement,
                    title = stringResource(R.string.setting_user_agreement),
                    onClick = onUserAgreementClick
                )
                GroupDivider()
                SettingChevronRow(
                    badgeText = Privacy,
                    title = stringResource(R.string.setting_privacy_policy),
                    onClick = onPrivacyClick
                )
                GroupDivider()
                SettingChevronRow(
                    badgeText = AboutUS,
                    title = stringResource(R.string.setting_about_us),
                    onClick = onAboutClick
                )
            }

            Spacer(modifier = Modifier.height(28.dp))

            SettingGroup(
                backgroundColor = EmphasisGroupColor
            ) {
                SettingChevronRow(
                    badgeText = Customer,
                    title = stringResource(R.string.setting_customer_service),
                    onClick = onCustomerServiceClick,
                    showDivider = false
                )
            }

            Spacer(modifier = Modifier.height(28.dp))

            LogoutButton(
                text = resolvedLogoutButtonText,
                enabled = !isLoggingOut,
                onClick = { showLogoutDialog = true }
            )

            Spacer(modifier = Modifier.height(12.dp))

            LogoutButton(
                text = stringResource(R.string.quit_app_button),
                enabled = true,
                onClick = onQuitAppClick
            )
        }

        if (showLogoutDialog) {
            LogoutConfirmDialog(
                isConfirmEnabled = !isLoggingOut,
                onDismiss = { showLogoutDialog = false },
                onConfirm = {
                    showLogoutDialog = false
                    onLogoutClick()
                }
            )
        }
    }
}

@Composable
private fun SettingGroup(
    backgroundColor: Color = PanelColor,
    content: @Composable ColumnScope.() -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(
                color = backgroundColor,
                shape = RoundedCornerShape(14.dp)
            )
            .padding(horizontal = 16.dp),
        content = content
    )
}

@Composable
private fun SettingChevronRow(
    badgeText: String,
    title: String,
    onClick: () -> Unit,
    showDivider: Boolean = true
) {
    SettingValueRow(
        badgeText = badgeText,
        title = title,
        modifier = Modifier.clickable(onClick = onClick)
    )
    if (showDivider) {
        GroupDivider()
    }
}

@Composable
private fun SettingValueRow(
    badgeText: String,
    title: String,
    modifier: Modifier = Modifier,
    trailing: @Composable () -> Unit = {
        Image(
            painter = painterResource(id = R.mipmap.icon_setting_right_arrow),
            contentDescription = ""
        )
    }
) {
    val badgeIconRes = when (badgeText) {
        "NICKNAME" -> R.mipmap.icon_setting_nickname
        "PASSWORD" -> R.mipmap.icon_setting_password
        "LANGUAGE" -> R.mipmap.icon_setting_language
        "VERSION" -> R.mipmap.icon_setting_update_version
        "AGREEMENT" -> R.mipmap.icon_setting_user_agreement
        "PRIVACY" -> R.mipmap.icon_setting_privacy
        "ABOUTUS" -> R.mipmap.icon_setting_about_us
        "CUSTOMER" -> R.mipmap.icon_setting_customer
        else -> R.mipmap.icon_setting_nickname // 默认兜底
    }

    Row(
        modifier = modifier
            .fillMaxWidth()
            .height(46.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Image(
            painter = painterResource(badgeIconRes),
            contentDescription = ""
        )
        Spacer(modifier = Modifier.width(14.dp))
        Text(
            text = title,
            color = MainTextColor,
            fontSize = 16.sp
        )
        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxHeight(),
            contentAlignment = Alignment.CenterEnd
        ) {
            trailing()
        }
    }
}

@Composable
private fun SettingVersionRow(
    versionStatusText: String,
    updateActionText: String,
    isUpdating: Boolean,
    onVersionRowClick: () -> Unit
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(46.dp)
            .clickable(
                enabled = !isUpdating,
                onClick = onVersionRowClick
            ),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Image(
                painter = painterResource(id = R.mipmap.icon_setting_update_version),
                contentDescription = stringResource(R.string.setting_version_update)
            )
            Spacer(modifier = Modifier.width(14.dp))
            Text(
                text = stringResource(R.string.setting_version_update),
                color = MainTextColor,
                fontSize = 16.sp
            )
        }
        Row(
            modifier = Modifier
                .weight(1f)
                .padding(start = 14.dp),
            horizontalArrangement = Arrangement.End,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = versionStatusText,
                color = SecondaryTextColor,
                fontSize = 14.sp,
                modifier = Modifier.weight(1f, fill = false),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.End
            )
            if (updateActionText.isNotBlank()) {
                Spacer(modifier = Modifier.width(8.dp))
                Text(
                    text = updateActionText,
                    color = HighlightColor,
                    fontSize = 15.sp
                )
            }
        }
    }
}

@Composable
private fun SettingBadge(
    text: String
) {
    Box(
        modifier = Modifier
            .size(46.dp)
            .background(BadgeColor, RoundedCornerShape(8.dp)),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = text,
            color = MainTextColor,
            fontSize = 14.sp,
            fontWeight = FontWeight.Bold
        )
    }
}

@Composable
private fun LanguageSwitch(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit
) {
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        Text(
            text = if (checked) {
                stringResource(R.string.setting_language_cn)
            } else {
                stringResource(R.string.setting_language_en)
            },
            color = MainTextColor,
            fontSize = 14.sp
        )
        Switch(
            checked = checked,
            onCheckedChange = onCheckedChange,
            thumbContent = null,
            colors = SwitchDefaults.colors(
                checkedThumbColor = Color.White,
                checkedTrackColor = HighlightColor,
                uncheckedThumbColor = Color.White,
                uncheckedTrackColor = Color(0xFF55575B),
                uncheckedBorderColor = Color.Transparent,
                checkedBorderColor = Color.Transparent
            )
        )
    }
}

@Composable
private fun LogoutButton(
    text: String,
    enabled: Boolean,
    onClick: () -> Unit
) {
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(46.dp)
            .background(
                color = EmphasisGroupColor,
                shape = RoundedCornerShape(14.dp)
            )
            .clickable(
                enabled = enabled,
                onClick = onClick
            ),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = text,
            color = MainTextColor,
            fontSize = 16.sp
        )
    }
}

@Composable
private fun LogoutConfirmDialog(
    isConfirmEnabled: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit
) {
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false)
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 34.dp)
        ) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(
                        color = Color(0xFF2F3136),
                        shape = RoundedCornerShape(22.dp)
                    )
                    .padding(horizontal = 22.dp, vertical = 20.dp)
            ) {
                Column(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalAlignment = Alignment.CenterHorizontally
                ) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.End
                    ) {
                        Image(
                            painter = painterResource(id = R.mipmap.icon_app_dialog_close),
                            contentDescription = stringResource(R.string.dialog_close),
                            modifier = Modifier.clickable(onClick = onDismiss)
                        )
                    }

                    Image(
                        painter = painterResource(id = R.mipmap.icon_app_dialog_warning),
                        contentDescription = null
                    )

                    Spacer(modifier = Modifier.height(18.dp))

                    Text(
                        text = stringResource(R.string.logout_dialog_title),
                        color = MainTextColor,
                        fontSize = 18.sp,
                        fontWeight = FontWeight.Bold
                    )

                    Spacer(modifier = Modifier.height(18.dp))

                    Text(
                        text = stringResource(R.string.logout_dialog_message),
                        color = SecondaryTextColor,
                        fontSize = 14.sp
                    )

                    Spacer(modifier = Modifier.height(28.dp))

                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(14.dp)
                    ) {
                        DialogActionButton(
                            modifier = Modifier.weight(1f),
                            text = stringResource(R.string.dialog_cancel),
                            backgroundColor = Color(0xFF4B4D52),
                            onClick = onDismiss
                        )
                        DialogActionButton(
                            modifier = Modifier.weight(1f),
                            text = stringResource(R.string.dialog_confirm),
                            backgroundColor = HighlightColor,
                            enabled = isConfirmEnabled,
                            onClick = onConfirm
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun DialogActionButton(
    text: String,
    backgroundColor: Color,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    onClick: () -> Unit
) {
    Box(
        modifier = modifier
            .height(46.dp)
            .background(
                color = if (enabled) backgroundColor else backgroundColor.copy(alpha = 0.45f),
                shape = RoundedCornerShape(12.dp)
            )
            .clickable(
                enabled = enabled,
                onClick = onClick
            ),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = text,
            color = MainTextColor,
            fontSize = 16.sp,
            fontWeight = FontWeight.SemiBold
        )
    }
}

@Composable
private fun GroupDivider() {
    Divider(
        color = DividerColor,
        thickness = 1.dp
    )
}

@Preview(showBackground = true, showSystemUi = true)
@Composable
private fun SettingScreenPreview() {
    UgreenConnectTheme(
        darkTheme = true,
        dynamicColor = false,
        transparentSystemBars = true
    ) {
        SettingScreen()
    }
}
