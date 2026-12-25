package ru.kotletter.android

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.scale
import androidx.compose.ui.graphics.vector.PathParser
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

internal object Ink {
    @Composable
    fun problem(message: Int) = when (message) {
        R.string.mapping_busy, R.string.out_busy, R.string.ops_wait -> muted
        else -> error
    }

    val error @Composable get() = if (isSystemInDarkTheme()) Color(0xFFFFA1A6) else Color(0xFFAC263D)
    val paper @Composable get() = if (isSystemInDarkTheme()) Color(0xFF141721) else Color.White
    val top @Composable get() = if (isSystemInDarkTheme()) Color(0xFF1B2131) else Color(0xFFF2F6FF)
    val primary @Composable get() = if (isSystemInDarkTheme()) Color(0xFFF2F4FC) else Color(0xFF151D32)
    val muted @Composable get() = if (isSystemInDarkTheme()) Color(0xFFA7B1C4) else Color(0xFF67738A)
    val line @Composable get() = if (isSystemInDarkTheme()) Color(0xFF2B3243) else Color(0xFFE7EBF2)
    val wash @Composable get() = if (isSystemInDarkTheme()) Color(0xFF252C3D) else Color(0xFFF0F3F9)
    val link @Composable get() = if (isSystemInDarkTheme()) LocalSettings.current.accent.darkLink
        else LocalSettings.current.accent.link
    val blue @Composable get() = LocalSettings.current.accent.solid
}

@Composable
internal fun Label(
    text: String,
    size: Int,
    modifier: Modifier = Modifier,
    color: Color = Ink.primary,
    weight: FontWeight = FontWeight.Normal,
    lines: Int = 1,
    height: Int = size + 5,
    spacing: Float = 0f,
) {
    BasicText(
        text, modifier, maxLines = lines, overflow = TextOverflow.Ellipsis,
        style = TextStyle(
            color = color, fontSize = size.sp, fontWeight = weight,
            lineHeight = height.sp, letterSpacing = spacing.sp,
        ),
    )
}

internal enum class Glyph(data: String) {
    QR("M3 3 H10 V10 H3 Z M14 3 H21 V10 H14 Z M3 14 H10 V21 H3 Z M14 14 H17 V17 H21 M14 21 H17 M21 21 V20 M21 14 V13"),
    Rules("M3 5 H21 L14 13 V19 L10 21 V13 Z"),
    Up("M12 20 V4 M5 11 L12 4 L19 11"),
    Down("M12 4 V20 M5 13 L12 20 L19 13"),
    Gear("M10 2 H14 L14.6 4.5 L15.7 5 L18 3.7 L20.3 6 L19 8.3 L19.5 9.4 L22 10 V14 L19.5 14.6 L19 15.7 L20.3 18 L18 20.3 L15.7 19 L14.6 19.5 L14 22 H10 L9.4 19.5 L8.3 19 L6 20.3 L3.7 18 L5 15.7 L4.5 14.6 L2 14 V10 L4.5 9.4 L5 8.3 L3.7 6 L6 3.7 L8.3 5 L9.4 4.5 Z M15.5 12 A3.5 3.5 0 1 1 8.5 12 A3.5 3.5 0 1 1 15.5 12 Z"),
    Diagnostics("M2 12 H7 L10.5 3 L14.5 21 L18 12 H22"),
    Thread("M4 3 H14 Q16 3 16 5 V11 Q16 13 14 13 H8 L3 17 V13 Q2 13 2 11 V5 Q2 3 4 3 Z M19 8 H20 Q22 8 22 10 V17 Q22 18 21 18 V22 L16 18 H10 Q8 18 8 16"),
    Tune("M3 7 H7 M11 7 H21 M3 17 H13 M17 17 H21 M7 7 A2 2 0 1 0 11 7 A2 2 0 1 0 7 7 M13 17 A2 2 0 1 0 17 17 A2 2 0 1 0 13 17"),
    Move("M3 16 V6 Q3 4 5 4 H10 L12 7 H19 Q21 7 21 9 V18 Q21 20 19 20 H5 Q3 20 3 18 Z M8 13 H16 M13 10 L16 13 L13 16"),
    Check("M4 12 L9 17 L20 6"),
    More("M4 12 H4.5 M12 12 H12.5 M20 12 H20.5"),
    Pencil("M4 16 L16.5 3.5 Q18 2 19.5 3.5 L20.5 4.5 Q22 6 20.5 7.5 L8 20 L3 21 Z M14.5 5.5 L18.5 9.5"),
    Reply("M10 5 L3 11 L10 17 V13 Q18 13 21 19 Q21 9 10 9 Z"),
    ReplyAll("M7 5 L1 11 L7 17 M13 5 L7 11 L13 17 V13 Q20 13 22 19 Q22 9 13 9 Z"),
    ForwardMail("M14 5 L21 11 L14 17 V13 Q6 13 3 19 Q3 9 14 9 Z"),
    Menu("M3 5.5 H21 M3 12 H21 M3 18.5 H21"),
    Attachment("M20.5 11 L11 20.5 A6.1 6.1 0 0 1 2.5 12 L12 2.5 A4.1 4.1 0 0 1 17.8 8.3 L8.5 17.6 A2 2 0 0 1 5.7 14.8 L14.2 6.3"),
    Download("M12 3 V15 M6 9 L12 15 L18 9 M4 15 V19 Q4 21 6 21 H18 Q20 21 20 19 V15"),
    Read("M2.5 9.5 L12 3 L21.5 9.5 V19 Q21.5 21 19.5 21 H4.5 Q2.5 21 2.5 19 Z M3 10 L12 16 L21 10"),
    AddFolder("M3 6 Q3 4 5 4 H10 L12.5 7 H19 Q21 7 21 9 V18 Q21 20 19 20 H5 Q3 20 3 18 Z M9 13 H15 M12 10 V16"),
    Folder("M3 6 Q3 4 5 4 H10 L12.5 7 H19 Q21 7 21 9 V18 Q21 20 19 20 H5 Q3 20 3 18 Z M3 10 H21"),
    Sent("M21.5 2.5 L15 21.5 L10.5 13.5 L2.5 9 Z M10.5 13.5 L21.5 2.5"),
    Drafts("M6 3 H18 Q21 3 21 6 V18 Q21 21 18 21 H6 Q3 21 3 18 V6 Q3 3 6 3 Z M7.5 8 H16.5 M7.5 12 H16.5 M7.5 16 H12"),
    Spam("M8 2 H16 L22 8 V16 L16 22 H8 L2 16 V8 Z M12 7 V13 M12 17 V17.1"),
    Trash("M3 6 H21 M5 6 L6 20 Q6 21 8 21 H16 Q18 21 18 20 L19 6 M9 6 V4 Q9 3 10 3 H14 Q15 3 15 4 V6 M10 10 V17 M14 10 V17"),
    Lock("M6 10 H18 Q20 10 20 12 V19 Q20 21 18 21 H6 Q4 21 4 19 V12 Q4 10 6 10 Z M7 10 V7 A5 5 0 0 1 17 7 V10 M12 14 V17"),
    Refresh("M20 5 V10 H15 M20 10 A8.5 8.5 0 1 0 19.4 16"),
    Account("M21 12 A9 9 0 1 1 3 12 A9 9 0 1 1 21 12 M15 9 A3 3 0 1 1 9 9 A3 3 0 1 1 15 9 M6 18 Q12 11 18 18"),
    Search("M16.5 16.5 L21 21 M18 10.5 A7.5 7.5 0 1 1 3 10.5 A7.5 7.5 0 1 1 18 10.5 Z"),
    Back("M20 12 H4 M11.5 4.5 L4 12 L11.5 19.5"),
    Forward("M9 5 L16 12 L9 19"),
    Clear("M6 6 L18 18 M18 6 L6 18"),
    Envelope("M4 5 H20 Q22 5 22 7 V17 Q22 19 20 19 H4 Q2 19 2 17 V7 Q2 5 4 5 Z M3 6 L12 13 L21 6"),
    Tray("M3 12 L6 5 Q6.4 4 7.5 4 H16.5 Q17.6 4 18 5 L21 12 V18 Q21 20 19 20 H5 Q3 20 3 18 Z M3 12 H8 L10 15 H14 L16 12 H21"),
    Star("M12 2.4 L15.05 8.6 L21.9 9.6 L16.95 14.4 L18.12 21.2 L12 18 L5.88 21.2 L7.05 14.4 L2.1 9.6 L8.95 8.6 Z");

    val path = PathParser().parsePathString(data).toPath()
}

@Composable
internal fun Icon(glyph: Glyph, color: Color, size: Int = 22, fill: Boolean = false) {
    Canvas(Modifier.size(size.dp)) {
        scale(this.size.width / 24f, pivot = androidx.compose.ui.geometry.Offset.Zero) {
            if (fill) drawPath(glyph.path, color)
            drawPath(glyph.path, color, style = Stroke(1.85f, cap = StrokeCap.Round, join = StrokeJoin.Round))
        }
    }
}

@Composable
internal fun Action(
    glyph: Glyph,
    description: Int,
    color: Color = Ink.primary,
    filled: Boolean = false,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val label = stringResource(description)
    Box(
        Modifier.size(48.dp).clip(CircleShape)
            .semantics { contentDescription = label }
            .clickable(enabled = enabled, role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Icon(glyph, if (enabled) color else Ink.muted, if (glyph == Glyph.Star) 21 else 24, filled)
    }
}

@Composable
internal fun Star(letter: Letter, onClick: () -> Unit) {
    Action(
        Glyph.Star,
        if (letter.important) R.string.unflag else R.string.flag,
        if (letter.important) Color(0xFFF5AA23) else if (isSystemInDarkTheme()) Ink.muted else Color(0xFFA2AEC3),
        filled = letter.important, onClick = onClick,
    )
}

private val avatarColors = listOf(
    Color(0xFFDDE7FF) to Color(0xFF3055B8),
    Color(0xFFD4F1EA) to Color(0xFF157160),
    Color(0xFFFFE7CD) to Color(0xFF99551D),
    Color(0xFFEEE2FF) to Color(0xFF7944AC),
    Color(0xFFD9EEFF) to Color(0xFF1B6C98),
    Color(0xFFFFE0EA) to Color(0xFFA13862),
)

@Composable
internal fun Avatar(letter: Letter, modifier: Modifier = Modifier, allowLogo: Boolean = true) {
    val (background, foreground) = avatarColors[(letter.address.hashCode() ushr 16) % avatarColors.size]
    val initials = letter.sender.split(' ').take(2).joinToString("") { word ->
        word.firstOrNull(Char::isLetter)?.uppercase() ?: ""
    }
    Box(modifier.size(46.dp)) {
        Box(Modifier.fillMaxSize().background(background, CircleShape), contentAlignment = Alignment.Center) {
            Label(initials, 16, color = foreground, weight = FontWeight.SemiBold)
            if (allowLogo) SenderLogo(letter.address)
        }
        if (!letter.seen) {
            val unread = stringResource(R.string.unread_message)
            Box(
                Modifier.align(Alignment.BottomEnd).size(14.dp)
                    .semantics { contentDescription = unread }
                    .background(Ink.paper, CircleShape).padding(2.dp).background(Ink.blue, CircleShape)
            )
        }
    }
}
