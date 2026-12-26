package com.reelay.app.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp

private val LightColors = lightColorScheme(
    primary = Color(0xFF36594C),
    onPrimary = Color(0xFFFFFFFF),
    primaryContainer = Color(0xFFDCE7E2),
    onPrimaryContainer = Color(0xFF1A2E26),
    secondary = Color(0xFF5D6660),
    onSecondary = Color(0xFFFFFFFF),
    background = Color(0xFFF6F4EF),
    onBackground = Color(0xFF1C1B18),
    surface = Color(0xFFFFFFFF),
    onSurface = Color(0xFF1C1B18),
    surfaceVariant = Color(0xFFEEEAE1),
    onSurfaceVariant = Color(0xFF635F55),
    outline = Color(0xFFDFDAD0),
    error = Color(0xFF9F332C),
    errorContainer = Color(0xFFF9EBE9),
    onErrorContainer = Color(0xFF5C1713)
)

private val DarkColors = darkColorScheme(
    primary = Color(0xFF7CB09B),
    onPrimary = Color(0xFF11201A),
    primaryContainer = Color(0xFF233A31),
    onPrimaryContainer = Color(0xFFD6EAE1),
    secondary = Color(0xFFB4BCB6),
    onSecondary = Color(0xFF212622),
    background = Color(0xFF131311),
    onBackground = Color(0xFFF1EEE8),
    surface = Color(0xFF1B1B18),
    onSurface = Color(0xFFF1EEE8),
    surfaceVariant = Color(0xFF262520),
    onSurfaceVariant = Color(0xFFA29D92),
    outline = Color(0xFF34322C),
    error = Color(0xFFE58279),
    errorContainer = Color(0xFF3B1F1C),
    onErrorContainer = Color(0xFFFADAD6)
)

private val ReelayTypography = Typography(
    headlineSmall = TextStyle(
        fontSize = 24.sp,
        fontWeight = FontWeight.SemiBold,
        letterSpacing = (-0.4).sp,
        lineHeight = 30.sp
    ),
    titleLarge = TextStyle(
        fontSize = 20.sp,
        fontWeight = FontWeight.SemiBold,
        letterSpacing = (-0.3).sp
    ),
    titleMedium = TextStyle(
        fontSize = 15.sp,
        fontWeight = FontWeight.Medium
    ),
    bodyMedium = TextStyle(
        fontSize = 14.sp,
        lineHeight = 20.sp
    ),
    bodySmall = TextStyle(
        fontSize = 12.sp,
        lineHeight = 16.sp
    ),
    labelMedium = TextStyle(
        fontSize = 12.sp,
        fontWeight = FontWeight.Medium,
        letterSpacing = 0.2.sp
    )
)

@Composable
fun ReelayTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    content: @Composable () -> Unit
) {
    MaterialTheme(
        colorScheme = if (darkTheme) DarkColors else LightColors,
        typography = ReelayTypography,
        content = content
    )
}
