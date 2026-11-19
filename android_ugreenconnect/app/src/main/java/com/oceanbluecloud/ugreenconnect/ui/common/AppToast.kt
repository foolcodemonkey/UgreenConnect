package com.oceanbluecloud.ugreenconnect.ui.common

import android.content.Context
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.util.TypedValue
import android.view.Gravity
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import android.widget.Toast
import com.oceanbluecloud.ugreenconnect.R

enum class AppToastType {
    Warning,
    Success
}

fun showAppToast(
    context: Context,
    message: String,
    type: AppToastType = AppToastType.Warning
) {
    val iconRes = when (type) {
        AppToastType.Warning -> R.mipmap.icon_toast_warning
        AppToastType.Success -> R.mipmap.icon_toast_success
    }

    val container = LinearLayout(context).apply {
        orientation = LinearLayout.HORIZONTAL
        gravity = Gravity.CENTER_VERTICAL
        val hPadding = dp(context, 14)
        val vPadding = dp(context, 10)
        setPadding(hPadding, vPadding, hPadding, vPadding)
        background = GradientDrawable().apply {
            cornerRadius = dp(context, 12).toFloat()
            setColor(Color.parseColor("#DD1E1E1E"))
        }
    }

    val icon = ImageView(context).apply {
        setImageResource(iconRes)
        setColorFilter(Color.WHITE)
        layoutParams = LinearLayout.LayoutParams(dp(context, 18), dp(context, 18)).apply {
            marginEnd = dp(context, 8)
        }
    }

    val text = TextView(context).apply {
        setTextColor(Color.WHITE)
        setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f)
        this.text = message
    }

    container.addView(icon)
    container.addView(text)

    Toast(context).apply {
        duration = Toast.LENGTH_SHORT
        view = container
        setGravity(Gravity.BOTTOM or Gravity.CENTER_HORIZONTAL, 0, dp(context, 90))
    }.show()
}

private fun dp(context: Context, value: Int): Int {
    return TypedValue.applyDimension(
        TypedValue.COMPLEX_UNIT_DIP,
        value.toFloat(),
        context.resources.displayMetrics
    ).toInt()
}
