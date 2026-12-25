package ru.kotletter.android

import android.text.format.Formatter
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun DraftAttachments(writer: MailWriter, draft: Draft, removable: Boolean = true) {
    var preview by remember(draft.key) { mutableStateOf<DraftFile?>(null) }
    val focus = LocalFocusManager.current
    draft.files.forEachIndexed { index, file ->
        val kind = previewKind(file.name)
        val remove = stringResource(R.string.out_remove, file.name)
        val open = stringResource(R.string.draft_preview_open, file.name)
        val size = Formatter.formatShortFileSize(LocalContext.current, file.size)
        val hint = stringResource(if (kind == null) R.string.draft_preview_unsupported else R.string.preview)
        Row(Modifier.fillMaxWidth().padding(top = 8.dp).background(Ink.top, RoundedCornerShape(12.dp)),
            verticalAlignment = Alignment.CenterVertically) {
            Row(Modifier.weight(1f).heightIn(min = 48.dp)
                .clickable(enabled = kind != null && !writer.busy, role = Role.Button, onClickLabel = open) {
                    focus.clearFocus()
                    preview = file
                }.padding(horizontal = 10.dp, vertical = 7.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Icon(Glyph.Attachment, Ink.link, 20)
                Column(Modifier.weight(1f)) {
                    Label(file.name, 15, weight = FontWeight.Medium, lines = 2)
                    Label("$size · $hint", 13, color = if (kind != null) Ink.link else Ink.muted, lines = 3)
                }
            }
            if (removable) Box(Modifier.size(48.dp).semantics { contentDescription = remove }
                .clickable(enabled = !writer.busy && !writer.addressChanged, role = Role.Button) {
                    writer.edit(draft.copy(files = draft.files.filterIndexed { n, _ -> n != index }))
                }, contentAlignment = Alignment.Center) { Icon(Glyph.Clear, Ink.muted) }
        }
        if (file == preview && kind != null) {
            AttachmentPreview(file.name, kind, { writer.preview(file) }, R.string.draft_preview_partial) { preview = null }
        }
    }
}
