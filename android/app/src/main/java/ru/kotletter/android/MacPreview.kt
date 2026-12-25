package ru.kotletter.android

import android.Manifest
import android.os.Build
import android.os.SystemClock
import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.LifecycleOwner
import bridge.Pairing
import kotlinx.coroutines.*
import org.json.JSONObject

private class ImportRow(val source: MacProfile, val old: ImportMatch?) {
    var selected by mutableStateOf(old == null && source.supported)
    var folders by mutableStateOf(source.folders != null)
    var rules by mutableStateOf(source.rules != null || source.blocked != null)
    var checked by mutableStateOf<VerifiedImport?>(null)
    var problem by mutableIntStateOf(0)
    var details by mutableStateOf(false)
    val login = TextFieldState(source.account.login)
    val smtpLogin = TextFieldState(source.smtpLogin)
    val password = TextFieldState()
    val smtpPassword = TextFieldState()
    var shared by mutableStateOf(source.shared)
    var notify by mutableStateOf(source.notifyOnLogin)
    val conflict = old != null && (old.account.address != source.account.address ||
        !old.outgoing.host.equals(source.outgoing.host, true) || old.outgoing.port != source.outgoing.port ||
        old.outgoing.security != source.outgoing.security || old.smtpLogin != source.smtpLogin)
    fun reset() {
        checked = null
        problem = 0
        password.clearText()
        smtpPassword.clearText()
    }
    fun filled(): MacProfile {
        if (source.account.login.isNotBlank() && source.smtpLogin.isNotBlank()) return source
        val copy = JSONObject(source.raw.toString())
        copy.getJSONObject("imap").put("login", login.text.toString().trim())
        copy.getJSONObject("smtp").put("login", smtpLogin.text.toString().trim())
        return MacProfile(copy)
    }
}

@Composable
private fun GeneralPreview(values: MacSettings, enabled: Boolean, selected: Boolean, select: (Boolean) -> Unit) {
    Card {
        ProfileCheck(R.string.mac_general, selected, enabled, select)
        val items = mutableListOf<String>()
        values.language?.let { items.add(if (it == "ru") "Русский" else "English") }
        values.theme?.let { items.add(stringResource(AppTheme.valueOf(it).title)) }
        values.accent?.let { items.add(stringResource(Accent.valueOf(it).title)) }
        values.grouped?.let { items.add(stringResource(if (it) R.string.mac_threads else R.string.mac_no_threads)) }
        values.scale?.let { items.add(if (it == values.percent) "$it%" else "$it% → ${values.percent}%") }
        values.seconds?.let {
            items.add(stringResource(R.string.mac_interval, it, requireNotNull(values.minutes)))
        }
        ImportNote(items.joinToString(" · "))
        values.images?.let {
            ImportNote(stringResource(when (it) {
                ImagePolicy.ALWAYS -> R.string.privacy_always
                ImagePolicy.NEVER -> R.string.privacy_never
                ImagePolicy.ASK -> R.string.privacy_ask
            }))
        }
        values.logos?.let {
            ImportNote(stringResource(if (it && values.images != ImagePolicy.NEVER) R.string.mac_logos else R.string.mac_no_logos))
        }
        if (values.images == ImagePolicy.ALWAYS || values.logos == true && values.images != ImagePolicy.NEVER) {
            ImportNote(stringResource(R.string.mac_privacy))
        }
    }
}

@Composable
private fun ProfilePreview(row: ImportRow, enabled: Boolean, checking: Boolean, verify: () -> Unit) {
    val src = row.source
    val acc = src.account
    val existing = row.old
    val smtp = src.outgoing
    val verified = row.checked
    Card {
        ImportCheck(acc.address, row.selected, enabled && src.supported && !row.conflict) {
            row.selected = it
            row.reset()
        }
        if (acc.name.isNotBlank()) ImportNote(acc.name)
        when {
            !src.supported -> ImportNote(stringResource(R.string.mac_unsupported))
            row.conflict -> ImportNote(stringResource(R.string.mac_changed), true)
            !row.selected -> ImportNote(stringResource(if (existing != null) R.string.mac_skip_existing else R.string.mac_skip))
            verified != null -> {
                Label(stringResource(R.string.mac_verified, verified.selected.size, verified.item.rules.rules.size),
                    15, color = Ink.link, lines = 3)
                if (enabled) ImportLink(R.string.mac_edit) { row.reset() }
            }
            else -> {
                ImportNote(stringResource(if (existing == null) R.string.mac_login else R.string.mac_existing))
                ImportNote("IMAP · ${acc.host}:${acc.port} · TLS\n${acc.login}\nSMTP · ${smtp.host}:${smtp.port} · ${smtp.security}\n${src.smtpLogin}")
                if (src.paused) ImportNote(stringResource(R.string.mac_paused))
                if (src.folders != null) ImportCheck(stringResource(R.string.mac_folders, src.folders.count { it.selected }),
                    row.folders, enabled) { row.folders = it; row.problem = 0 }
                if (src.rules != null || src.blocked != null) {
                    ImportCheck(stringResource(R.string.mac_rules, src.rules.orEmpty().size, src.blocked.orEmpty().size),
                        row.rules, enabled) { row.rules = it; row.problem = 0 }
                }
                if (existing != null) {
                    ImportNote(stringResource(R.string.mac_replace, existing.rules.rules.size, existing.rules.blocked.size))
                }
                if (src.simplified) ImportNote(stringResource(R.string.mac_simplified))
                ImportLink(if (row.details) R.string.mac_less else R.string.mac_more) { row.details = !row.details }
                if (row.details) {
                    src.folders?.filter { it.selected }?.forEach { ImportNote("${it.remote} → ${it.local}") }
                    src.rules?.forEach { rule ->
                        ImportNote((if (rule.enabled) "✓ " else "○ ") + "${rule.name} · ${rule.value} → ${rule.target}")
                    }
                    src.blocked?.forEach { ImportNote(it) }
                    if (smtp.signature.isNotEmpty()) ImportNote(smtp.signature)
                }
                if (existing == null) {
                    if (acc.login.isBlank()) AccountField(R.string.account_login, "", row.login, KeyboardType.Email, enabled)
                    if (src.smtpLogin.isBlank()) AccountField(R.string.profile_form_smtp_login, "", row.smtpLogin, KeyboardType.Email, enabled)
                    AccountField(R.string.account_password, "", row.password, KeyboardType.Password, enabled)
                    ProfileCheck(R.string.profile_form_shared, row.shared, enabled) {
                        row.shared = it
                        row.smtpPassword.clearText()
                    }
                    if (!row.shared) AccountField(R.string.profile_form_smtp_password, "", row.smtpPassword, KeyboardType.Password, enabled)
                }
                ImportNote(stringResource(R.string.profile_form_consent))
                if (row.problem != 0) ImportNote(stringResource(row.problem), true)
                if (enabled) PrimaryButton(stringResource(R.string.mac_check), verify)
                if (checking) ImportNote(stringResource(R.string.mac_checking))
            }
        }
    }
}

private fun importProblem(e: Exception) = when {
    e.message == "folder_conflict" -> R.string.mac_folder_conflict
    e.message == "rule_conflict" -> R.string.mac_rule_conflict
    e is IllegalArgumentException -> R.string.mac_fill
    else -> syncError(e) ?: R.string.mac_failed
}

@Composable
private fun PasswordChoices(
    pairing: Pairing, offers: List<ImportRow>, scope: CoroutineScope, back: () -> Unit, complete: (Boolean) -> Unit,
) {
    val context = LocalContext.current.applicationContext
    val selected = remember { mutableStateListOf<String>().apply { addAll(offers.map { it.source.ref }) } }
    var busy by remember { mutableStateOf(false) }
    var current by remember { mutableStateOf("") }
    fun request(accept: Boolean) {
        if (busy) return
        busy = true
        val targets = offers.filter { accept && it.source.ref in selected }
        scope.launch {
            try {
                val passwords = withContext(Dispatchers.IO) {
                    val packet = pairing.requestPasswords(targets.joinToString(",") { it.source.ref })
                    if (targets.isEmpty()) emptyList()
                    else decodePasswords(checkNotNull(packet), targets.map { it.source })
                }
                for ((index, row) in targets.withIndex()) {
                    ensureActive()
                    current = row.source.account.address
                    val value = passwords[index]
                    try {
                        // Always use the original immutable endpoints and logins.
                        // Only an explicit Apply commits the verified result.
                        row.checked = row.source.verify(context, null, value.imap, value.smtp, row.folders, row.rules)
                    } catch (e: CancellationException) { throw e }
                    catch (e: Exception) { row.problem = importProblem(e) }
                }
                complete(false)
            } catch (e: CancellationException) { throw e }
            catch (_: Exception) { complete(targets.isNotEmpty()) }
        }
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(R.string.transfer_passwords, back = back)
        Divider()
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp)) {
            when {
                busy -> {
                    ImportNote(stringResource(if (current.isEmpty()) R.string.transfer_wait_auth else R.string.mac_checking))
                    if (current.isNotEmpty()) ImportNote(current)
                    ImportLink(R.string.cancel, back)
                }
                else -> {
                    ImportNote(stringResource(if (offers.isEmpty()) R.string.transfer_existing else R.string.transfer_password_help))
                    offers.forEach { row ->
                        val src = row.source
                        val acc = src.account
                        val smtp = src.outgoing
                        Card {
                            ImportCheck(acc.address, src.ref in selected, true) {
                                if (it) selected.add(src.ref) else selected.remove(src.ref)
                            }
                            ImportNote("IMAP · ${acc.host}:${acc.port} · TLS\n${acc.login}\nSMTP · ${smtp.host}:${smtp.port} · ${smtp.security}\n${src.smtpLogin}")
                        }
                    }
                    if (selected.isNotEmpty()) PrimaryButton(stringResource(R.string.transfer_request)) { request(true) }
                    ImportLink(R.string.transfer_skip) { request(false) }
                }
            }
        }
    }
}

@Composable
private fun PreviewTimeout(expire: () -> Unit) {
    val lifecycle = (LocalActivity.current as? LifecycleOwner)?.lifecycle ?: return
    val scope = rememberCoroutineScope()
    val latest by rememberUpdatedState(expire)
    DisposableEffect(lifecycle) {
        var timer: Job? = null
        var until = Long.MAX_VALUE
        fun stop() {
            if (timer != null) return
            until = SystemClock.elapsedRealtime() + 120_000L
            timer = scope.launch { delay(120_000L); latest() }
        }
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_STOP -> stop()
                Lifecycle.Event.ON_START -> {
                    timer?.cancel()
                    timer = null
                    // Delay may be suspended during device sleep.
                    if (SystemClock.elapsedRealtime() >= until) latest()
                    until = Long.MAX_VALUE
                }
                else -> Unit
            }
        }
        lifecycle.addObserver(observer)
        if (!lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) stop()
        onDispose { timer?.cancel(); lifecycle.removeObserver(observer) }
    }
}

@Composable
internal fun MacPreview(
    transfer: MacTransfer, registry: List<ImportMatch>, pending: List<MacProfile>,
    pairing: Pairing?, finishExchange: () -> Unit,
    back: () -> Unit, expire: () -> Unit, complete: (List<VerifiedImport>, List<String>) -> Unit,
) {
    val context = LocalContext.current.applicationContext
    val focus = LocalFocusManager.current
    val scope = rememberCoroutineScope()
    val rows = remember(transfer) { transfer.profiles.map { src ->
        ImportRow(src, registry.firstOrNull { it.account.sameMailbox(src.account) })
    } }
    var saving by remember { mutableStateOf(false) }
    var expired by remember { mutableStateOf(false) }
    PreviewTimeout {
        if (!saving && !expired) {
            expired = true
            scope.cancel()
            rows.forEach { it.reset() }
            expire()
        }
    }
    var exchangeFailed by remember { mutableStateOf(false) }
    if (pairing != null) {
        BackHandler { back() }
        val offers = rows.filter { it.old == null && it.selected && it.source.ref in transfer.passwordRefs }
        PasswordChoices(pairing, offers, scope, back) { failed ->
            exchangeFailed = failed
            finishExchange()
        }
        return
    }
    var general by remember { mutableStateOf(transfer.settings != null) }
    val device = LocalSettings.current
    val local = ImportPrivacy(device.imagePolicy, device.downloadLogos)
    val proposed = transfer.settings?.let(local::incoming)
    var allowImages by remember(general, local, proposed) { mutableStateOf(false) }
    var allowLogos by remember(general, local, proposed, allowImages) { mutableStateOf(false) }
    val consent = ImportConsent(allowImages, allowLogos)
    val privacy = transfer.settings?.let { consent.resolve(local, it) }
    var notify by remember { mutableStateOf(transfer.settings?.notifications == true) }
    fun notifications(row: ImportRow): Boolean? =
        if (general && transfer.settings?.notifications != null) notify else row.notify
    var checking by remember { mutableStateOf<ImportRow?>(null) }
    BackHandler { if (!saving) back() }
    var problem by remember { mutableIntStateOf(0) }
    val enabled = checking == null && !saving
    val items = rows.filter { it.selected }.mapNotNull { it.checked }
    val transfers by BackgroundSync.transfers.collectAsState()
    val busyProfile = items.firstOrNull { transfers[it.id]?.running == true }
    val waiting = rows.filter { it.selected && it.old == null && it.checked == null }
    val replaced = rows.filter { row -> pending.any { it === row.source } || row.selected }
    val untouched = pending.filterNot { p -> replaced.any {
        p === it.source || it.source.account.sameMailbox(p.account) && it.source.account.address == p.account.address
    } }
    var resumeSave by remember { mutableStateOf<Boolean?>(null) }
    val request = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {
        resumeSave = it
    }
    fun save(permission: Boolean? = null) {
        if (!enabled || expired) return
        focus.clearFocus()
        val alerts = rows.filter { it.selected && it.checked != null }.associate {
            checkNotNull(it.checked).id to notifications(it)
        }
        if (permission == null && true in alerts.values &&
            Build.VERSION.SDK_INT >= 33 && !MailNotifications.allowed(context)) {
            request.launch(Manifest.permission.POST_NOTIFICATIONS)
            return
        }
        val left = untouched + waiting.map {
            it.source.deferred(it.folders, it.rules, it.shared, notifications(it))
        }
        problem = 0
        // Recheck on Main after the permission dialog. Reserve the entire
        // selection together, including edits that only change rules.
        if (!BackgroundSync.beginImport(items.mapTo(mutableSetOf()) { it.id })) {
            if (items.none { BackgroundSync.running(it.id) }) problem = R.string.mac_settings_busy
            return
        }
        saving = true
        // Enter the try block before yielding so cancellation cannot strand the lock.
        scope.launch(start = CoroutineStart.UNDISPATCHED) {
            try {
                withContext(NonCancellable + profileIO) {
                    AccountStore(context).importProfiles(items, transfer.settings.takeIf { general }, left, consent)
                }
                items.forEach { row ->
                    BackgroundSync.credentialsChanged(row.id)
                    val wanted = alerts[row.id] ?: return@forEach
                    runCatching {
                        if (!wanted) MailNotifications.forget(context, row.id)
                        else if (permission != false && !MailNotifications.enabled(context, row.id)) {
                            MailNotifications.subscribe(context, row.id)
                        }
                    }
                }
                complete(items, left.map { it.account.address })
            } catch (e: CancellationException) { throw e }
            catch (_: Exception) { problem = R.string.mac_failed }
            finally { saving = false; BackgroundSync.endConfiguration() }
        }
    }
    LaunchedEffect(resumeSave) {
        val permission = resumeSave ?: return@LaunchedEffect
        resumeSave = null
        save(permission)
    }
    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        FolderHeader(R.string.mac_preview, saving, back)
        Divider()
        Column(Modifier.fillMaxWidth().weight(1f).verticalScroll(rememberScrollState()).padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp)) {
            ImportNote(stringResource(R.string.mac_intro))
            if (exchangeFailed) ImportNote(stringResource(R.string.transfer_incomplete), true)
            if (transfer.settings != null) {
                GeneralPreview(transfer.settings, enabled, general) { general = it }
                if (general && proposed != null && privacy != null &&
                    (proposed.increasesImages(local) || proposed.requestsLogos(local))) {
                    Card {
                        ImportNote(stringResource(R.string.import_privacy_local))
                        if (proposed.increasesImages(local)) {
                            ProfileCheck(if (proposed.images == ImagePolicy.ALWAYS) R.string.import_privacy_always
                                else R.string.import_privacy_ask, allowImages, enabled) { allowImages = it }
                        }
                        if (proposed.requestsLogos(local) && privacy.images != ImagePolicy.NEVER) {
                            ProfileCheck(R.string.import_privacy_logos, allowLogos, enabled) { allowLogos = it }
                        }
                    }
                }
                if (general && transfer.settings.notifications != null && rows.isNotEmpty()) {
                    ProfileCheck(R.string.mac_notifications, notify, enabled) { notify = it }
                }
            }
            if (rows.any { it.selected && it.old == null }) CleanupNotice()
            for (row in rows) key(row) {
                ProfilePreview(row, enabled, checking === row) {
                    if (checking != null || saving) return@ProfilePreview
                    focus.clearFocus()
                    checking = row
                    row.problem = 0
                    scope.launch {
                        try {
                            val profile = row.filled()
                            require(profile.account.login.isNotBlank() && profile.smtpLogin.isNotBlank())
                            require(row.old != null || row.password.text.isNotEmpty() &&
                                (row.shared || row.smtpPassword.text.isNotEmpty()))
                            row.checked = profile.verify(context, row.old, row.password.text.toString(),
                                row.smtpPassword.text.toString().takeUnless { row.shared }, row.folders, row.rules)
                            row.password.clearText()
                            row.smtpPassword.clearText()
                        } catch (e: CancellationException) { throw e }
                        catch (e: Exception) {
                            row.problem = importProblem(e)
                        } finally { checking = null }
                    }
                }
                if (row.selected && row.notify != null) {
                    ProfileCheck(R.string.mac_profile_notifications, row.notify == true, enabled) { row.notify = it }
                }
            }
            if (waiting.isNotEmpty()) ImportNote(stringResource(R.string.mac_later, waiting.size))
            if (pending.any { p -> rows.any { it.source === p && !it.selected } }) ImportNote(stringResource(R.string.mac_remove))
            if (busyProfile != null) {
                ImportNote(stringResource(R.string.mac_profile_busy, busyProfile.item.account.address))
            } else if (problem != 0) ImportNote(stringResource(problem), problem != R.string.mac_settings_busy)
            val changed = waiting.any {
                it.notify != it.source.notifyOnLogin || it.shared != it.source.shared ||
                    it.folders != (it.source.folders != null) || it.rules != (it.source.rules != null || it.source.blocked != null)
            }
            if (enabled && (general || items.isNotEmpty() || changed || untouched + waiting.map { it.source } != pending) &&
                rows.none { it.selected && it.old != null && it.checked == null }) {
                PrimaryButton(stringResource(R.string.mac_apply), busyProfile == null) { save() }
            }
            if (saving) ImportNote(stringResource(R.string.mac_saving))
        }
    }
}
