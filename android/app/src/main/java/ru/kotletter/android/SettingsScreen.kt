package ru.kotletter.android

import android.os.Build
import android.text.format.Formatter
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import bridge.Bridge
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.text.DateFormat
import java.util.Date

private enum class Section(val title: Int, val icon: Glyph) {
    GENERAL(R.string.settings_general, Glyph.Tune),
    PROFILE(R.string.settings_profile, Glyph.Account),
    RULES(R.string.rules_title, Glyph.Rules),
    PRIVACY(R.string.settings_privacy, Glyph.Lock),
    DIAGNOSTICS(R.string.settings_diagnostics, Glyph.Diagnostics),
    UPDATES(R.string.updates_title, Glyph.Download),
}

@Composable
internal fun SettingsHome(model: InboxModel, close: () -> Unit, signOut: (Account) -> Unit) {
    var section by rememberSaveable { mutableStateOf<Section?>(null) }
    var adding by rememberSaveable { mutableStateOf(false) }
    var ordering by rememberSaveable { mutableStateOf(false) }
    var editingId by rememberSaveable { mutableStateOf<String?>(null) }
    val editing = model.profiles.firstOrNull { it.id == editingId }
    var sync by rememberSaveable { mutableStateOf(false) }
    when {
        section == Section.RULES -> { RulesScreen(model) { section = null }; return }
        adding -> { ProfileEditor(model, null) { adding = false }; return }
        ordering -> { ProfileOrderScreen(model) { ordering = false }; return }
        editing != null -> { ProfileEditor(model, editing) { editingId = null }; return }
        sync -> { SyncDetails(model) { sync = false }; return }
    }
    fun back() {
        model.dismissProfileCheck()
        when {
            model.checkingFolders -> model.cancelFolderCheck()
            section != null -> section = null
            else -> close()
        }
    }
    BackHandler(onBack = ::back)
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        Row(Modifier.padding(horizontal = 6.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = ::back)
            Label(stringResource(section?.title ?: R.string.settings_title), 22,
                Modifier.weight(1f), weight = FontWeight.Bold, lines = 2)
        }
        Divider()
        val panel = section
        if (panel == Section.PROFILE) {
            model.profileCheck?.let { ConnectionNotice(it, model::dismissProfileCheck) }
        }
        if (panel == null) {
            Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(vertical = 8.dp)) {
                for (item in Section.entries) {
                    if (item == Section.UPDATES && !model.updates.supported) continue
                    if (item == Section.RULES && BuildConfig.DEMO) continue
                    Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { section = item }
                        .heightIn(min = 62.dp).padding(horizontal = 21.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(18.dp)) {
                        Icon(item.icon, Ink.primary, 23)
                        Label(stringResource(item.title), 17, Modifier.weight(1f), weight = FontWeight.Medium, lines = 2)
                        if (item == Section.UPDATES) model.updates.release?.let {
                            Label(it.version, 14, color = Ink.link, weight = FontWeight.SemiBold)
                        }
                        Icon(Glyph.Forward, Ink.muted, 18)
                    }
                }
                if (!BuildConfig.DEMO) TransferEntry { model.macTransferAction = it }
            }
        } else {
            Column(Modifier.fillMaxWidth().weight(1f).verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 18.dp), verticalArrangement = Arrangement.spacedBy(16.dp)) {
                when (panel) {
                    Section.GENERAL -> GeneralPanel(model)
                    Section.UPDATES -> UpdatePanel(model.updates)
                    Section.RULES -> Unit // Full screen above, with its own editor and navigation.
                    Section.PROFILE -> ProfilePanel(model, { adding = true }, { editingId = it.id }, signOut,
                        { ordering = true })
                    Section.PRIVACY -> PrivacyPanel()
                    Section.DIAGNOSTICS -> DiagnosticsPanel(model) { sync = true }
                }
            }
        }
    }
}

@Composable
internal fun Card(content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth().background(Ink.top, RoundedCornerShape(16.dp)).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp), content = content)
}

@Composable
private fun Title(label: Int) = Label(stringResource(label), 17, weight = FontWeight.SemiBold, lines = 3)

@Composable
internal fun Hint(label: Int) = Label(stringResource(label), 14, color = Ink.muted, lines = Int.MAX_VALUE)

@Composable
internal fun Choices(
    labels: List<String>, selected: Int, enabled: Boolean = true, choose: (Int) -> Unit,
) {
    Row(Modifier.fillMaxWidth().selectableGroup(), horizontalArrangement = Arrangement.spacedBy(5.dp)) {
        labels.forEachIndexed { index, label ->
            val active = selected == index
            Box(
                Modifier.weight(1f).clip(RoundedCornerShape(12.dp)).background(if (active) Ink.blue else Ink.wash)
                    .selectable(active, enabled, Role.RadioButton) { if (!active) choose(index) }
                    .heightIn(min = 48.dp).padding(horizontal = 5.dp, vertical = 7.dp),
                contentAlignment = Alignment.Center,
            ) {
                Label(label, 15, color = if (active) Color.White else Ink.primary, lines = 2, weight = FontWeight.Medium)
            }
        }
    }
}

@Composable
internal fun LanguageSwitch() {
    val settings = LocalSettings.current
    val next = if (settings.language == AppLanguage.ENGLISH) AppLanguage.RUSSIAN else AppLanguage.ENGLISH
    Box(Modifier.clip(RoundedCornerShape(12.dp)).clickable(role = Role.Button) { settings.chooseLanguage(next) }
        .heightIn(min = 48.dp).padding(horizontal = 8.dp), contentAlignment = Alignment.Center) {
        Label(stringResource(next.title), 15, color = Ink.link, weight = FontWeight.SemiBold)
    }
}

@Composable
private fun GeneralPanel(model: InboxModel) {
    val settings = LocalSettings.current
    val context = LocalContext.current.applicationContext
    var scheduleFailed by remember { mutableStateOf(false) }
    Title(R.string.appearance_language)
    Choices(AppLanguage.entries.map { stringResource(it.title) }, settings.language.ordinal) {
        settings.chooseLanguage(AppLanguage.entries[it])
    }
    Title(R.string.appearance_theme)
    Choices(AppTheme.entries.map { stringResource(it.title) }, settings.theme.ordinal) {
        settings.chooseTheme(AppTheme.entries[it])
    }
    Title(R.string.settings_accent)
    Row(Modifier.fillMaxWidth().selectableGroup(), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        for (accent in Accent.entries) {
            val selected = settings.accent == accent
            Column(Modifier.weight(1f).clip(RoundedCornerShape(12.dp))
                .background(if (selected) Ink.top else Ink.paper)
                .selectable(selected, role = Role.RadioButton) { settings.chooseAccent(accent) }
                .padding(vertical = 10.dp), horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Box(Modifier.size(24.dp).background(accent.solid, CircleShape), contentAlignment = Alignment.Center) {
                    if (selected) Box(Modifier.size(10.dp).background(Color.White, CircleShape))
                }
                Label(stringResource(accent.title), 14, color = if (selected) Ink.link else Ink.primary, lines = 2)
            }
        }
    }
    Hint(R.string.ops_hint)
    Title(R.string.settings_text_size)
    Choices(scales.map { "$it%" }, scales.indexOf(settings.scalePercent)) { settings.chooseScale(scales[it]) }
    Divider()
    ProfileCheck(R.string.threads_enabled, model.grouped, !model.editing, model::setGrouping)
    Hint(R.string.threads_hint)
    Divider()
    Title(R.string.mail_page_size)
    Choices(pageSizes.map { it.toString() }, pageSizes.indexOf(settings.pageSize)) {
        settings.choosePageSize(pageSizes[it])
        model.reload(mailChanged = false)
    }
    SenderPageSettings()
    Divider()
    ProfileLimitSettings()
    CleanupSettings()
    Title(R.string.settings_period)
    Choices(intervals.map { stringResource(R.string.settings_minutes, it) }, intervals.indexOf(settings.interval),
        enabled = !model.syncing) { i ->
        val previous = settings.interval
        settings.setCheckInterval(intervals[i])
        try {
            if (model.mode == SyncMode.ENABLED) BackgroundSync.updateInterval(context)
            scheduleFailed = false
        } catch (_: Exception) {
            settings.setCheckInterval(previous)
            scheduleFailed = true
        }
    }
    if (scheduleFailed) Label(stringResource(R.string.sync_start_failed), 14, color = Ink.error, lines = Int.MAX_VALUE)
    Hint(if (model.syncing) R.string.settings_busy else R.string.settings_period_note)
    model.account?.let { profile ->
        key(profile.id) { Card { MailNotificationSettings(profile) } }
    }
    Card {
        Title(R.string.settings_background)
        if (model.waitingForSync) Hint(R.string.sync_waiting)
        Hint(when (model.mode) {
            SyncMode.ENABLED -> R.string.sync_automatic
            SyncMode.PAUSED -> R.string.sync_paused
            SyncMode.MANUAL -> R.string.settings_manual
        })
        if (model.mode == SyncMode.ENABLED) {
            PrimaryButton(stringResource(R.string.sync_pause), model::pause)
        } else if (!model.syncing) {
            PrimaryButton(stringResource(R.string.sync_resume), model::startFull)
        }
        model.problem?.let { Label(stringResource(it), 14, color = Ink.problem(it), lines = Int.MAX_VALUE) }
    }
}

@Composable
private fun SenderPageSettings() {
    val settings = LocalSettings.current
    var editing by rememberSaveable { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { editing = true }.heightIn(min = 48.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Label(stringResource(R.string.sender_page_size), 17, Modifier.weight(1f), weight = FontWeight.SemiBold, lines = 3)
        Label(settings.senderPageSize.toString(), 17, color = Ink.link, weight = FontWeight.SemiBold)
        Icon(Glyph.Forward, Ink.muted, 18)
    }
    if (editing) WriteDialog(R.string.sender_page_size, { editing = false }) {
        val field = rememberTextFieldState(settings.senderPageSize.toString())
        AccountField(R.string.sender_page_count, "", field, KeyboardType.Number, true)
        val value = field.text.toString().trim().toIntOrNull()?.takeIf { it in 1..200 }
        PrimaryButton(stringResource(R.string.folders_apply), value != null) {
            settings.chooseSenderPageSize(checkNotNull(value))
            editing = false
        }
    }
}

@Composable
private fun ProfileLimitSettings() {
    val settings = LocalSettings.current
    val limit = settings.profileLimit
    var editing by rememberSaveable { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { editing = true }.heightIn(min = 48.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Label(stringResource(R.string.settings_parallel), 17, Modifier.weight(1f), weight = FontWeight.SemiBold, lines = 3)
        Label(if (limit == SyncQueue.ALL) stringResource(R.string.settings_parallel_all) else limit.toString(),
            17, color = Ink.link, weight = FontWeight.SemiBold)
        Icon(Glyph.Forward, Ink.muted, 18)
    }
    if (!editing) return
    WriteDialog(R.string.settings_parallel, { editing = false }) {
        var all by rememberSaveable { mutableStateOf(limit == SyncQueue.ALL) }
        val field = rememberTextFieldState((if (all) SyncQueue.DEFAULT_LIMIT else limit).toString())
        ProfileCheck(R.string.settings_parallel_unlimited, all, true) { all = it }
        if (!all) AccountField(R.string.settings_parallel_count, "", field, KeyboardType.Number, true)
        Hint(R.string.settings_parallel_hint)
        val value = if (all) SyncQueue.ALL else SyncQueue.parseLimit(field.text.toString())
        if (value == null) {
            Label(stringResource(R.string.settings_parallel_invalid), 14, color = Ink.error, lines = 3)
        } else {
            PrimaryButton(stringResource(R.string.settings_parallel_apply)) {
                settings.chooseProfileLimit(value)
                editing = false
            }
        }
    }
}

@Composable
private fun ConnectionNotice(notice: ProfileCheckNotice, dismiss: () -> Unit) {
    val pending = notice.message == R.string.mac_checking
    val success = notice.message == R.string.profiles_verified
    val color = if (pending || success) Ink.link else Ink.problem(notice.message)
    Row(Modifier.fillMaxWidth().background(Ink.top).padding(start = 18.dp, end = 6.dp, top = 8.dp, bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Icon(when {
            success -> Glyph.Check
            pending -> Glyph.Refresh
            else -> Glyph.Diagnostics
        }, color)
        Column(Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite }) {
            Label(notice.address, 14, color = Ink.primary, lines = 2)
            Label(stringResource(notice.message), 15, color = color, weight = FontWeight.SemiBold, lines = Int.MAX_VALUE)
        }
        if (!pending) Action(Glyph.Clear, R.string.close, Ink.muted, onClick = dismiss)
    }
}

@Composable
private fun ProfilePanel(
    model: InboxModel, add: () -> Unit, edit: (Account) -> Unit, signOut: (Account) -> Unit,
    order: () -> Unit,
) {
    val context = LocalContext.current
    val transfers by BackgroundSync.transfers.collectAsState()
    Title(R.string.profiles_heading)
    PrimaryButton(stringResource(R.string.profiles_add), !model.settingsBusy, add)
    if (model.profiles.size > 1) {
        Row(Modifier.fillMaxWidth().clickable(enabled = !model.settingsBusy, role = Role.Button, onClick = order)
            .heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically) {
            Label(stringResource(R.string.profile_order), 16, Modifier.weight(1f), Ink.link, lines = 2)
            Icon(Glyph.Forward, Ink.muted, 18)
        }
    }
    if (model.checkingFolders) {
        Hint(R.string.connecting)
        PrimaryButton(stringResource(R.string.cancel), model::cancelFolderCheck)
    } else if (model.editing) Hint(R.string.profiles_opening)
    model.problem?.let { Label(stringResource(it), 14, color = Ink.problem(it), lines = Int.MAX_VALUE) }
    for (profile in model.profiles) key(profile.id) {
        val transfer = transfers[profile.id]?.takeIf { it.running }
        val available = transfer == null && !model.settingsBusy && model.checkingProfile != profile.id
        val actionColor = if (available) Ink.link else Ink.muted
        val canCheck = available && model.checkingProfile == null
        Card {
            Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                ProviderIcon(profile.provider)
                Column(Modifier.weight(1f)) {
                    Label(profile.title, 17, weight = FontWeight.Bold, lines = 3)
                    if (profile.address != profile.title) Label(profile.address, 14, color = Ink.muted, lines = 3)
                }
            }
            OutgoingProfile(profile) { smtp ->
                val imap = stringResource(R.string.imap_address, profile.host, profile.port)
                Label(stringResource(R.string.settings_imap, imap), 14, color = Ink.muted, lines = Int.MAX_VALUE)
                if (smtp.ready) {
                    Label(stringResource(R.string.profiles_smtp, smtp.host, smtp.port, smtp.security), 14,
                        color = Ink.muted, lines = Int.MAX_VALUE)
                    if (smtp.address != profile.address) Label(smtp.address, 14, lines = Int.MAX_VALUE)
                } else Hint(R.string.settings_no_smtp)
            }
            if (transfer != null) {
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    Label(stringResource(if (transfer.stopping) R.string.sync_stopping else R.string.syncing),
                        14, Modifier.weight(1f), color = Ink.link, lines = 2)
                    if (!transfer.stopping) {
                        val manual = BackgroundSync.mode(context, profile.id) == SyncMode.MANUAL
                        Label(stringResource(if (manual) R.string.cancel else R.string.sync_pause), 14,
                            Modifier.clickable(role = Role.Button) { model.cancelProfileSync(profile.id) }
                                .padding(vertical = 14.dp), color = Ink.link, weight = FontWeight.SemiBold)
                    }
                }
            }
            Divider()
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Label(stringResource(R.string.profiles_folders), 14,
                    Modifier.weight(1f).clickable(enabled = available, role = Role.Button) {
                        model.checkFolders(profile)
                    }.padding(vertical = 14.dp), color = actionColor, lines = 2)
                Label(stringResource(R.string.profiles_check), 14,
                    Modifier.clickable(enabled = canCheck, role = Role.Button) { model.checkProfile(profile) }
                        .padding(horizontal = 6.dp, vertical = 14.dp), color = if (canCheck) Ink.link else Ink.muted)
                Action(Glyph.Pencil, R.string.profiles_edit, Ink.link, enabled = available) {
                    edit(profile)
                }
                Action(Glyph.Trash, R.string.profiles_remove, Ink.error, enabled = available) {
                    signOut(profile)
                }
            }
            SignOutButton(R.string.disconnect, available) { signOut(profile) }
        }
    }
}

@Composable
internal fun PrivacyDetails() {
    val settings = LocalSettings.current
    Title(R.string.settings_default_reading)
    Choices(listOf(stringResource(R.string.body_html), stringResource(R.string.body_text)),
        if (settings.preferText) 1 else 0) { settings.preferPlainText(it == 1) }
    Hint(R.string.settings_html_note)
    Card {
        Title(R.string.settings_status)
        Hint(R.string.flags_info)
    }
    Card {
        Title(R.string.settings_storage)
        Hint(R.string.settings_device_note)
    }
}

private data class MailUsage(val messages: Long?, val bytes: Long?)

@Composable
private fun CheckStatus(id: String, model: InboxModel, check: InboxCheck?) {
    val context = LocalContext.current
    val locale = LocalSettings.current.language.locale
    val transfers by BackgroundSync.transfers.collectAsState()
    val queue by BackgroundSync.queue.collectAsState()
    val current = transfers[id]?.takeIf { it.running }
    val active = model.account?.id == id
    val running = current != null || (active && model.syncing)
    val mode = if (active) model.mode else BackgroundSync.mode(context, id)
    val history = remember(id, check, running) { BackgroundSync.history(context, id) }
    val format = remember(locale) { DateFormat.getDateTimeInstance(DateFormat.SHORT, DateFormat.SHORT, locale) }
    val status = when {
        current?.stopping == true -> R.string.sync_stopping
        mode == SyncMode.PAUSED -> R.string.sync_paused
        current?.large == true -> R.string.sync_downloading_large
        running -> R.string.check_running
        queue.waiting(id) -> R.string.sync_waiting
        else -> null
    }
    if (status != null) Label(stringResource(status), 14, color = Ink.link, lines = 2)
    if (history.failure != null && !running) {
        val reason = when (history.failure) {
            CheckFailure.AUTH -> R.string.check_auth
            CheckFailure.NETWORK -> R.string.check_network
            CheckFailure.OTHER -> R.string.check_failed
        }
        Label(stringResource(reason, format.format(Date(history.failedAt))), 14, color = Ink.error, lines = 3)
    }
    if (history.succeededAt > 0) {
        Label(stringResource(R.string.check_success, format.format(Date(history.succeededAt))),
            14, color = Ink.muted, lines = 3)
        if (history.elapsedMs != null && history.received != null) {
            Label(stringResource(R.string.check_numbers, elapsed(history.elapsedMs), number(history.received)),
                14, color = Ink.muted, lines = 3)
        }
        history.lastFull?.let { full ->
            if (full.at != history.succeededAt) {
                Label(stringResource(R.string.gmail_last_full, format.format(Date(full.at)), elapsed(full.duration)),
                    14, color = Ink.muted, lines = 3)
            }
            Label(stringResource(gmailCheckLabel(full.reason)), 14, color = Ink.muted, lines = Int.MAX_VALUE)
        }
    } else if (!running) {
        Label(stringResource(R.string.check_none), 14, color = Ink.muted, lines = 2)
    }
}

@Composable
private fun MailUsageCard(model: InboxModel) {
    val profiles = model.profiles
    val context = LocalContext.current
    val files = context.filesDir.absolutePath
    val locale = LocalSettings.current.language.locale
    val checks by BackgroundSync.checks.collectAsState()
    var refresh by remember { mutableIntStateOf(0) }
    // Keep displaying the previous totals while a single mailbox is recounted.
    // Never walk every profile's attachments on each progress tick.
    val data = profiles.mapNotNull { profile ->
        val id = profile.id
        val manual = id == model.account?.id && model.mode == SyncMode.MANUAL && model.syncing
        key(id, refresh) {
            val row by produceState<MailUsage?>(null, checks[id], manual) {
                value = withContext(Dispatchers.IO) {
                    try {
                        val result = JSONObject(String(Bridge.mailUsage(files, id), Charsets.UTF_8))
                        MailUsage(result.getLong("messages"), result.getLong("bytes").takeIf { it >= 0 })
                    } catch (_: Exception) {
                        MailUsage(null, null)
                    }
                }
            }
            row
        }
    }
    val ready = data.size == profiles.size
    Card {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Label(stringResource(R.string.mail_usage_title), 17, Modifier.weight(1f),
                weight = FontWeight.SemiBold, lines = 3)
            if (ready) Action(Glyph.Refresh, R.string.mail_usage_refresh, Ink.link) { refresh++ }
        }
        if (!ready) {
            Hint(R.string.mail_usage_loading)
        } else {
            val unknown = stringResource(R.string.mail_usage_unknown)
            fun total(field: (MailUsage) -> Long?): Long? =
                data.mapNotNull(field).takeIf { it.size == data.size }?.sum()
            @Composable fun usage(row: MailUsage, bold: Boolean) {
                val count = row.messages?.let { String.format(locale, "%,d", it) } ?: unknown
                val size = row.bytes?.let { Formatter.formatFileSize(context, it) } ?: unknown
                Label(stringResource(R.string.mail_usage_values, count, size), if (bold) 17 else 14,
                    weight = if (bold) FontWeight.SemiBold else FontWeight.Normal, lines = 3)
            }
            usage(MailUsage(total { it.messages }, total { it.bytes }), true)
            for ((profile, row) in profiles.zip(data)) {
                Divider()
                Label(profile.title, 15, color = Ink.muted, lines = 3)
                usage(row, false)
                CheckStatus(profile.id, model, checks[profile.id])
            }
            Hint(R.string.mail_usage_note)
        }
    }
}

@Composable
private fun DiagnosticsPanel(model: InboxModel, details: () -> Unit) {
    val snapshot = model.snapshot
    Card {
        Label("KotLetter " + BuildConfig.VERSION_NAME, 18, weight = FontWeight.Bold)
        Label("Android " + Build.VERSION.RELEASE + " · API " + Build.VERSION.SDK_INT, 14, color = Ink.muted)
    }
    if (model.profiles.isNotEmpty()) key(model.profiles) { MailUsageCard(model) }
    Title(R.string.sync_details)
    if (snapshot != null) {
        Label(stringResource(R.string.sync_selected, snapshot.folders.count { it.remote.isNotEmpty() }), 15)
        Label(stringResource(R.string.sync_loaded, number(snapshot.loaded),
            if (snapshot.server < 0) "?" else number(snapshot.server)), 17, weight = FontWeight.SemiBold, lines = 2)
        Label(stringResource(R.string.pending_marks, snapshot.pendingFlags), 15, lines = 2)
        Label(stringResource(R.string.ops_pending, snapshot.pendingMoves), 15, lines = 2)
        Label(stringResource(R.string.sync_omitted, number(snapshot.skipped)), 15)
        if (snapshot.headers >= 0) Label(stringResource(R.string.sync_headers, number(snapshot.headers)), 15)
    } else Hint(R.string.sync_unknown)
    model.problem?.let { Label(stringResource(it), 14, color = Ink.problem(it), lines = Int.MAX_VALUE) }
    PrimaryButton(stringResource(R.string.settings_sync_details), details)
    if (model.canRefresh) {
        PrimaryButton(stringResource(R.string.sync_now), model::refreshManually)
    } else if (model.waitingForSync) {
        Hint(R.string.sync_waiting)
    }
}
