package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.*
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import kotlin.math.abs
import kotlin.math.roundToInt

@Composable
internal fun ActionDialogs(model: InboxModel) {
    val actions = model.actions
    BackHandler(enabled = actions.selecting && !model.editing) { actions.clear() }
    val prompt = actions.prompt ?: return
    if (prompt.kind == BatchKind.MOVE && prompt.target.isEmpty()) {
        val folders = model.localFolders
        val paths = remember(folders, prompt.folder) { folders.moveTargets(prompt.folder) }
        val ambiguous = folders.any { (path, folder) ->
            path != prompt.folder && path != DRAFTS && folder.sources > 1
        }
        MailDialog(onDismissRequest = actions::dismiss) {
            Column(Modifier.fillMaxWidth().background(Ink.paper, RoundedCornerShape(22.dp)).padding(18.dp)) {
                Label(stringResource(R.string.ops_pick), 20, weight = FontWeight.Bold, lines = 2)
                Label(stringResource(R.string.ops_selected, prompt.ids.size), 14, Modifier.padding(vertical = 10.dp), Ink.muted)
                LazyColumn(Modifier.weight(1f, fill = false)) {
                    if (ambiguous) item {
                        Label(stringResource(R.string.folders_move_help), 14,
                            Modifier.padding(bottom = 10.dp), color = Ink.muted, lines = Int.MAX_VALUE)
                    } else if (paths.isEmpty()) item {
                        Label(stringResource(R.string.ops_target_missing), 15, lines = Int.MAX_VALUE)
                    }
                    items(paths, key = { it.path }) { branch ->
                        val color = if (branch.path == TRASH) Ink.error else Ink.link
                        Row(Modifier.fillMaxWidth().clickable(role = Role.Button) {
                            actions.destination(branch.path)
                        }.heightIn(min = 52.dp).padding(start = (branch.depth.coerceAtMost(3) * 10).dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                            Icon(if (branch.path == TRASH) Glyph.Trash else Glyph.Folder, color)
                            Label(displayFolder(branch.path), 15, Modifier.weight(1f), lines = Int.MAX_VALUE)
                        }
                        Divider()
                    }
                }
                Label(stringResource(R.string.cancel), 16,
                    Modifier.align(Alignment.CenterHorizontally).clickable(onClick = actions::dismiss)
                        .padding(horizontal = 24.dp, vertical = 14.dp), Ink.link)
            }
        }
        return
    }
    val cancel = prompt.kind == BatchKind.CANCEL
    val trash = !cancel && prompt.target == TRASH
    val senders by produceState<List<String>>(emptyList(), prompt) {
        value = runCatching { model.suggestedSenders(prompt) }.getOrDefault(emptyList())
    }
    var create by remember(prompt) { mutableStateOf(false) }
    var history by remember(prompt) { mutableStateOf(false) }
    val title = when {
        cancel -> R.string.ops_cancel_title
        trash -> R.string.ops_trash_title
        else -> R.string.ops_title
    }
    WriteDialog(title, actions::dismiss) {
        Label(model.account?.address.orEmpty(), 14, color = Ink.muted, lines = 3)
        Label(stringResource(R.string.ops_selected, prompt.ids.size), 15)
        if (prompt.subject.isNotBlank()) Label(prompt.subject, 16, weight = FontWeight.Medium, lines = 5)
        Label(displayFolder(prompt.folder) + " → " + displayFolder(prompt.target), 15, color = if (trash) Ink.error else Ink.link, lines = 5)
        if (cancel || trash) Label(stringResource(if (cancel) R.string.ops_cancel_note else R.string.ops_trash_detail),
            14, lines = Int.MAX_VALUE)
        val valid = cancel || model.localFolders.canMoveTo(prompt.folder, prompt.target)
        if (valid && senders.isNotEmpty()) {
            ProfileCheck(if (prompt.target == SPAM) R.string.rules_offer_block else R.string.rules_offer,
                create, true) { create = it }
            if (create) {
                Label(senders.joinToString(", "), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                ProfileCheck(R.string.rules_offer_history, history, true) { history = it }
            }
        }
        when {
            !valid && (model.localFolders[prompt.target]?.sources ?: 0) > 1 ->
                Label(stringResource(R.string.folders_move_help), 15, color = Ink.error, lines = Int.MAX_VALUE)
            !valid -> Label(stringResource(R.string.ops_target_missing), 15, color = Ink.error, lines = 5)
            model.syncing || model.editing -> Label(stringResource(R.string.syncing), 15, color = Ink.muted)
            else -> PrimaryButton(stringResource(when {
                cancel -> R.string.ops_cancel
                trash -> R.string.ops_trash
                else -> R.string.ops_move
            })) { actions.confirm(if (create) senders else emptyList(), create && history) }
        }
    }
}

@Composable
internal fun SelectionBar(model: InboxModel, candidates: List<Letter> = model.inbox?.letters.orEmpty()) {
    val actions = model.actions
    val rows = actions.selected
    val seen = rows.all { it.seen }
    val important = rows.all { it.important }
    val available = candidates.filter { it.pendingMove.isEmpty() }
    Row(Modifier.fillMaxWidth().padding(horizontal = 6.dp), verticalAlignment = Alignment.CenterVertically) {
        Action(Glyph.Clear, R.string.ops_clear) { actions.clear() }
        Label(stringResource(R.string.ops_selected, rows.sumOf { it.members.size }), 17, Modifier.weight(1f), weight = FontWeight.Bold, lines = 2)
        if (model.editing) Label(stringResource(R.string.syncing), 13, color = Ink.muted)
    }
    Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Action(if (seen) Glyph.Envelope else Glyph.Read, if (seen) R.string.mark_unread else R.string.mark_read, Ink.link) {
            actions.mark(rows, !seen)
        }
        Action(Glyph.Star, if (important) R.string.unflag else R.string.flag, Ink.link, important) {
            actions.important(rows, !important)
        }
        Action(Glyph.Move, R.string.ops_move, Ink.link) { actions.pickTarget(rows) }
        if (model.folder != TRASH) Action(Glyph.Trash, R.string.ops_trash, Ink.error) { actions.trash(rows) }
        Label(stringResource(R.string.ops_all, available.sumOf { it.members.size }), 14,
            Modifier.clickable(enabled = !model.editing && available.isNotEmpty(), role = Role.Button) {
                actions.selectLoaded(available)
            }.padding(12.dp), color = Ink.link)
    }
}

@Composable
internal fun ActionRow(model: InboxModel, letter: Letter, hit: SearchHit? = null) {
    val actions = model.actions
    fun prepare() = hit == null || model.prepareResult(hit)
    val folder = hit?.folder ?: model.folder
    val inSelection = !actions.selecting || folder == model.folder
    val active = letter.id in actions.selection
    val queued = letter.pendingMove.isNotBlank()
    val trash = folder == TRASH
    val threshold = with(LocalDensity.current) { 82.dp.toPx() }
    val canSwipe = !actions.selecting && !queued && !model.editing && !BuildConfig.DEMO
    var offset by remember(letter, canSwipe) { mutableFloatStateOf(0f) }
    val swipe = if (!canSwipe) Modifier else Modifier.pointerInput(letter, folder, threshold) {
        detectHorizontalDragGestures(
            onDragCancel = { offset = 0f },
            onDragEnd = {
                val distance = offset
                offset = 0f
                if (distance >= threshold && prepare()) actions.mark(listOf(letter), !letter.seen)
                if (distance <= -threshold && prepare()) {
                    if (trash) actions.pickTarget(listOf(letter)) else actions.trash(listOf(letter))
                }
            }
        ) { change, delta ->
            change.consume()
            offset = (offset + delta).coerceIn(-threshold * 1.7f, threshold * 1.7f)
        }
    }
    Box(Modifier.fillMaxWidth().then(swipe)) {
        if (offset != 0f) {
            val right = offset > 0
            val tint = if (right || trash) Ink.blue else Color(0xFFBD3147)
            Box(Modifier.matchParentSize().background(tint.copy(alpha = if (abs(offset) >= threshold) 1f else .65f)),
                contentAlignment = if (right) Alignment.CenterStart else Alignment.CenterEnd) {
                Column(Modifier.width(88.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                    val icon = if (!right) (if (trash) Glyph.Move else Glyph.Trash)
                        else if (letter.seen) Glyph.Envelope else Glyph.Read
                    val label = if (!right) (if (trash) R.string.ops_move else R.string.ops_trash)
                        else if (letter.seen) R.string.ops_unseen else R.string.ops_seen
                    Icon(icon, Color.White)
                    Label(stringResource(label), 12, color = Color.White, lines = 2)
                }
            }
        }
        val row = Modifier.offset { IntOffset(offset.roundToInt(), 0) }.background(if (active) Ink.top else Ink.paper)
        val pick: (() -> Unit)? = if (BuildConfig.DEMO || queued) null else ({ if (prepare()) actions.toggle(letter) })
        val clickable = row.semantics { if (actions.selecting) selected = active }.combinedClickable(
            enabled = inSelection && !model.editing && (!queued || !actions.selecting),
            role = Role.Button, onLongClickLabel = stringResource(R.string.ops_choose), onLongClick = pick,
        ) {
            when {
                actions.selecting -> if (prepare()) actions.toggle(letter)
                hit != null -> model.openResult(hit)
                queued -> actions.cancel(letter)
                else -> model.open(letter)
            }
        }
        MailRow(letter, clickable, active, actions.selecting, hit?.let { displayFolder(it.folder, it.account.folderNames) },
            onThread = { if (prepare()) model.previewThread(letter) }) {
            if (prepare()) {
                if (letter.count > 1 || letter.members.singleOrNull() != letter.id) {
                    actions.important(listOf(letter), !letter.important)
                } else model.toggleStar(letter)
            }
        }
    }
}

@Composable
internal fun SelectedAvatar(selected: Boolean) {
    Box(Modifier.padding(top = 2.dp).size(46.dp).clip(CircleShape).background(if (selected) Ink.blue else Ink.wash),
        contentAlignment = Alignment.Center) {
        if (selected) Icon(Glyph.Check, Color.White) else Icon(Glyph.Envelope, Ink.muted)
    }
}
