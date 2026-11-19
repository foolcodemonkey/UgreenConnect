package com.oceanbluecloud.ugreenconnect.ui.login

import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Checkbox
import androidx.compose.material3.CheckboxDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.tooling.preview.Preview
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.oceanbluecloud.ugreenconnect.R
import com.oceanbluecloud.ugreenconnect.ui.theme.UgreenConnectTheme

private val PanelColor = Color(0x4DF3F1FF)
private val MainTextColor = Color(0xFFFFFFFF)
private val HintTextColor = Color(0xB7F6E4EA)
private val LinkColor = Color(0xFF4EA2FF)
private val ButtonStart = Color(0xFF49D1FF)
private val ButtonEnd = Color(0xFF0177CF)

@Composable
fun LoginScreen(
    modifier: Modifier = Modifier,
    initialAccount: String = "",
    initialPassword: String = "",
    initialRememberPassword: Boolean = true,
    initialAgreementAccepted: Boolean = false,
    isLoggingIn: Boolean = false,
    loginButtonText: String = "",
    onAgreementCheckedChange: (Boolean) -> Unit = {},
    onLoginClick: (account: String, password: String, rememberPassword: Boolean) -> Unit = { _, _, _ -> }
) {
    var account by rememberSaveable(initialAccount) { mutableStateOf(initialAccount) }
    var password by rememberSaveable(initialPassword) { mutableStateOf(initialPassword) }
    var rememberPassword by rememberSaveable(initialRememberPassword) { mutableStateOf(initialRememberPassword) }
    var agreedPolicy by rememberSaveable(initialAgreementAccepted) { mutableStateOf(initialAgreementAccepted) }
    var passwordVisible by rememberSaveable { mutableStateOf(false) }

    Box(
        modifier = modifier
            .fillMaxSize()
    ) {
        Image(
            painter = painterResource(id = R.mipmap.icon_app_bg),
            contentDescription = null,
            modifier = Modifier.fillMaxSize(),
            contentScale = ContentScale.Crop
        )

        Column(
            modifier = Modifier
                .fillMaxSize()
                .padding(horizontal = 30.dp, vertical = 28.dp)
                .align(Alignment.Center)
        ) {
            Spacer(modifier = Modifier.height(60.dp))

            LogoPlaceholder(
                modifier = Modifier.align(Alignment.CenterHorizontally)
            )

            Spacer(modifier = Modifier.height(45.dp))

            Text(
                text = stringResource(R.string.login_account),
                color = MainTextColor,
                fontSize = 20.sp,
                fontWeight = FontWeight.SemiBold
            )

            Spacer(modifier = Modifier.height(14.dp))

            LoginTextField(
                value = account,
                onValueChange = { account = sanitizeAccountInput(it) },
                placeholder = stringResource(R.string.login_account_placeholder),
                keyboardType = KeyboardType.Text,
                imeAction = ImeAction.Next
            )

            Spacer(modifier = Modifier.height(38.dp))

            Text(
                text = stringResource(R.string.login_password),
                color = MainTextColor,
                fontSize = 20.sp,
                fontWeight = FontWeight.SemiBold
            )

            Spacer(modifier = Modifier.height(14.dp))

            LoginTextField(
                value = password,
                onValueChange = { password = it },
                placeholder = stringResource(R.string.login_password_placeholder),
                keyboardType = KeyboardType.Password,
                imeAction = ImeAction.Done,
                isPassword = true,
                passwordVisible = passwordVisible,
                onPasswordVisibilityChange = { passwordVisible = !passwordVisible }
            )

            Spacer(modifier = Modifier.height(22.dp))

            RememberPasswordRow(
                checked = rememberPassword,
                onCheckedChange = { rememberPassword = it }
            )

            Spacer(modifier = Modifier.height(30.dp))

            GradientLoginButton(
                enabled = account.isNotBlank() && password.isNotBlank() && agreedPolicy && !isLoggingIn,
                buttonText = if (loginButtonText.isBlank()) {
                    stringResource(R.string.login_button)
                } else {
                    loginButtonText
                },
                onClick = { onLoginClick(account, password, rememberPassword) }
            )

            Spacer(modifier = Modifier.height(24.dp))

            AgreementRow(
                checked = agreedPolicy,
                onCheckedChange = {
                    agreedPolicy = it
                    onAgreementCheckedChange(it)
                }
            )

            Spacer(modifier = Modifier.height(48.dp))
        }
    }
}

private fun sanitizeAccountInput(value: String): String {
    return value
        .replace('\r', '\n')
        .lineSequence()
        .firstOrNull()
        .orEmpty()
}

@Composable
private fun LogoPlaceholder(
    modifier: Modifier = Modifier
) {
    Image(
        painter = painterResource(id = R.mipmap.icon_app_logo_bg),
        contentDescription = null,
        modifier = modifier.size(180.dp),
        contentScale = ContentScale.Fit
    )
}

@Composable
private fun LoginTextField(
        value: String,
        onValueChange: (String) -> Unit,
        placeholder: String,
        keyboardType: KeyboardType,
        imeAction: ImeAction,
        isPassword: Boolean = false,
        passwordVisible: Boolean = false,
        onPasswordVisibilityChange: (() -> Unit)? = null
    ) {
        OutlinedTextField(
            value = value,
            onValueChange = onValueChange,
            modifier = Modifier.fillMaxWidth(),
            singleLine = true,
            shape = RoundedCornerShape(18.dp),
            textStyle = TextStyle(
                color = MainTextColor,
                fontSize = 17.sp
            ),
            placeholder = {
                Text(
                    text = placeholder,
                    color = HintTextColor,
                    fontSize = 17.sp
                )
            },
            visualTransformation = when {
                isPassword && !passwordVisible -> PasswordVisualTransformation()
                else -> VisualTransformation.None
            },
            trailingIcon = {
                if (isPassword && onPasswordVisibilityChange != null) {
                    IconButton(onClick = onPasswordVisibilityChange) {
                        Icon(
                            painter = painterResource(
                                id = if (passwordVisible) {
                                    R.mipmap.icon_login_password_visible
                                } else {
                                    R.mipmap.icon_login_password_invisible
                                }
                            ),
                            contentDescription = if (passwordVisible) {
                                stringResource(R.string.login_password_hide)
                            } else {
                                stringResource(R.string.login_password_show)
                            },
                            tint = HintTextColor
                        )
                    }
                }
            },
            keyboardOptions = KeyboardOptions(
                keyboardType = keyboardType,
                imeAction = imeAction
            ),
            colors = OutlinedTextFieldDefaults.colors(
                focusedContainerColor = PanelColor,
                unfocusedContainerColor = PanelColor,
                disabledContainerColor = PanelColor,
                focusedBorderColor = Color.Transparent,
                unfocusedBorderColor = Color.Transparent,
                disabledBorderColor = Color.Transparent,
                cursorColor = MainTextColor,
                focusedTextColor = MainTextColor,
                unfocusedTextColor = MainTextColor,
                focusedPlaceholderColor = HintTextColor,
                unfocusedPlaceholderColor = HintTextColor
            )
        )
    }

    @Composable
    private fun RememberPasswordRow(
        checked: Boolean,
        onCheckedChange: (Boolean) -> Unit
    ) {
        Row(
            modifier = Modifier.clickable(
                interactionSource = MutableInteractionSource(),
                indication = null
            ) {
                onCheckedChange(!checked)
            },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Box(
                modifier = Modifier
                    .size(20.dp)
                    .border(width = 1.5.dp, color = HintTextColor, shape = CircleShape)
                    .background(
                        color = if (checked) LinkColor else Color.Transparent,
                        shape = CircleShape
                    ),
                contentAlignment = Alignment.Center
            ) {
                if (checked) {
                    Text(
                        text = "",
                        color = Color.White,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Bold
                    )
                }
            }
            Text(
                text = stringResource(R.string.login_remember_password),
                color = MainTextColor,
                fontSize = 14.sp
            )
        }
    }

    @Composable
    private fun GradientLoginButton(
        enabled: Boolean,
        buttonText: String,
        onClick: () -> Unit
    ) {
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .background(
                    brush = Brush.horizontalGradient(
                        colors = listOf(ButtonStart, ButtonEnd)
                    ),
                    shape = RoundedCornerShape(18.dp)
                )
        ) {
            Button(
                onClick = onClick,
                enabled = enabled,
                modifier = Modifier
                    .fillMaxWidth()
                    .height(46.dp),
                shape = RoundedCornerShape(8.dp),
                colors = ButtonDefaults.buttonColors(
                    containerColor = Color.Transparent,
                    disabledContainerColor = Color.Transparent
                ),
                elevation = ButtonDefaults.buttonElevation(defaultElevation = 0.dp)
            ) {
                Text(
                    text = buttonText,
                    color = if (enabled) MainTextColor else MainTextColor.copy(alpha = 0.56f),
                    fontSize = 14.sp,
                    fontWeight = FontWeight.Bold,
                    letterSpacing = 2.sp
                )
            }
        }
    }

    @Composable
    private fun AgreementRow(
        checked: Boolean,
        onCheckedChange: (Boolean) -> Unit
    ) {
        Row(
            modifier = Modifier.clickable(
                interactionSource = MutableInteractionSource(),
                indication = null
            ) {
                onCheckedChange(!checked)
            },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Box(
                modifier = Modifier
                    .size(20.dp)
                    .border(width = 1.5.dp, color = HintTextColor, shape = CircleShape)
                    .background(
                        color = if (checked) LinkColor else Color.Transparent,
                        shape = CircleShape
                    ),
                contentAlignment = Alignment.Center
            ) {
                if (checked) {
                    Text(
                        text = "",
                        color = Color.White,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Bold
                    )
                }
            }

            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = stringResource(R.string.login_agreement_prefix),
                    color = MainTextColor,
                    fontSize = 14.sp
                )
                Text(
                    text = stringResource(R.string.login_agreement_user),
                    color = LinkColor,
                    fontSize = 14.sp
                )
                Text(
                    text = stringResource(R.string.login_agreement_and),
                    color = MainTextColor,
                    fontSize = 14.sp
                )
                Text(
                    text = stringResource(R.string.login_agreement_privacy),
                    color = LinkColor,
                    fontSize = 14.sp
                )
            }
        }
    }

    @Preview(showBackground = true, showSystemUi = true)
    @Composable
    private fun LoginScreenPreview() {
        UgreenConnectTheme(darkTheme = true, dynamicColor = false) {
            LoginScreen()
        }
    }
