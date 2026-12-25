package ru.kotletter.android

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

private val MailService.label: Int
    get() = when (this) {
        MailService.YANDEX -> R.string.profile_form_yandex
        MailService.GMAIL -> R.string.profile_form_gmail
        MailService.MAIL -> R.string.profile_form_mail
        MailService.OUTLOOK -> R.string.profile_form_outlook
        MailService.ICLOUD -> R.string.profile_form_icloud
        MailService.CUSTOM -> R.string.profile_form_custom
    }

// These are local service identifiers, independent of remote sender logos.
@Composable
internal fun ProviderIcon(provider: String, size: Int = 32) {
    val service = MailService.from(provider)
    val bg = when (service) {
        MailService.YANDEX -> Color(0xFFE83516)
        MailService.GMAIL, MailService.ICLOUD -> Color.White
        MailService.MAIL -> Color(0xFF0465C9)
        MailService.OUTLOOK -> Color(0xFF0059BE)
        MailService.CUSTOM -> Ink.wash
    }
    val fg = if (service == MailService.CUSTOM) Ink.muted else Color.White
    val shape = if (service == MailService.YANDEX) CircleShape else RoundedCornerShape((size / 4).dp)
    Box(Modifier.size(size.dp).background(bg, shape), contentAlignment = Alignment.Center) {
        when (service) {
            MailService.YANDEX -> Label("Я", size * 3 / 5, color = fg, weight = FontWeight.Bold)
            MailService.MAIL -> Label("@", size * 3 / 5, color = Color(0xFFFFAF23), weight = FontWeight.Bold)
            MailService.OUTLOOK -> Label("O", size * 3 / 5, color = fg, weight = FontWeight.Bold)
            else -> Canvas(Modifier.fillMaxSize()) {
                val s = this.size.width / 24
                fun point(x: Int, y: Int) = Offset(x * s, y * s)
                fun line(color: Color, x: Int, y: Int, u: Int, v: Int, w: Float = 3f) =
                    drawLine(color, point(x, y), point(u, v), w * s, StrokeCap.Round)
                when (service) {
                    MailService.GMAIL -> {
                        line(Color(0xFF4285F4), 4, 18, 4, 7)
                        line(Color(0xFF34A853), 20, 18, 20, 7)
                        line(Color(0xFFEA4335), 4, 7, 12, 13)
                        line(Color(0xFFEA4335), 12, 13, 20, 7)
                        line(Color(0xFFFBBC04), 19, 8, 20, 7)
                    }
                    MailService.ICLOUD -> {
                        val sky = Color(0xFF1B9FFA)
                        drawCircle(sky, 3.8f * s, point(6, 14))
                        drawCircle(sky, 5.8f * s, point(12, 11))
                        drawCircle(sky, 4.1f * s, point(18, 14))
                        line(sky, 6, 16, 18, 16, 3.8f)
                    }
                    else -> {
                        for (y in listOf(7, 12, 17)) {
                            line(fg, 5, y, 19, y, 1.5f)
                            drawCircle(bg, s * 2.6f, point(if (y == 12) 15 else 9, y))
                            drawCircle(fg, s * 1.8f, point(if (y == 12) 15 else 9, y))
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun ProviderPicker(selected: MailService?, enabled: Boolean, pick: (MailService?) -> Unit) {
    var open by remember { mutableStateOf(false) }
    val shape = RoundedCornerShape(15.dp)
    Column(verticalArrangement = Arrangement.spacedBy(7.dp)) {
        Label(stringResource(R.string.profile_form_provider), 14, weight = FontWeight.Medium)
        Row(Modifier.fillMaxWidth().border(1.dp, Ink.line, shape).clip(shape)
            .clickable(enabled = enabled, role = Role.Button) { open = true }.padding(12.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
            if (selected == null) Icon(Glyph.Envelope, Ink.muted) else ProviderIcon(selected.id, 26)
            Label(stringResource(selected?.label ?: R.string.profile_form_auto), 16, Modifier.weight(1f), lines = 2)
            if (enabled) Box(Modifier.rotate(90f)) { Icon(Glyph.Forward, Ink.muted, 18) }
        }
    }
    if (open) MailDialog(onDismissRequest = { open = false }) {
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(Ink.paper)
            .verticalScroll(rememberScrollState()).padding(12.dp).selectableGroup()) {
            for (item in listOf(null) + MailService.entries) {
                if (item == MailService.CUSTOM) Divider()
                Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp))
                    .background(if (selected == item) Ink.top else Ink.paper)
                    .selectable(selected == item, role = Role.RadioButton) { open = false; pick(item) }
                    .padding(12.dp), verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    if (item == null) Box(Modifier.size(28.dp), contentAlignment = Alignment.Center) {
                        Icon(Glyph.Envelope, Ink.muted)
                    } else ProviderIcon(item.id, 28)
                    Label(stringResource(item?.label ?: R.string.profile_form_auto), 16,
                        color = if (selected == item) Ink.link else Ink.primary, lines = 2)
                }
            }
        }
    }
}

@Composable
internal fun ProfileCheck(label: Int, checked: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    ImportCheck(stringResource(label), checked, enabled, onChange)
}

@Composable
internal fun ImportCheck(label: String, checked: Boolean, enabled: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().toggleable(value = checked, enabled = enabled, role = Role.Checkbox, onValueChange = onChange).heightIn(min = 46.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        val box = RoundedCornerShape(6.dp)
        Box(Modifier.size(22.dp).clip(box).border(1.dp, if (checked) Ink.blue else Ink.muted, box)
            .background(if (checked) Ink.blue else Ink.paper), contentAlignment = Alignment.Center) {
            if (checked) Canvas(Modifier.fillMaxSize()) {
                val s = size.width / 22f
                drawLine(Color.White, Offset(s * 5, s * 11), Offset(s * 9, s * 15), s * 2.5f, StrokeCap.Round)
                drawLine(Color.White, Offset(s * 9, s * 15), Offset(s * 17, s * 6), s * 2.5f, StrokeCap.Round)
            }
        }
        Label(label, 15, Modifier.weight(1f), lines = Int.MAX_VALUE)
    }
}

@Composable
internal fun SmtpSecurity(value: String, enabled: Boolean, choose: (String) -> Unit) {
    Row(Modifier.fillMaxWidth().selectableGroup(), horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Label(stringResource(R.string.profile_form_protection), 14, Modifier.weight(1f), lines = 2)
        for (method in listOf("TLS", "STARTTLS")) {
            val active = value == method
            Label(method, 14, Modifier.clip(RoundedCornerShape(10.dp))
                .background(if (active) Ink.blue else Ink.paper)
                .selectable(active, enabled, Role.RadioButton) { choose(method) }.padding(11.dp),
                color = if (active) Color.White else Ink.primary, weight = FontWeight.Medium)
        }
    }
}

@Composable
internal fun SignatureField(signature: SignatureEditor, enabled: Boolean) {
    val caption = stringResource(R.string.profile_form_sign)
    var opened by remember { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().clickable(enabled = enabled, role = Role.Button) { opened = !opened }
        .heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(Modifier.rotate(if (opened) 90f else 0f)) { Icon(Glyph.Forward, Ink.link, 18) }
        Label(caption, 16, Modifier.padding(start = 12.dp), weight = FontWeight.Medium)
    }
    if (opened) {
        Label(stringResource(R.string.profile_form_sign_hint), 14, color = Ink.muted, lines = 2)
        SignatureInput(signature, enabled, caption)
    }
}
