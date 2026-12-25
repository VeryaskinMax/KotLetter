package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun Reader(letter: Letter, model: InboxModel) {
    val preferText = LocalSettings.current.preferText
    var html by rememberSaveable { mutableStateOf(!preferText && letter.html.isNotBlank()) }
    var failed by remember { mutableStateOf(false) }
    var attachments by rememberSaveable { mutableStateOf(false) }
    var showThread by rememberSaveable { mutableStateOf(false) }
    if (model.showingSender) {
        SenderMessages(model, letter)
        return
    }
    if (showThread && model.conversation.size > 1) {
        ConversationScreen(model, letter, { showThread = false }) { member ->
            showThread = false
            if (member.id != letter.id) model.openMember(member)
        }
        return
    }
    // Register on the reader destination. Nested dialogs and thread lists
    // have their own Back handler and must close before leaving the message.
    BackHandler(onBack = model::backFromReader)
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Action(Glyph.Back, R.string.back, onClick = model::backFromReader)
            Label(displayFolder(model.actionFolder), 16, Modifier.weight(1f), weight = FontWeight.SemiBold)
            if (letter.seen || BuildConfig.DEMO) {
                Action(Glyph.Envelope, R.string.mark_unread) { model.toggleSeen(letter) }
            } else {
                Action(Glyph.Read, R.string.mark_read, Ink.link) { model.toggleSeen(letter) }
            }
            Star(letter) { model.toggleStar(letter) }
            if (!BuildConfig.DEMO) {
                Action(Glyph.Move, R.string.ops_move) { model.actions.pickTarget(listOf(letter)) }
                if (model.actionFolder != TRASH) Action(Glyph.Trash, R.string.ops_trash, Ink.error) {
                    model.actions.trash(listOf(letter))
                }
            }
        }
        Divider()
        if (!BuildConfig.DEMO || letter.html.isNotBlank() || letter.attachments.isNotEmpty()) {
            Row(Modifier.fillMaxWidth().background(Ink.top).horizontalScroll(rememberScrollState())
                .padding(horizontal = 4.dp), verticalAlignment = Alignment.CenterVertically) {
                if (!BuildConfig.DEMO) {
                    ReplyActions(model, letter)
                    if (model.conversation.size > 1) {
                        ConversationButton(model.conversation, letter) { showThread = true }
                    }
                }
                if (letter.attachments.isNotEmpty()) {
                    val count = letter.attachments.count { !it.inline }
                    val label = if (count > 0) stringResource(R.string.attachment_count, count)
                        else stringResource(R.string.inline_file)
                    Row(Modifier.heightIn(min = 48.dp).semantics { contentDescription = label }
                        .clickable(role = Role.Button) { attachments = true }.padding(horizontal = 9.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        Icon(Glyph.Attachment, Ink.link, 19)
                        if (count > 0) Label(number(count), 14, color = Ink.link)
                    }
                }
                if (letter.html.isNotBlank()) {
                    Row(Modifier.clip(RoundedCornerShape(9.dp)).background(Ink.wash)) {
                        for (rich in listOf(true, false)) {
                            val selected = html == rich
                            Box(Modifier.heightIn(min = 48.dp)
                                .selectable(selected, role = Role.Tab) { html = rich; failed = false }
                                .padding(horizontal = 2.dp, vertical = 6.dp)
                                .background(if (selected) Ink.paper else Ink.wash, RoundedCornerShape(8.dp))
                                .padding(horizontal = 10.dp), contentAlignment = Alignment.Center) {
                                Label(stringResource(if (rich) R.string.body_html else R.string.body_text), 13,
                                    color = if (selected) Ink.link else Ink.muted, weight = FontWeight.SemiBold)
                            }
                        }
                    }
                }
            }
        }
        if (!BuildConfig.DEMO) FlagStatus(model)
        if (html && letter.html.isNotBlank()) {
            BoxWithConstraints(Modifier.fillMaxWidth().weight(1f)) {
                Column(Modifier.fillMaxSize()) {
                    Column(Modifier.fillMaxWidth().heightIn(max = this@BoxWithConstraints.maxHeight * 0.44f)
                        .verticalScroll(rememberScrollState()).padding(horizontal = 14.dp, vertical = 6.dp)) {
                        LetterHeader(letter)
                        ReaderAttachments(letter, model)
                    }
                    Divider()
                    MailHtml(letter, model, Modifier.fillMaxWidth().weight(1f)) {
                        failed = true
                        html = false
                    }
                }
            }
        } else {
            Column(Modifier.fillMaxWidth().weight(1f).pointerInput(letter.id) {
                var distance = 0f
                detectHorizontalDragGestures(
                    onDragStart = { distance = 0f },
                    onDragEnd = { if (distance < -88.dp.toPx()) model.backFromReader() },
                ) { change, dx -> change.consume(); distance += dx }
            }.verticalScroll(rememberScrollState()).padding(horizontal = 14.dp, vertical = 8.dp)) {
                LetterHeader(letter)
                ReaderAttachments(letter, model)
                if (failed) Label(stringResource(R.string.show_html_error), 14, color = Ink.error, lines = 3)
                SelectionContainer {
                    val body = if (letter.headersOnly) stringResource(R.string.header_only)
                        else letter.body.ifBlank { stringResource(R.string.no_body) }
                    Label(body, 17, height = 26, lines = Int.MAX_VALUE)
                }
            }
        }
        if (!BuildConfig.DEMO) {
            Divider()
            Row(Modifier.fillMaxWidth().clickable(enabled = !model.editing, role = Role.Button) { model.showSender(true) }
                .heightIn(min = 48.dp).padding(horizontal = 16.dp), verticalAlignment = Alignment.CenterVertically) {
                Label(stringResource(if (letter.fromSent) R.string.sender_participants else R.string.sender_messages),
                    15, Modifier.weight(1f), color = Ink.link, weight = FontWeight.Medium, lines = 2)
                Icon(Glyph.Forward, Ink.link, 17)
            }
        }
    }
    if (attachments) Attachments(letter, model) { attachments = false }
}

@Composable
private fun LetterHeader(letter: Letter) {
    var expanded by rememberSaveable { mutableStateOf(false) }
    Column(Modifier.fillMaxWidth().clickable(role = Role.Button) { expanded = !expanded }) {
        Label(letter.subject.ifBlank { stringResource(R.string.no_subject) }, 18,
            weight = FontWeight.Bold, lines = if (expanded) Int.MAX_VALUE else 2, spacing = -0.25f)
        Row(Modifier.heightIn(min = 46.dp).padding(vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Avatar(letter, Modifier.size(34.dp))
            Column(Modifier.padding(horizontal = 9.dp).weight(1f)) {
                Label(letter.sender, 14, weight = FontWeight.SemiBold, lines = if (expanded) Int.MAX_VALUE else 1)
                if (expanded) Label(letter.address, 13, color = Ink.muted, lines = Int.MAX_VALUE)
                Label(sentAt(letter.date, full = true), 12, color = Ink.muted)
            }
            Icon(if (expanded) Glyph.Up else Glyph.Down, Ink.muted, 18)
        }
    }
}

@Composable
private fun FlagStatus(model: InboxModel) {
    val issue = model.problem
    if (issue == null && !model.waitingForSync) return
    val text = stringResource(issue ?: R.string.sync_waiting)
    Row(Modifier.fillMaxWidth().background(Ink.top).padding(horizontal = 16.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Label(text, 13, Modifier.weight(1f).padding(vertical = 8.dp),
            if (issue != null) Ink.problem(issue) else Ink.muted, lines = 3)
        if (model.canRefresh) {
            Action(Glyph.Refresh, R.string.sync_now, Ink.link, onClick = model::refreshManually)
        }
    }
}
