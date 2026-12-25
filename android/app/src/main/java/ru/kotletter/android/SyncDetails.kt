package ru.kotletter.android

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.draw.clip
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
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import bridge.Mailbox
import org.json.JSONObject

// Diagnostic counters are optional. A failed statistics read must never
// invalidate a saved login or prevent reading the local inbox.
internal fun Mailbox.snapshot(details: Boolean = false): InboxSnapshot? = try {
    val data = JSONObject((if (details) summary() else counters()).decodeToString())
    InboxSnapshot(
        data.getInt("loaded"), data.getInt("server"), data.getInt("skipped"), data.getInt("headersOnly"),
        data.folderSnapshots(), data.optInt("pendingFlags"), data.optInt("pendingMoves"),
    )
} catch (_: Exception) { null }

internal fun Mailbox.measurement(): SyncProgress? = try {
    val data = JSONObject(progress().decodeToString())
    SyncProgress(
        data.getBoolean("running"), data.getBoolean("success"), data.getInt("processed"),
        data.getInt("loaded"), data.getInt("server"), data.getLong("elapsedMs"), data.getLong("downloadMs"),
        data.optString("folder"), data.optString("diagnostic"), data.optString("checkingFolder"),
        data.optBoolean("interrupted"), data.optBoolean("reconnecting"),
        GmailCheck.parse(data.optString("gmailCheck")), data.optBoolean("gmailUncached"),
        data.optJSONObject("move")?.let {
            MoveProgress(it.getInt("Moved"), it.getInt("Total"), it.getInt("Updated"),
                it.getInt("UpdateTotal"), it.optLong("ElapsedMs"))
        },
    )
} catch (_: Exception) { null }

internal fun gmailCheckLabel(reason: GmailCheck): Int = when (reason) {
    GmailCheck.UNCHANGED -> R.string.gmail_check_unchanged
    GmailCheck.MISSING -> R.string.gmail_check_missing
    GmailCheck.INVALID -> R.string.gmail_check_invalid
    GmailCheck.PENDING -> R.string.gmail_check_pending
    GmailCheck.INCOMPLETE -> R.string.gmail_check_incomplete
    GmailCheck.UNAVAILABLE -> R.string.gmail_check_unavailable
    GmailCheck.MISMATCH -> R.string.gmail_check_mismatch
    GmailCheck.SERVER -> R.string.gmail_check_server
    GmailCheck.REVISION -> R.string.gmail_check_revision
    GmailCheck.LOCAL -> R.string.gmail_check_local
}

@Composable
internal fun number(value: Int) = String.format(LocalSettings.current.language.locale, "%,d", value)

@Composable
internal fun elapsed(ms: Long): String {
    val language = LocalSettings.current.language
    if (ms >= 60_000) return elapsedText(ms, language == AppLanguage.ENGLISH)
    return stringResource(R.string.sync_seconds, String.format(language.locale, "%.3f", ms / 1000.0))
}

@Composable
internal fun MoveMeter(moves: MoveProgress) {
    val updating = moves.updateTotal > 0
    val done = if (updating) moves.updated else moves.moved
    val total = if (updating) moves.updateTotal else moves.total
    if (total <= 0) return
    Label(stringResource(if (updating) R.string.rules_updating else R.string.rules_confirmed,
        number(done), number(total)), 14, color = Ink.link, lines = 2)
    Box(Modifier.fillMaxWidth().height(5.dp).clip(RoundedCornerShape(3.dp)).background(Ink.line)) {
        Box(Modifier.fillMaxWidth((done.toFloat() / total).coerceIn(0f, 1f)).fillMaxHeight().background(Ink.blue))
    }
    if (done < total) estimateSeconds(total - done, done, moves.ms)?.let {
        Label(stringResource(R.string.sync_estimate, estimateText(it,
            LocalSettings.current.language == AppLanguage.ENGLISH)), 13, color = Ink.muted)
    }
}

@Composable
private fun Counts(model: InboxModel, compact: Boolean) {
    if (model.waitingForSync) {
        Label(stringResource(R.string.sync_waiting), if (compact) 14 else 16, color = Ink.muted, lines = 2)
    }
    model.progress?.takeIf { it.running }?.moves?.let {
        MoveMeter(it)
        return
    }
    val snapshot = model.snapshot
    val live = model.progress?.takeIf { it.running && it.server >= 0 && it.loaded >= 0 }
    val loaded = live?.loaded ?: snapshot?.loaded
    val server = live?.server ?: snapshot?.server
    if (loaded == null || server == null || server < 0) {
        Label(stringResource(if (model.syncing) R.string.syncing else R.string.sync_unknown), 14, color = Ink.muted)
        return
    }
    val partial = (snapshot?.headers ?: 0).coerceAtLeast(0)
    val missingBodies = if (model.loadingLarge) (partial - (live?.processed ?: 0)).coerceAtLeast(0) else partial
    val remaining = (server - loaded - (snapshot?.skipped ?: 0)).coerceAtLeast(0) + missingBodies
    Label(
        stringResource(R.string.sync_loaded, number(loaded), number(server)), if (compact) 14 else 20,
        weight = FontWeight.SemiBold, lines = 2,
    )
    if (!compact || remaining > 0) {
        Label(stringResource(R.string.sync_pending, number(remaining)), if (compact) 13 else 16, color = Ink.muted)
    }
    if (snapshot != null && snapshot.pendingMoves > 0) {
        Label(stringResource(R.string.ops_pending, snapshot.pendingMoves), 13, color = Ink.link, lines = 2)
    }
    if (snapshot != null && snapshot.pendingFlags > 0) {
        Label(stringResource(R.string.pending_marks, snapshot.pendingFlags), 13, color = Ink.link, lines = 2)
    }
    if (live?.reconnecting == true && !model.stopping) {
        Label(stringResource(R.string.sync_reconnecting), if (compact) 13 else 15, color = Ink.link, lines = 3)
    } else if (model.mode == SyncMode.ENABLED && model.syncing && remaining > 0 && !model.loadingLarge) {
        val eta = live?.let { estimateSeconds(remaining, it.processed, it.elapsedMs) }
        val active = model.progress?.takeIf { it.running }
        val english = LocalSettings.current.language == AppLanguage.ENGLISH
        val text = when {
            active != null && active.checkingFolder.isNotBlank() ->
                stringResource(R.string.sync_folder_check, displayFolder(active.checkingFolder),
                    elapsedText(active.elapsedMs, english))
            eta != null -> stringResource(R.string.sync_estimate, estimateText(eta, english))
            active != null && active.processed == 0 && loaded > 0 ->
                stringResource(R.string.sync_resume_check, elapsedText(active.elapsedMs, english))
            else -> stringResource(R.string.sync_estimating)
        }
        Label(text, if (compact) 13 else 15, color = Ink.link, lines = 2)
    }
    if (!compact && server > 0) {
        Box(Modifier.fillMaxWidth().height(6.dp).clip(RoundedCornerShape(3.dp)).background(Ink.paper)) {
            Box(Modifier.fillMaxWidth(((loaded - missingBodies).toFloat() / server).coerceIn(0f, 1f))
                .fillMaxHeight().background(Ink.blue))
        }
    }
    if (!compact && snapshot != null && !model.syncing) {
        if (snapshot.skipped > 0) Label(stringResource(R.string.sync_omitted, number(snapshot.skipped)), 15, color = Ink.error)
        if (snapshot.headers > 0) Label(stringResource(R.string.sync_headers, number(snapshot.headers)), 15, color = Ink.muted)
    }
}

@Composable
internal fun SyncStrip(model: InboxModel, showDetails: () -> Unit) {
    val snapshot = model.snapshot
    val importing = model.syncing && model.initialDownload
    // The folder title always opens full statistics. Reserve a second strip
    // for work that needs attention, not a permanent "Remaining 0" counter.
    if (!importing && !model.waitingForSync && !model.stopping && !model.loadingLarge &&
        model.mode == SyncMode.ENABLED && model.progress?.moves == null &&
        (snapshot?.pendingMoves ?: 0) == 0 && model.progress?.reconnecting != true) return
    val label = stringResource(R.string.sync_details)
    Row(Modifier.fillMaxWidth().background(Ink.top), verticalAlignment = Alignment.CenterVertically) {
        Row(
            Modifier.weight(1f).semantics { contentDescription = label }
                .clickable(role = Role.Button, onClick = showDetails)
                .padding(start = 20.dp, end = 12.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Column(Modifier.weight(1f)) {
                Counts(model, compact = true)
                if (model.mode == SyncMode.PAUSED && (snapshot?.pendingFlags ?: 0) > 0) {
                    Label(stringResource(R.string.marks_paused), 12, color = Ink.muted, lines = 3)
                }
            }
            when {
                model.stopping -> Label(stringResource(R.string.sync_stopping), 13, color = Ink.muted)
                model.mode == SyncMode.PAUSED -> Label(stringResource(R.string.sync_paused), 13, color = Ink.link)
                model.syncing -> Label(stringResource(R.string.sync_active), 13, color = Ink.link)
                else -> Icon(Glyph.Forward, Ink.link, 20)
            }
        }
        if (model.syncing && model.mode == SyncMode.MANUAL) {
            Action(Glyph.Clear, R.string.cancel, onClick = model::cancelSync)
        }
    }
}

@Composable
private fun Stat(label: Int, value: String) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Label(stringResource(label), 15, Modifier.weight(1f), color = Ink.muted, lines = 2)
        Label(value, 16, weight = FontWeight.SemiBold)
    }
}

@Composable
internal fun SyncDetails(model: InboxModel, close: () -> Unit) {
    BackHandler(onBack = close)
    val snapshot = model.snapshot
    val progress = model.progress
    var comparison by remember(model.syncing) { mutableStateOf(false) }
    // A complete UID list can still contain header-only messages. Check bodies
    // on the details screen, never on the routine scheduled background check.
    LaunchedEffect(model.syncing, snapshot, model.mode) {
        if (!model.syncing && model.mode == SyncMode.ENABLED && snapshot != null &&
            snapshot.headers < 0 && allMessagesAccountedFor(snapshot.server, snapshot.loaded, snapshot.skipped)
        ) model.compare()
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        Row(
            Modifier.fillMaxWidth().padding(horizontal = 6.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Action(Glyph.Back, R.string.back, onClick = close)
            Label(stringResource(R.string.sync_details), 19, Modifier.weight(1f), weight = FontWeight.Bold)
            if (model.canRefresh) Action(Glyph.Refresh, R.string.sync_now, onClick = model::refreshManually)
        }
        Column(
            Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Column(Modifier.fillMaxWidth().background(Ink.top, RoundedCornerShape(18.dp)).padding(18.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Label(stringResource(R.string.sync_selected, snapshot?.folders?.count { it.remote.isNotEmpty() } ?: 0), 14,
                    color = Ink.link, weight = FontWeight.Medium)
                Counts(model, compact = false)
            }
            if (model.mode == SyncMode.PAUSED || model.stopping) {
                Label(stringResource(when {
                    model.stopping && model.loadingLarge -> R.string.sync_stopping_large
                    model.stopping -> R.string.sync_stopping
                    else -> R.string.sync_paused
                }),
                    18, weight = FontWeight.SemiBold)
            } else if (model.syncing || progress?.success == true) {
                Label(stringResource(when {
                    model.loadingLarge -> R.string.sync_downloading_large
                    model.syncing -> R.string.sync_active
                    else -> R.string.sync_last
                }),
                    18, weight = FontWeight.SemiBold)
                if (progress != null) {
                    if (model.syncing && progress.folder.isNotBlank() && progress.checkingFolder.isBlank()) {
                        Label(displayFolder(progress.folder), 15, color = Ink.link, lines = 2)
                    }
                    Stat(R.string.sync_received, number(progress.processed))
                    Stat(R.string.sync_duration, elapsed(progress.elapsedMs))
                    progress.gmailCheck?.let {
                        Label(stringResource(gmailCheckLabel(it)), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                    }
                    if (progress.gmailUncached) {
                        Label(stringResource(R.string.gmail_check_unsaved), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                    }
                    if (progress.success && progress.processed > 0 && progress.downloadMs > 0) {
                        Stat(R.string.sync_download_time, elapsed(progress.downloadMs))
                    }
                    val duration = if (model.mode == SyncMode.MANUAL) progress.downloadMs else progress.elapsedMs
                    if (progress.processed > 0 && duration > 0) {
                        val rate = progress.processed * 1000.0 / duration
                        Stat(R.string.sync_rate, stringResource(R.string.sync_per_second, String.format(LocalSettings.current.language.locale, "%.2f", rate)))
                    }
                }
            }
            model.problem?.let { message ->
                if (message == R.string.sync_interrupted && model.mode == SyncMode.ENABLED) {
                    val transfers by BackgroundSync.transfers.collectAsState()
                    val queue by BackgroundSync.queue.collectAsState()
                    val queued = queue.atCapacity(transfers.values.count { it.running })
                    Label(stringResource(if (queued) R.string.sync_queued else message),
                        15, color = Ink.link, lines = Int.MAX_VALUE)
                } else {
                    Label(stringResource(message), 15, color = Ink.problem(message), lines = Int.MAX_VALUE)
                    if (progress != null && !progress.success && progress.diagnostic.isNotBlank()) {
                        Label(progress.diagnostic, 13, color = Ink.muted, lines = 3)
                    }
                }
            }
            when {
                model.stopping -> Unit
                model.mode == SyncMode.ENABLED -> {
                    if (!model.syncing && (snapshot?.headers ?: 0) > 0) {
                        PrimaryButton(stringResource(R.string.sync_large), model::loadLarge)
                        Label(stringResource(R.string.sync_large_help), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                    } else if (model.comparing) {
                        Label(stringResource(R.string.sync_checking), 14, color = Ink.muted)
                    }
                    PrimaryButton(stringResource(R.string.sync_pause), model::pause)
                    Label(stringResource(R.string.sync_automatic), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                    if (model.syncing) NotificationOption()
                }
                model.mode == SyncMode.PAUSED ->
                    PrimaryButton(stringResource(R.string.sync_resume), model::startFull)
                model.syncing -> PrimaryButton(stringResource(R.string.cancel), model::cancelSync)
                else -> {
                    PrimaryButton(stringResource(R.string.sync_all), model::startFull)
                    Label(stringResource(R.string.sync_scope), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                }
            }
            if (!model.syncing && snapshot != null) {
                Label(
                    stringResource(R.string.sync_compare), 15,
                    Modifier.clickable(role = Role.Button) {
                        comparison = !comparison
                        if (comparison) model.compare()
                    }.padding(vertical = 12.dp),
                    color = Ink.link, weight = FontWeight.SemiBold,
                )
                if (comparison) {
                    when {
                        model.comparing -> Label(stringResource(R.string.sync_comparing), 14)
                        model.comparisonFailed -> Label(stringResource(R.string.sync_unknown), 14, color = Ink.error)
                        snapshot.headers >= 0 -> {
                            Label(stringResource(R.string.sync_codes_help), 13, color = Ink.muted, lines = Int.MAX_VALUE)
                            snapshot.folders.filter { it.remote.isNotEmpty() }.forEach { folder -> ComparisonRow(folder) }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ComparisonRow(folder: FolderSnapshot) {
    Column(
        Modifier.fillMaxWidth().background(Ink.top, RoundedCornerShape(16.dp)).padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Label(displayFolder(folder.local), 16, weight = FontWeight.SemiBold, lines = Int.MAX_VALUE)
        Label(folder.remote, 13, color = Ink.muted, lines = Int.MAX_VALUE)
        val details = listOf(
            stringResource(R.string.sync_loaded, number(folder.loaded), if (folder.server < 0) "?" else number(folder.server)),
            stringResource(R.string.sync_unread, number(folder.unread)),
            stringResource(R.string.sync_incomplete, number(folder.skipped), number(folder.headers)),
            stringResource(R.string.sync_folder_code, folder.validity.toString()),
            stringResource(R.string.sync_uid_code, folder.ids),
            stringResource(R.string.sync_flag_code, folder.flags),
            stringResource(R.string.sync_content_code, folder.content),
        )
        Label(details.joinToString("\n"), 14, Modifier.semantics {
            contentDescription = "IMAP " + folder.remote
        }, lines = Int.MAX_VALUE)
    }
}

@Composable
private fun NotificationOption() {
    if (Build.VERSION.SDK_INT < 33) return
    val context = LocalContext.current
    val permission = Manifest.permission.POST_NOTIFICATIONS
    var visible by remember { mutableStateOf(context.checkSelfPermission(permission) != PackageManager.PERMISSION_GRANTED) }
    val prompt = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { visible = !it }
    if (visible) Label(stringResource(R.string.sync_notify), 15,
        Modifier.clickable(role = Role.Button) { prompt.launch(permission) }.padding(vertical = 10.dp),
        color = Ink.link, lines = 2)
}
