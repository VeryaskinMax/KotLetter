package ru.kotletter.android

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import bridge.FolderCleanup
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay

internal class CleanupAction(val profile: Account, val path: String) {
    val purge = path == TRASH
    var plan by mutableStateOf<FolderCleanup?>(null)
    var job: Job? = null
    var waiting by mutableStateOf(false)
    var running by mutableStateOf(false)
    var finished by mutableStateOf(false)
    var error by mutableStateOf<Int?>(null)
}

internal fun cleanupLabel(path: String) =
    if (path == TRASH) R.string.cleanup_empty_trash else R.string.cleanup_move_all

@Composable
internal fun CleanupDialog(model: InboxModel, action: CleanupAction) {
    val trash = action.purge
    val title = stringResource(cleanupLabel(action.path))
    val plan = action.plan
    val count = plan?.count()?.toInt() ?: 0
    val failure = action.error
    MailDialog(onDismissRequest = model::dismissCleanup) {
        Column(Modifier.fillMaxWidth().background(Ink.paper, RoundedCornerShape(22.dp))
            .verticalScroll(rememberScrollState()).padding(22.dp), verticalArrangement = Arrangement.spacedBy(14.dp)) {
            Label(title, 20, weight = FontWeight.Bold, lines = Int.MAX_VALUE)
            Label(action.profile.address, 15, color = Ink.link, lines = Int.MAX_VALUE)
            val aliases = action.profile.folderNames
            val source = displayFolder(action.path, aliases)
            Label(if (trash) source else source + " → " + displayFolder(TRASH, aliases),
                16, weight = FontWeight.Medium, lines = Int.MAX_VALUE)
            when {
                action.waiting -> Label(stringResource(R.string.sync_waiting), 15, color = Ink.muted, lines = 3)
                plan == null && failure == null -> Label(stringResource(R.string.loading), 15)
                plan != null && count == 0 -> Label(stringResource(R.string.cleanup_empty), 15, lines = Int.MAX_VALUE)
                plan != null && trash && (action.running || action.finished) -> {
                    var deleted by remember(action) { mutableIntStateOf(0) }
                    LaunchedEffect(action, action.running) {
                        while (action.running) {
                            deleted = plan.deleted().toInt()
                            delay(350)
                        }
                    }
                    val total = if (action.finished) plan.deleted().toInt() else deleted
                    Label(stringResource(R.string.cleanup_progress, number(total), number(count)), 16, lines = 3)
                }
                action.running -> Label(stringResource(R.string.cleanup_moving), 15, lines = 3)
                action.finished && failure == null ->
                    Label(stringResource(R.string.cleanup_queued, number(count)), 15, lines = Int.MAX_VALUE)
                failure == null -> {
                    Label(stringResource(if (trash) R.string.cleanup_confirm_purge else R.string.cleanup_confirm_move,
                        number(count)), 15, color = if (trash) Ink.error else Ink.primary, lines = Int.MAX_VALUE)
                    PrimaryButton(if (trash) title else stringResource(R.string.ops_trash)) { model.confirmCleanup(action) }
                }
            }
            if (failure != null) Label(stringResource(failure), 15, color = Ink.error, lines = Int.MAX_VALUE)
            if (!action.running) {
                val close = action.finished || failure != null || (plan != null && count == 0)
                Label(stringResource(if (close) R.string.close else R.string.cancel), 16,
                    Modifier.align(Alignment.CenterHorizontally)
                        .clickable(role = Role.Button, onClick = model::dismissCleanup)
                        .padding(horizontal = 20.dp, vertical = 12.dp), color = Ink.link)
            }
        }
    }
}
