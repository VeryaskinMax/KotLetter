package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

private enum class Prompt { SEND, DISCARD, CONVERT }

@Composable
internal fun EditorScreen(writer: MailWriter) {
    val draft = writer.current ?: return
    val inputs = writer.fields ?: return
    val focus = LocalFocusManager.current
    var prompt by remember(draft.key) { mutableStateOf<Prompt?>(null) }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.OpenMultipleDocuments()) {
        if (it.isNotEmpty()) writer.attach(it)
    }
    val title = when (writer.mode) {
        "draft" -> R.string.out_draft
        "forward" -> R.string.out_forward_title
        "reply", "replyAll" -> R.string.out_reply_title
        else -> R.string.out_new
    }
    val editable = !writer.busy && !writer.addressChanged
    BackHandler { writer.leave() }
    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 6.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back) { writer.leave() }
            Label(stringResource(title), 18, Modifier.weight(1f), weight = FontWeight.Bold)
            if (editable) {
                Action(Glyph.Drafts, R.string.out_save) { writer.leave(explicit = true) }
                Action(Glyph.Attachment, R.string.out_add_file) {
                    focus.clearFocus()
                    picker.launch(arrayOf("*/*"))
                }
                Action(Glyph.Sent, R.string.out_send, Ink.link) {
                    focus.clearFocus()
                    prompt = Prompt.SEND
                }
            }
        }
        Divider()
        val status = when {
            writer.busy -> writer.progress
            writer.error != 0 -> writer.error
            writer.addressChanged -> R.string.out_sender_changed
            writer.paused -> R.string.out_paused
            !writer.hasServerFolder -> R.string.out_folder
            else -> null
        }
        if (status != null) Label(stringResource(status), 14,
            Modifier.fillMaxWidth().background(Ink.top).padding(horizontal = 16.dp, vertical = 8.dp),
            if (writer.error != 0) Ink.problem(writer.error) else Ink.muted, lines = Int.MAX_VALUE)
        // Keep room for the actual fields, attachments and footer, including
        // while the keyboard is displayed. Small screens can scroll the form.
        var viewport by remember { mutableIntStateOf(0) }
        var header by remember { mutableIntStateOf(0) }
        var footer by remember { mutableIntStateOf(0) }
        Column(Modifier.weight(1f).onSizeChanged { viewport = it.height }
            .verticalScroll(rememberScrollState()).padding(horizontal = 14.dp)) {
            Column(Modifier.onSizeChanged { header = it.height }) {
                SenderChoice(writer, draft.from, editable)
                if (writer.addressChanged) {
                    Label(writer.sender, 16, Modifier.padding(bottom = 8.dp), lines = 3)
                    PrimaryButton(stringResource(R.string.out_use_address)) { writer.edit(draft.copy(from = writer.sender)) }
                }
                RecipientField(R.string.out_to, inputs.to, inputs.cc, editable, inputs.recipients)
                RecipientField(R.string.out_cc, inputs.cc, inputs.to, editable, inputs.recipients)
                EditorField(R.string.out_subject, inputs.subject, editable)
                DraftAttachments(writer, draft)
                Spacer(Modifier.height(10.dp))
            }
            if (inputs.externalHtml) {
                Label(stringResource(R.string.out_edit_html), 15, Modifier.clickable(enabled = editable) {
                    prompt = Prompt.CONVERT
                }.padding(vertical = 14.dp), color = Ink.link)
                Label(draft.body, 16, lines = Int.MAX_VALUE, height = 24)
            } else {
                val height = with(LocalDensity.current) { (viewport - header - footer).toDp() }
                val editorBounds = remember { BringIntoViewRequester() }
                var editingBody by remember { mutableStateOf(false) }
                LaunchedEffect(editingBody, viewport, header) {
                    // Reveal the formatting bar too, not just the line with the cursor.
                    if (editingBody) editorBounds.bringIntoView()
                }
                SignatureInput(inputs.editor, editable, stringResource(R.string.out_body),
                    modifier = Modifier.height(maxOf(216.dp, height)).bringIntoViewRequester(editorBounds)
                        .onFocusChanged { editingBody = it.hasFocus }, signature = inputs.signature)
            }
            Row(Modifier.fillMaxWidth().heightIn(min = 60.dp).onSizeChanged { footer = it.height },
                verticalAlignment = Alignment.CenterVertically) {
                if (writer.saved && !writer.dirty) {
                    Label(stringResource(if (writer.serverDraft) R.string.out_draft else R.string.out_saved),
                        13, Modifier.weight(1f), color = Ink.muted, lines = 2)
                } else Spacer(Modifier.weight(1f))
                if (!writer.busy) Action(Glyph.Trash, R.string.out_delete, Ink.error) { prompt = Prompt.DISCARD }
            }
        }
    }
    val close = { prompt = null }
    when (prompt) {
        Prompt.SEND -> WriteDialog(R.string.out_confirm, close) {
            for ((label, value) in listOf(R.string.out_from to draft.from, R.string.out_to to draft.to,
                R.string.out_cc to draft.cc, R.string.out_subject to draft.subject)) {
                if (value.isBlank() && label == R.string.out_cc) continue
                Column {
                    Label(stringResource(label), 14, color = Ink.muted)
                    Label(value, 16, lines = Int.MAX_VALUE, weight = FontWeight.Medium)
                }
            }
            DraftAttachments(writer, draft, removable = false)
            PrimaryButton(stringResource(R.string.out_confirm_send)) { close(); writer.send() }
        }
        Prompt.DISCARD -> WriteDialog(R.string.out_delete_title, close) {
            Label(stringResource(R.string.out_delete_info), 15, lines = Int.MAX_VALUE)
            PrimaryButton(stringResource(R.string.out_confirm_delete)) { close(); writer.discard() }
        }
        Prompt.CONVERT -> WriteDialog(R.string.out_convert, close) {
            Label(stringResource(R.string.out_convert_warning), 15, lines = Int.MAX_VALUE)
            PrimaryButton(stringResource(R.string.out_conversion)) { close(); inputs.convert() }
        }
        null -> Unit
    }
}

@Composable
internal fun EditorField(label: Int, state: TextFieldState, enabled: Boolean, modifier: Modifier = Modifier) {
    val name = stringResource(label)
    val email = label == R.string.out_to || label == R.string.out_cc
    var focused by remember(state) { mutableStateOf(false) }
    val shape = RoundedCornerShape(12.dp)
    // A decorator shares focus and tap handling with its BasicTextField,
    // including the label and the padding around an empty address.
    BasicTextField(
        state = state, enabled = enabled, lineLimits = TextFieldLineLimits.SingleLine,
        keyboardOptions = KeyboardOptions(keyboardType = if (email) KeyboardType.Email else KeyboardType.Text),
        cursorBrush = SolidColor(Ink.link),
        textStyle = TextStyle(color = Ink.primary, fontSize = 16.sp, lineHeight = 23.sp,
            fontWeight = if (email) FontWeight.Normal else FontWeight.SemiBold),
        modifier = Modifier.padding(bottom = 7.dp).fillMaxWidth().then(modifier)
            .onFocusChanged { focused = it.isFocused }.semantics { contentDescription = name }
            .background(Ink.top, shape).border(if (focused) 1.5.dp else 1.dp, if (focused) Ink.link else Ink.line, shape),
        decorator = { input ->
            Row(Modifier.fillMaxWidth().heightIn(min = 50.dp).padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically) {
                Label(name, 14, Modifier.widthIn(min = 68.dp), color = if (focused) Ink.link else Ink.muted)
                Box(Modifier.weight(1f)) { input() }
            }
        },
    )
}
