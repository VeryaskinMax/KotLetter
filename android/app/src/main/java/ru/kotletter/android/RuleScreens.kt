package ru.kotletter.android

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

private val ruleFields = listOf("sender", "domain", "subject")
private val operations = listOf("contains", "equals")
private fun fieldTitle(field: String) = when (field) {
    "subject" -> R.string.rules_subject
    "domain" -> R.string.rules_domain
    else -> R.string.rules_sender
}

@Composable
private fun RulePicker(title: Int, value: String, options: List<String>, select: (Int) -> Unit) {
    var choosing by remember { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(Ink.top)
        .clickable(role = Role.Button) { choosing = true }.padding(horizontal = 15.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Label(stringResource(title), 13, color = Ink.muted)
            Label(value, 16, color = Ink.link, weight = FontWeight.Medium, lines = 3)
        }
        Icon(Glyph.Forward, Ink.link, 18)
    }
    if (choosing) WriteDialog(title, { choosing = false }) {
        options.forEachIndexed { i, item ->
            Row(Modifier.fillMaxWidth().clickable(role = Role.Button) {
                choosing = false
                select(i)
            }.heightIn(min = 44.dp), verticalAlignment = Alignment.CenterVertically) {
                Label(item, 16, Modifier.weight(1f), if (item == value) Ink.link else Ink.primary, lines = 4)
                if (item == value) Icon(Glyph.Check, Ink.link)
            }
        }
    }
}

@Composable
private fun RuleLink(title: Int, click: () -> Unit) {
    Label(stringResource(title), 16, Modifier.clickable(role = Role.Button, onClick = click)
        .padding(vertical = 12.dp, horizontal = 4.dp), Ink.link, FontWeight.Medium, lines = 3)
}

@Composable
private fun RuleForm(profile: Account, original: MailRule, targets: List<String>, save: (MailRule) -> Unit) {
    val name = remember { TextFieldState(original.name) }
    val value = remember { TextFieldState(original.value) }
    var draft by remember { mutableStateOf(original) }
    val next = draft.copy(name = name.text.toString().trim(), value = value.text.toString().trim())
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp)) {
        Label(profile.address, 15, color = Ink.muted, lines = 2)
        AccountField(R.string.rules_name, "", name, KeyboardType.Text, true)
        Label(stringResource(R.string.rules_field), 14, weight = FontWeight.Medium)
        Choices(ruleFields.map { stringResource(fieldTitle(it)) }, ruleFields.indexOf(draft.field)) {
            draft = draft.copy(field = ruleFields[it])
        }
        Choices(listOf(stringResource(R.string.rules_contains), stringResource(R.string.rules_equals)),
            operations.indexOf(draft.op)) { draft = draft.copy(op = operations[it]) }
        val hint = when (draft.field) {
            "sender" -> "name@example.com"
            "domain" -> "example.com"
            else -> stringResource(R.string.rules_subject_hint)
        }
        AccountField(R.string.rules_value, hint, value,
            if (draft.field == "subject") KeyboardType.Text else KeyboardType.Email, true)
        RulePicker(R.string.rules_target, displayFolder(draft.target), targets.map { displayFolder(it) }) {
            draft = draft.copy(target = targets[it])
        }
        if (draft.target == TRASH) Label(stringResource(R.string.ops_trash_detail), 14,
            color = Ink.error, lines = Int.MAX_VALUE)
        if (draft.target !in targets) Label(stringResource(R.string.rules_bad_target), 14,
            color = Ink.error, lines = Int.MAX_VALUE)
        ProfileCheck(R.string.rules_enabled, draft.enabled, true) { draft = draft.copy(enabled = it) }
        if (next.valid() && next.target in targets) {
            PrimaryButton(stringResource(R.string.rules_save)) { save(next) }
        } else Label(stringResource(R.string.rules_required), 14, color = Ink.muted, lines = 3)
    }
}

@Composable
internal fun RulesScreen(
    model: InboxModel, initialProfile: String? = model.account?.id, initialFolder: String = "", close: () -> Unit,
) {
    val profiles = model.profiles
    var owner by remember { mutableStateOf(initialProfile) }
    val profile = profiles.firstOrNull { it.id == owner }
    if (profile == null) {
        LaunchedEffect(Unit) { close() }
        return
    }
    key(profile.id) {
        CompositionLocalProvider(LocalFolderNames provides profile.folderNames) {
            ProfileRules(model, profile, if (profile.id == initialProfile) initialFolder else "", close) { owner = it.id }
        }
    }
}

@Composable
private fun ProfileRules(model: InboxModel, profile: Account, initialFolder: String, close: () -> Unit, switch: (Account) -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var book by remember { mutableStateOf<MailRules?>(null) }
    var destinations by remember { mutableStateOf<List<String>>(emptyList()) }
    var problem by remember { mutableStateOf<Int?>(null) }
    var busy by remember { mutableStateOf(false) }
    var applying by remember { mutableStateOf(false) }
    var queued by remember { mutableStateOf<Long?>(null) }
    var report by remember { mutableStateOf<Transfer?>(null) }
    var confirming by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf<MailRule?>(null) }
    var addingSpam by remember { mutableStateOf(false) }
    var editing by remember { mutableStateOf<MailRule?>(null) }
    var query by remember { mutableStateOf(TextFieldState()) }
    var filter by remember { mutableStateOf(initialFolder) }
    val transfers by BackgroundSync.transfers.collectAsState()
    val transfer = transfers[profile.id]
    val syncing = transfers.values.any { it.running }
    LaunchedEffect(transfer, queued) {
        val current = transfer
        if (queued != null && current?.id == profile.id && !current.large) report = current
    }
    LaunchedEffect(profile.id) {
        try {
            val folders = checkNotNull(model.foldersFor(profile))
            destinations = folders.filter { (name, folder) -> name != DRAFTS && folder.sources <= 1 }
                .keys.sortedWith(compareBy({ FolderKind.of(it) }, { it }))
            book = model.rulesFor(profile.id)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) { problem = R.string.storage_failure }
    }
    val targets = destinations - SPAM
    val spamReady = SPAM in destinations
    fun save(next: MailRules, clearSearch: Boolean = false) {
        val current = book ?: return
        if (busy) return
        busy = true
        problem = null
        scope.launch {
            try {
                model.saveRules(profile.id, current, next)
                book = next
                queued = null
                val savedTarget = next.rules.firstOrNull { it.id == editing?.id }?.target
                editing = null
                addingSpam = false
                if (clearSearch) {
                    query = TextFieldState()
                    filter = if (initialFolder.isEmpty()) "" else savedTarget ?: initialFolder
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                problem = R.string.storage_failure
            } finally { busy = false }
        }
    }
    val draft = editing
    val title = when {
        draft == null -> R.string.rules_title
        book?.rules?.any { it.id == draft.id } == true -> R.string.rules_edit
        else -> R.string.rules_new
    }
    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        FolderHeader(title, busy && !(applying && syncing)) {
            if (editing == null) close() else { editing = null; problem = null }
        }
        Divider()
        problem?.let { Label(stringResource(it), 14, Modifier.padding(16.dp), Ink.problem(it), lines = Int.MAX_VALUE) }
        val saved = book
        if (saved == null || applying) {
            if (busy || problem == null) Label(stringResource(when {
                applying && syncing -> R.string.rules_wait
                applying -> R.string.rules_counting
                else -> R.string.loading
            }), 16, Modifier.padding(20.dp), Ink.muted, lines = 4)
            return@Column
        }
        if (draft != null) {
            RuleForm(profile, draft, targets) { save(saved.put(it), true) }
            return@Column
        }
        val search = query.text.toString().trim()
        val translated = saved.rules.map { rule ->
            val op = if (rule.op == "equals") R.string.rules_equals else R.string.rules_contains
            stringResource(fieldTitle(rule.field)) + " · " + stringResource(op) + " «" +
                rule.value + "» → " + displayFolder(rule.target)
        }
        val visible = saved.rules.indices.filter { i ->
            val rule = saved.rules[i]
            (filter.isEmpty() || rule.target == filter) &&
                (rule.name + " " + translated[i]).contains(search, ignoreCase = true)
        }
        val missing = saved.rules.any { it.enabled && it.target !in targets } ||
            (!spamReady && saved.blocked.isNotEmpty())
        val groups = (destinations + saved.rules.map { it.target } + SPAM + listOfNotNull(filter.takeIf(String::isNotBlank))).distinct()
        val filterLabels = listOf(stringResource(R.string.rules_all)) + groups.map { displayFolder(it) }
        LazyColumn(Modifier.fillMaxWidth().weight(1f), contentPadding = PaddingValues(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            item {
                val profiles = model.profiles
                RulePicker(R.string.rules_profile, profile.address, profiles.map { it.address }) { switch(profiles[it]) }
            }
            item {
                Label(stringResource(R.string.rules_note), 14, color = Ink.muted, lines = Int.MAX_VALUE)
            }
            if (filter.isNotEmpty()) item {
                Label(displayFolder(filter), 16, color = Ink.link, weight = FontWeight.SemiBold, lines = 3)
            }
            if (filter.isEmpty() || filter in targets) item {
                PrimaryButton(stringResource(R.string.rules_new)) {
                    editing = MailRule(target = filter.takeIf { it in targets } ?: INBOX)
                }
            }
            if (missing) item {
                Label(stringResource(R.string.rules_bad_target), 14, color = Ink.error, lines = Int.MAX_VALUE)
            }
            if (saved.active && !missing) item {
                RuleLink(R.string.rules_apply) { confirming = true }
            }
            queued?.let { total -> item {
                val state = report
                val label = when {
                    total == 0L -> stringResource(R.string.rules_no_moves)
                    BackgroundSync.mode(context, profile.id) != SyncMode.ENABLED ->
                        stringResource(R.string.rules_paused, total)
                    state?.running == true -> stringResource(R.string.rules_syncing, total)
                    state?.error != null -> stringResource(state.error)
                    state?.snapshot?.pendingMoves == 0 -> stringResource(R.string.rules_done, total)
                    else -> stringResource(R.string.rules_queued, total)
                }
                val progress = state?.progress?.moves
                if (state?.running == true && progress != null) MoveMeter(progress)
                else Label(label, 15, color = if (state?.error == null) Ink.link else Ink.error, lines = Int.MAX_VALUE)
            } }
            if (filter.isNotEmpty() || saved.rules.isNotEmpty() || saved.blocked.isNotEmpty()) {
                item { AccountField(R.string.rules_search, stringResource(R.string.rules_placeholder),
                    query, KeyboardType.Text, true) }
                item { RulePicker(R.string.rules_show, filterLabels[groups.indexOf(filter) + 1], filterLabels) {
                    filter = groups.getOrNull(it - 1).orEmpty()
                } }
                if (visible.isEmpty() && saved.blocked.none {
                        (filter.isEmpty() || filter == SPAM) && it.contains(search, true)
                    }) item { Label(stringResource(R.string.rules_no_matches), 15, color = Ink.muted) }
            }
            items(visible, key = { saved.rules[it].id }) { i ->
                val rule = saved.rules[i]
                Card {
                    Label("${i + 1}. ${rule.name}", 17, weight = FontWeight.SemiBold, lines = 3)
                    Label(translated[i], 15, color = if (rule.target in targets) Ink.primary else Ink.error,
                        lines = Int.MAX_VALUE)
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Label(stringResource(if (rule.enabled) R.string.rules_enabled else R.string.rules_disabled),
                            14, Modifier.weight(1f).clickable(role = Role.Button) {
                                save(saved.put(rule.copy(enabled = !rule.enabled)))
                            }.padding(vertical = 12.dp), if (rule.enabled) Ink.link else Ink.muted, lines = 2)
                        if (i > 0) Action(Glyph.Up, R.string.rules_up) { save(saved.shift(rule, -1)) }
                        if (i < saved.rules.lastIndex) Action(Glyph.Down, R.string.rules_down) { save(saved.shift(rule, 1)) }
                        Action(Glyph.Pencil, R.string.rules_edit) { editing = rule }
                        Action(Glyph.Trash, R.string.rules_delete, Ink.error) { deleting = rule }
                    }
                }
            }
            if (filter.isEmpty() || filter == SPAM) {
                item {
                    Divider()
                    Label(stringResource(R.string.rules_spam), 17, Modifier.padding(top = 16.dp),
                        weight = FontWeight.SemiBold, lines = 2)
                    Label(stringResource(if (spamReady) R.string.rules_spam_note else R.string.rules_no_spam),
                        14, Modifier.padding(top = 6.dp), Ink.muted, lines = Int.MAX_VALUE)
                    if (spamReady) RuleLink(R.string.rules_block) { addingSpam = true }
                }
                items(saved.blocked.filter { it.contains(search, true) }, key = { "blocked:$it" }) { address ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Label(address, 15, Modifier.weight(1f), lines = 4)
                        Action(Glyph.Clear, R.string.rules_unblock, Ink.error) {
                            save(saved.copy(blocked = saved.blocked - address))
                        }
                    }
                }
            }
        }
        if (addingSpam) WriteDialog(R.string.rules_block, { addingSpam = false }) {
            val input = remember { TextFieldState() }
            val address = input.text.toString().trim().lowercase()
            AccountField(R.string.rules_address, "name@example.com", input, KeyboardType.Email, true)
            if (address in saved.blocked) Label(stringResource(R.string.rules_duplicate), 14, color = Ink.error)
            else if (senderAddress(address)) PrimaryButton(stringResource(R.string.rules_add)) {
                save(saved.addSenders(listOf(address), SPAM), true)
            }
        }
        deleting?.let { rule ->
            WriteDialog(R.string.rules_delete, { deleting = null }) {
                Label(rule.name, 16, lines = 4)
                PrimaryButton(stringResource(R.string.rules_remove)) {
                    deleting = null
                    save(saved.copy(rules = saved.rules - rule))
                }
            }
        }
        if (confirming) WriteDialog(R.string.rules_confirm, { confirming = false }) {
            Label(profile.address, 16, weight = FontWeight.SemiBold, lines = 3)
            Label(stringResource(R.string.rules_existing), 15, lines = Int.MAX_VALUE)
            PrimaryButton(stringResource(R.string.rules_move)) {
                confirming = false
                applying = true
                busy = true
                queued = null
                report = null
                problem = null
                scope.launch {
                    try {
                        queued = model.applyRules(profile, saved)
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        problem = when (e.message) {
                            "flags_pending" -> R.string.ops_flags_pending
                            "move_pending" -> R.string.ops_wait
                            "move_target" -> R.string.rules_bad_target
                            "busy" -> R.string.out_busy
                            else -> R.string.ops_failed
                        }
                    } finally {
                        busy = false
                        applying = false
                    }
                }
            }
        }
    }
}
