package ru.kotletter.android

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun SenderChoice(writer: MailWriter, address: String, editable: Boolean) {
    val profiles = writer.senderProfiles
    val canChoose = writer.mode == "new" && profiles.size > 1
    var show by remember { mutableStateOf(false) }
    val focus = LocalFocusManager.current
    val choose = if (canChoose) Modifier.clickable(enabled = editable, role = Role.Button) {
        focus.clearFocus()
        show = true
    } else Modifier
    Row(Modifier.fillMaxWidth().heightIn(min = 48.dp).then(choose),
        verticalAlignment = Alignment.CenterVertically) {
        Label(stringResource(R.string.out_from), 14, Modifier.widthIn(min = 78.dp), Ink.muted)
        Label(address, 15, Modifier.weight(1f), Ink.link, weight = FontWeight.Medium, lines = 3)
        if (canChoose) Icon(Glyph.Down, Ink.link, 20)
    }
    if (show && canChoose) WriteDialog(R.string.out_choose_sender, { show = false }) {
        for (profile in profiles) {
            val selected = profile.id == writer.senderID
            Row(Modifier.fillMaxWidth().heightIn(min = 48.dp).clickable(role = Role.Button) {
                show = false
                if (!selected) writer.changeSender(profile)
            }, verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    if (profile.name.isNotBlank()) Label(profile.name, 14, color = Ink.muted)
                    Label(profile.address.ifBlank { profile.login }, 16, lines = 3)
                }
                if (selected) Icon(Glyph.Check, Ink.link)
            }
        }
    }
}
