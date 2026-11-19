package com.oceanbluecloud.ugreenconnect.ui.main

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.tooling.preview.Preview
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.oceanbluecloud.ugreenconnect.R
import com.oceanbluecloud.ugreenconnect.ui.theme.UgreenConnectTheme

private val MainTextColor = Color(0xFFFFF0F5)
private val SecondaryTextColor = Color(0xFF8EC4FF)
private val ConnectTextColor = Color(0xFFFFFFFF)

@Composable
fun MainHomeScreen(
    modifier: Modifier = Modifier,
    connectionTime: String = "00:00:00",
    connectHint: String = "",
    isConnecting: Boolean = false,
    onConnectClick: () -> Unit = {},
    contentBottomPadding: androidx.compose.ui.unit.Dp = 0.dp
) {
    Box(
        modifier = modifier.fillMaxSize()
    ) {
        Image(
            painter = painterResource(id = R.mipmap.icon_app_main_bg),
            contentDescription = null,
            modifier = Modifier.fillMaxSize(),
            contentScale = ContentScale.Crop
        )

        MainLogo(
            modifier = Modifier
                .align(Alignment.TopCenter)
                .padding(top = 78.dp)
        )

        Text(
            text = connectionTime,
            color = MainTextColor,
            fontSize = 44.sp,
            fontWeight = FontWeight.ExtraBold,
            letterSpacing = 1.sp,
            modifier = Modifier
                .align(Alignment.Center)
                .offset(y = (-150).dp)
        )

        ConnectSection(
            onConnectClick = onConnectClick,
            connectHint = if (connectHint.isBlank()) {
                stringResource(R.string.hint_click_connect)
            } else {
                connectHint
            },
            isConnecting = isConnecting,
            modifier = Modifier
                .align(Alignment.Center)
                .offset(y = 40.dp)
        )

        Spacer(
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .height(contentBottomPadding)
        )
    }
}

@Composable
private fun MainLogo(
    modifier: Modifier = Modifier
) {
    Image(
        painter = painterResource(id = R.mipmap.icon_app_logo_bg),
        contentDescription = null,
        modifier = modifier.size(150.dp),
        contentScale = ContentScale.Fit
    )
}

@Composable
private fun ConnectSection(
    onConnectClick: () -> Unit,
    connectHint: String,
    isConnecting: Boolean,
    modifier: Modifier = Modifier
) {
    val interactionSource = remember { MutableInteractionSource() }

    Box(
        modifier = modifier
            .size(200.dp),
        contentAlignment = Alignment.Center
    ) {
        Box(
            modifier = Modifier.size(200.dp),
            contentAlignment = Alignment.Center
        ) {
            Image(
                painter = painterResource(id = R.mipmap.icon_main_connect),
                contentDescription = stringResource(R.string.main_connect_bg_desc),
                modifier = Modifier.size(200.dp),
                contentScale = ContentScale.Fit
            )
            Image(
                painter = painterResource(id = R.mipmap.icon_main_connect_connecting),
                contentDescription = stringResource(R.string.main_connect_bg_desc),
                modifier = Modifier.size(200.dp),
                contentScale = ContentScale.Fit
            )
        }

        Column(
            modifier = Modifier
                .align(Alignment.Center)
                .offset(y = 10.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Image(
                painter = painterResource(
                    id = if (isConnecting) {
                        R.mipmap.icon_main_btn_connecting
                    } else {
                        R.mipmap.icon_main_btn_connect
                    }
                ),
                contentDescription = null,
                modifier = Modifier
                    .size(26.dp)
                    .clickable(
                        interactionSource = interactionSource,
                        indication = null,
                        enabled = !isConnecting,
                        onClick = onConnectClick
                    ),
                contentScale = ContentScale.Fit
            )

            Spacer(modifier = Modifier.height(6.dp))

            Text(
                text = connectHint,
                color = ConnectTextColor,
                fontSize = 14.sp,
                fontWeight = FontWeight.SemiBold,
                textAlign = TextAlign.Center
            )
        }
    }
}

@Preview(showBackground = true, showSystemUi = true)
@Composable
private fun MainHomeScreenPreview() {
    UgreenConnectTheme(
        darkTheme = true,
        dynamicColor = false,
        transparentSystemBars = true
    ) {
        MainHomeScreen()
    }
}
