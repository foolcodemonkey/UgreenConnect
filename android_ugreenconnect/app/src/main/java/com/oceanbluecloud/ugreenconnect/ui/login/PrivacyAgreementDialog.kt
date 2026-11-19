package com.oceanbluecloud.ugreenconnect.ui.login

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.oceanbluecloud.ugreenconnect.R

private val DialogBackground = Color(0xFF2F3136)
private val DialogBackgroundMask = Color(0xC02F3136)
private val DialogTextColor = Color(0xFFF5F5F5)
private val DialogSecondaryTextColor = Color(0xFFD1D1D1)
private val DialogLinkColor = Color(0xFF3CB7FF)
private val DialogCancelColor = Color(0xFF4B4D52)
private val DialogAgreeStart = Color(0xFF0E8FFF)
private val DialogAgreeEnd = Color(0xFF49D1FF)

@Composable
fun PrivacyAgreementDialog(
    onDisagree: () -> Unit,
    onAgree: () -> Unit
) {
    Dialog(
        onDismissRequest = {},
        properties = DialogProperties(
            dismissOnBackPress = false,
            dismissOnClickOutside = false,
            usePlatformDefaultWidth = false
        )
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 36.dp)
                .clip(RoundedCornerShape(22.dp))
        ) {
            Image(
                painter = painterResource(id = R.mipmap.icon_app_login_dialog_bg),
                contentDescription = null,
                modifier = Modifier.matchParentSize(),
                contentScale = ContentScale.Crop
            )

            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(DialogBackground.copy(alpha = 0.16f))
                    .padding(horizontal = 24.dp, vertical = 26.dp),
                horizontalAlignment = Alignment.CenterHorizontally
            ) {
                Spacer(modifier = Modifier.height(88.dp))

                Text(
                    text = stringResource(R.string.privacy_dialog_title),
                    color = DialogTextColor,
                    fontSize = 20.sp,
                    fontWeight = FontWeight.Bold
                )

                Spacer(modifier = Modifier.height(18.dp))

                Text(
                    text = buildPrivacyDialogContent(),
                    color = DialogSecondaryTextColor,
                    fontSize = 14.sp,
                    lineHeight = 24.sp
                )

                Spacer(modifier = Modifier.height(26.dp))

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(14.dp)
                ) {
                    PrivacyDialogButton(
                        modifier = Modifier.weight(1f),
                        text = stringResource(R.string.privacy_dialog_disagree),
                        backgroundBrush = Brush.linearGradient(
                            colors = listOf(DialogCancelColor, DialogCancelColor)
                        ),
                        onClick = onDisagree
                    )
                    PrivacyDialogButton(
                        modifier = Modifier.weight(1f),
                        text = stringResource(R.string.privacy_dialog_agree),
                        backgroundBrush = Brush.horizontalGradient(
                            colors = listOf(DialogAgreeStart, DialogAgreeEnd)
                        ),
                        onClick = onAgree
                    )
                }
            }
        }
    }
}

@Composable
private fun buildPrivacyDialogContent() = buildAnnotatedString {
    append(stringResource(R.string.privacy_dialog_paragraph_one_prefix))
    withStyle(SpanStyle(color = DialogLinkColor)) {
        append(stringResource(R.string.privacy_dialog_privacy_policy))
    }
    append(stringResource(R.string.privacy_dialog_paragraph_one_middle))
    withStyle(SpanStyle(color = DialogLinkColor)) {
        append(stringResource(R.string.privacy_dialog_user_agreement))
    }
    append(stringResource(R.string.privacy_dialog_paragraph_one_suffix))
    append("\n\n")
    append(stringResource(R.string.privacy_dialog_paragraph_two))
}

@Composable
private fun PrivacyDialogButton(
    text: String,
    backgroundBrush: Brush,
    modifier: Modifier = Modifier,
    onClick: () -> Unit
) {
    Box(
        modifier = modifier
            .height(48.dp)
            .background(
                brush = backgroundBrush,
                shape = RoundedCornerShape(12.dp)
            )
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = text,
            color = DialogTextColor,
            fontSize = 16.sp,
            fontWeight = FontWeight.SemiBold
        )
    }
}
