package com.oceanbluecloud.ugreenconnect.ui.theme

import android.app.Activity
import android.os.Build
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.core.view.WindowCompat

private val DarkColorScheme = darkColorScheme(
    primary = Purple80,
    secondary = PurpleGrey80,
    tertiary = Pink80
)

private val LightColorScheme = lightColorScheme(
    primary = Purple40,
    secondary = PurpleGrey40,
    tertiary = Pink40

    /* Other default colors to override
    background = Color(0xFFFFFBFE),
    surface = Color(0xFFFFFBFE),
    onPrimary = Color.White,
    onSecondary = Color.White,
    onTertiary = Color.White,
    onBackground = Color(0xFF1C1B1F),
    onSurface = Color(0xFF1C1B1F),
    */
)

@Composable
fun UgreenConnectTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    // Dynamic color is available on Android 12+
    dynamicColor: Boolean = true,
    transparentSystemBars: Boolean = false,
    content: @Composable () -> Unit
) {
    // 确定系统使用那种颜色的主题
    val colorScheme = when {
        dynamicColor && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S -> {
            val context = LocalContext.current
            if (darkTheme) dynamicDarkColorScheme(context) else dynamicLightColorScheme(context)
        }

        darkTheme -> DarkColorScheme
        else -> LightColorScheme
    }
    //  获取当前窗口的 decor view 来设置系统栏颜色和图标样式
    val view = LocalView.current
    //  如果不是在预览模式下，设置系统栏颜色和图标样式
    if (!view.isInEditMode) {
        // 设置系统栏颜色和图标样式
        SideEffect {
            val window = (view.context as Activity).window
            //  如果 transparentSystemBars 为 true，则设置系统栏为透明，否则使用主题颜色
            WindowCompat.setDecorFitsSystemWindows(window, !transparentSystemBars)
            //  设置状态栏和导航栏颜色
            window.statusBarColor = if (transparentSystemBars) {
                Color.Transparent.toArgb()
            } else {
                colorScheme.primary.toArgb()
            }
            window.navigationBarColor = if (transparentSystemBars) {
                Color.Transparent.toArgb()
            } else {
                colorScheme.background.toArgb()
            }
            //  设置状态栏和导航栏图标的亮暗模式
            WindowCompat.getInsetsController(window, view).apply {
                // 如果 darkTheme 为 false 且 transparentSystemBars 为 false，则使用亮色图标，否则使用暗色图标
                isAppearanceLightStatusBars = !darkTheme && !transparentSystemBars
                isAppearanceLightNavigationBars = !darkTheme && !transparentSystemBars
            }
        }
    }

    MaterialTheme(
        colorScheme = colorScheme,
        typography = Typography,
        content = content
    )
}
