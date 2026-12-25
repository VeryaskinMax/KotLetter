package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun ComposeButton(modifier: Modifier, writer: MailWriter) {
    val shape = RoundedCornerShape(18.dp)
    Row(modifier.shadow(6.dp, shape).clip(shape).background(Ink.blue)
        .clickable(enabled = !writer.busy, role = Role.Button) { writer.begin("new") }
        .padding(horizontal = 20.dp, vertical = 16.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
        Icon(Glyph.Pencil, Color.White, 21)
        Label(stringResource(R.string.out_write), 16, color = Color.White, weight = FontWeight.SemiBold)
    }
}

@Composable
internal fun ReplyActions(model: InboxModel, letter: Letter) {
    val writer = model.writer
    Action(Glyph.Reply, R.string.out_reply, Ink.link, enabled = !writer.busy) { writer.begin("reply", letter.id) }
    Action(Glyph.ReplyAll, R.string.out_reply_all, Ink.link, enabled = !writer.busy) { writer.begin("replyAll", letter.id) }
    Action(Glyph.ForwardMail, R.string.out_forward, Ink.link, enabled = !writer.busy) { writer.begin("forward", letter.id) }
}

@Composable
internal fun ImportDraftDialog(item: DraftRow, dismiss: () -> Unit, open: () -> Unit) {
    WriteDialog(R.string.out_import_title, dismiss) {
        Label(item.subject, 16, weight = FontWeight.Medium, lines = 3)
        Label(stringResource(R.string.out_import_info), 15, lines = Int.MAX_VALUE)
        PrimaryButton(stringResource(R.string.out_import_open), open)
    }
}

@Composable
internal fun DraftRows(writer: MailWriter) {
    var remote by remember { mutableStateOf<DraftRow?>(null) }
    remote?.let { item ->
        ImportDraftDialog(item, { remote = null }) {
            remote = null
            writer.begin("draft", key = item.key)
        }
    }
    val drafts = writer.rows
    var confirmation by remember { mutableStateOf<Map<String, String>?>(null) }
    DisposableEffect(writer) { onDispose { writer.clearDraftSelection() } }
    BackHandler(enabled = writer.selectingDrafts, onBack = writer::clearDraftSelection)
    confirmation?.let { batch ->
        WriteDialog(R.string.cleanup_delete_drafts, { confirmation = null }) {
            Label(stringResource(R.string.cleanup_draft_confirm, batch.size), 15, lines = Int.MAX_VALUE)
            PrimaryButton(stringResource(R.string.cleanup_delete_drafts)) {
                confirmation = null
                writer.deleteSelectedDrafts(batch)
            }
        }
    }
    if (writer.selectingDrafts) {
        Row(Modifier.fillMaxWidth().background(Ink.top), verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Clear, R.string.ops_clear, onClick = writer::clearDraftSelection)
            Label(stringResource(R.string.ops_selected, writer.draftSelection.size), 15, Modifier.weight(1f),
                weight = FontWeight.SemiBold, lines = 2)
            Label(stringResource(R.string.folders_all), 14, Modifier.clickable(role = Role.Button,
                onClick = writer::selectAllDrafts).padding(12.dp), color = Ink.link)
            Action(Glyph.Trash, R.string.cleanup_delete_drafts, Ink.error) { confirmation = writer.draftSelection }
        }
    }
    when {
        writer.listFailed -> Notice(R.string.failure, R.string.retry, writer::retryList)
        drafts == null -> Notice(R.string.loading)
        drafts.isEmpty() -> Notice(R.string.out_none)
        else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = PaddingValues(bottom = 100.dp)) {
            items(drafts, key = { it.key }) { row ->
                val chosen = writer.draftSelection[row.key] == row.revision
                val pick: (() -> Unit)? = if (row.pending || BuildConfig.DEMO) null else ({ writer.toggleDraft(row) })
                Row(Modifier.fillMaxWidth().background(if (chosen) Ink.top else Ink.paper)
                    .semantics { if (writer.selectingDrafts) selected = chosen }
                    .combinedClickable(
                        enabled = !writer.busy && !(writer.selectingDrafts && row.pending),
                        role = Role.Button, onLongClickLabel = stringResource(R.string.ops_choose), onLongClick = pick,
                    ) {
                    if (writer.selectingDrafts) writer.toggleDraft(row)
                    else if (row.pending) writer.inspect(writer.pending.firstOrNull { it.key == row.key })
                    else if (!row.local) remote = row
                    else writer.begin("draft", key = row.key)
                }.padding(horizontal = 18.dp, vertical = 14.dp),
                    horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                    Box(Modifier.background(if (chosen) Ink.blue else Ink.top, RoundedCornerShape(14.dp)).size(42.dp),
                        contentAlignment = Alignment.Center) {
                        if (chosen) Icon(Glyph.Check, Color.White) else Icon(Glyph.Drafts, Ink.link)
                    }
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Label(row.to.ifBlank { stringResource(R.string.out_no_to) }, 16, Modifier.weight(1f),
                                weight = FontWeight.SemiBold)
                            if (row.attachmentCount > 0) {
                                AttachmentCount(row.attachmentCount)
                                Spacer(Modifier.width(8.dp))
                            }
                            Label(sentAt(row.date), 13, color = Ink.muted)
                        }
                        Label(row.subject.ifBlank { stringResource(R.string.no_subject) }, 15, weight = FontWeight.Medium)
                        if (row.body.isNotBlank()) Label(row.body.trim(), 14, color = Ink.muted, lines = 2)
                        val state = when {
                            row.pending -> R.string.out_uncertain
                            !row.local -> R.string.out_remote
                            row.synced -> R.string.out_synced
                            else -> R.string.out_local
                        }
                        Label(stringResource(state), 13, color = if (row.pending) Ink.error else Ink.link)
                    }
                }
                Divider(74)
            }
        }
    }
}

@Composable
internal fun SubmissionBanner(writer: MailWriter) {
    val pending = writer.pending.firstOrNull() ?: return
    Label(stringResource(R.string.out_uncertain) + " · " + stringResource(R.string.out_check), 15,
        Modifier.fillMaxWidth().background(Ink.top).clickable { writer.inspect(pending) }.padding(16.dp),
        color = Ink.error, lines = 3)
}

@Composable
internal fun WriteDialog(title: Int, close: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    MailDialog(onDismissRequest = close) {
        Column(Modifier.fillMaxWidth().background(Ink.paper, RoundedCornerShape(22.dp))
            .verticalScroll(rememberScrollState()).padding(22.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Label(stringResource(title), 20, weight = FontWeight.Bold, lines = 3)
            content()
            Label(stringResource(R.string.cancel), 16,
                Modifier.align(Alignment.CenterHorizontally).clickable(role = Role.Button, onClick = close)
                    .padding(horizontal = 20.dp, vertical = 12.dp), color = Ink.link)
        }
    }
}

@Composable
internal fun WriterDialogs(writer: MailWriter) {
    val item = writer.selected
    if (item == null) {
        if (writer.busy) MailDialog(onDismissRequest = {}) {
            Label(stringResource(writer.progress), 16, Modifier.background(Ink.paper, RoundedCornerShape(20.dp))
                .padding(24.dp), lines = 3)
        }
        return
    }
    var decision by remember(item) { mutableStateOf<Boolean?>(null) }
    val sent = decision
    if (sent != null) {
        WriteDialog(R.string.out_resolve, { decision = null }) {
            Label(stringResource(if (sent) R.string.out_sent_warning else R.string.out_return_warning), 15, lines = Int.MAX_VALUE)
            PrimaryButton(stringResource(if (sent) R.string.out_as_sent else R.string.out_as_draft)) {
                decision = null
                writer.resolve(sent)
            }
        }
        return
    }
    WriteDialog(R.string.out_uncertain, { writer.inspect(null) }) {
        Label(item.to, 15, lines = Int.MAX_VALUE)
        Label(item.subject, 16, weight = FontWeight.Medium, lines = Int.MAX_VALUE)
        Label(stringResource(R.string.out_check_info), 15, lines = Int.MAX_VALUE)
        if (writer.error != 0) Label(stringResource(writer.error), 15, color = Ink.problem(writer.error), lines = Int.MAX_VALUE)
        if (writer.busy) Label(stringResource(writer.progress), 15, color = Ink.muted)
        else {
            PrimaryButton(stringResource(R.string.out_check), writer::checkSubmission)
            writer.verified?.let { found ->
                Label(stringResource(if (found) R.string.out_found else R.string.out_not_found), 15, lines = Int.MAX_VALUE)
                PrimaryButton(stringResource(R.string.out_as_sent)) { decision = true }
                if (!found) PrimaryButton(stringResource(R.string.out_as_draft)) { decision = false }
            }
        }
    }
}
