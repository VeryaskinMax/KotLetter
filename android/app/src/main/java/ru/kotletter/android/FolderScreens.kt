package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
internal fun FolderHeader(title: Int, busy: Boolean = false, back: () -> Unit) {
    BackHandler { if (!busy) back() }
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 6.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (busy) Spacer(Modifier.size(48.dp)) else Action(Glyph.Back, R.string.back, onClick = back)
        Label(stringResource(title), 21, Modifier.weight(1f), weight = FontWeight.Bold, lines = 2)
    }
}

@Composable
private fun FolderFooter(
    problem: Int?, status: Int?, action: Int, cancel: (() -> Unit)? = null, submit: () -> Unit,
) {
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (status != null) {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Label(stringResource(status), 15, Modifier.weight(1f).padding(vertical = 12.dp), Ink.link, lines = 3)
                if (cancel != null) {
                    Label(stringResource(R.string.cancel), 15, Modifier.clickable(role = Role.Button, onClick = cancel)
                        .padding(horizontal = 10.dp, vertical = 14.dp), Ink.link, FontWeight.SemiBold)
                }
            }
        } else {
            problem?.let { Label(stringResource(it), 15, color = Ink.problem(it), lines = Int.MAX_VALUE) }
            // Allow two or more lines on narrow screens and at larger font sizes.
            Box(
                Modifier.fillMaxWidth().clip(RoundedCornerShape(16.dp)).background(Ink.blue)
                    .clickable(role = Role.Button, onClick = submit).padding(horizontal = 14.dp, vertical = 15.dp),
                contentAlignment = Alignment.Center,
            ) {
                Label(stringResource(action), 16, color = Color.White, weight = FontWeight.SemiBold, lines = Int.MAX_VALUE)
            }
        }
    }
}

// Keep expansion, scroll position and the last local counts while the user
// visits a folder. A changed profile list gets a fresh menu.
internal class FolderMenuState(active: String?) {
    val scroll = LazyListState()
    var expansion by mutableStateOf(FolderExpansion(setOfNotNull(active)))
    val folders = mutableStateMapOf<String, Map<String, LocalFolder>>()
}

@Composable
private fun ProfileHeading(profile: Account, current: Boolean, expanded: Boolean, toggle: () -> Unit) {
    val label = stringResource(
        if (expanded) R.string.folders_profile_collapse else R.string.folders_profile_expand, profile.address,
    )
    val color = if (current) Ink.link else Ink.primary
    Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp))
        .semantics { contentDescription = label }
        .clickable(role = Role.Button, onClick = toggle)
        .padding(horizontal = 12.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        ProviderIcon(profile.provider, 28)
        Column(Modifier.weight(1f)) {
            Label(profile.title, 16, color = color, weight = FontWeight.SemiBold, lines = 2)
            if (profile.title != profile.address) Label(profile.address, 13, color = Ink.muted, lines = 2)
        }
        Box(Modifier.rotate(if (expanded) 90f else 0f)) {
            Icon(Glyph.Forward, if (current) Ink.link else Ink.muted, 18)
        }
    }
    Divider()
}

@Composable
internal fun FolderPicker(model: InboxModel, menu: FolderMenuState, close: () -> Unit) {
    var rules by remember { mutableStateOf(false) }
    var ruleFolder by remember { mutableStateOf<FolderTask?>(null) }
    if (rules) {
        RulesScreen(model, ruleFolder?.profile?.id ?: model.account?.id, ruleFolder?.path.orEmpty()) {
            rules = false
            ruleFolder = null
        }
        return
    }
    val expansion = menu.expansion
    val current = model.account?.id
    val transfers by BackgroundSync.transfers.collectAsState()
    val failed = remember { mutableStateMapOf<String, Boolean>() }
    val retries = remember { mutableStateMapOf<String, Int>() }
    model.cleanup?.let { action ->
        CleanupDialog(model, action)
        LaunchedEffect(action.finished) {
            val id = action.profile.id
            if (action.finished && id != current) retries[id] = (retries[id] ?: 0) + 1
        }
    }
    // Expansion only reads local counters. It never selects the profile,
    // changes its stored identity, or starts an IMAP connection.
    for (profile in model.profiles) key(profile.id) {
        val id = profile.id
        if (id == current) {
            val active = model.localFolders
            SideEffect { menu.folders[id] = active }
        } else if (id in expansion.expanded) {
            val sync = transfers[id]?.takeIf { it.running }
            LaunchedEffect(sync != null, retries[id]) {
                val folders = model.foldersFor(profile)
                if (folders != null) menu.folders[id] = folders else menu.folders.remove(id)
                failed[id] = folders == null
            }
        }
    }
    model.folderTask?.let { task ->
        CompositionLocalProvider(LocalFolderNames provides task.profile.folderNames) {
            FolderCommandsDialog(model, task) {
                ruleFolder = task
                rules = true
            }
        }
        LaunchedEffect(task.finished) {
            if (task.finished) {
                val id = task.profile.id
                if (current != id) retries[id] = (retries[id] ?: 0) + 1
                if (task.error == null) {
                    val collapsed = menu.expansion.collapsed
                    val remaining = collapsed[id].orEmpty().filterNot { it in task.branch || it == task.path }
                    menu.expansion = menu.expansion.copy(collapsed = collapsed + (id to remaining.toSet()))
                    model.dismissFolderTask()
                }
            }
        }
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(R.string.folders, busy = model.editing, back = close)
        LazyColumn(
            Modifier.fillMaxWidth().weight(1f).selectableGroup(), state = menu.scroll,
            contentPadding = PaddingValues(horizontal = 12.dp, vertical = 4.dp),
        ) {
            for (profile in model.profiles) {
                val id = profile.id
                val active = id == current
                val expanded = id in expansion.expanded
                item(key = "profile:$id") {
                    ProfileHeading(profile, active, expanded) {
                        menu.expansion = menu.expansion.toggleProfile(id)
                    }
                }
                if (!expanded) continue
                val byPath = if (active) model.localFolders else menu.folders[id]
                if (byPath == null) {
                    item(key = "loading:$id") {
                        if (failed[id] == true) {
                            Label(stringResource(R.string.folders_unavailable), 14, Modifier.fillMaxWidth()
                                .clickable(role = Role.Button) {
                                    failed.remove(id)
                                    retries[id] = (retries[id] ?: 0) + 1
                                }.padding(16.dp), Ink.error, lines = Int.MAX_VALUE)
                        } else Label(stringResource(R.string.loading), 14, Modifier.padding(16.dp), Ink.muted)
                    }
                    continue
                }
                val collapsed = expansion.collapsed[id].orEmpty()
                val branches = folderTree(byPath.keys + DRAFTS, collapsed)
                items(branches, key = { "folder:$id:" + it.path }) { branch ->
                    val path = branch.path
                    FolderTreeRow(
                        branch, byPath[path], current = active && path == model.folder,
                        enabled = !model.navigationBusy, owner = profile.address.takeUnless { active },
                        collapsed = path in collapsed,
                        toggle = { menu.expansion = menu.expansion.toggleFolder(id, path) },
                        open = { model.browseFolder(profile, path, close) },
                        aliases = profile.folderNames, commands = { model.showFolderCommands(profile, path, byPath) },
                    )
                }
                if (!BuildConfig.DEMO) item(key = "create:$id") {
                    val running = transfers[id]?.running == true
                    val other by produceState(emptyList<String>(), id, running, byPath) {
                        value = model.unselectedFolders(profile)
                    }
                    if (other.isNotEmpty()) {
                        var show by remember { mutableStateOf(false) }
                        Label(stringResource(R.string.folders_more_remote, other.size), 15,
                            Modifier.fillMaxWidth().clickable(role = Role.Button) { show = !show }
                                .padding(14.dp), Ink.muted, lines = 2)
                        if (show) {
                            Label(other.joinToString("\n"), 14, Modifier.padding(horizontal = 14.dp),
                                Ink.muted, lines = Int.MAX_VALUE)
                            Label(stringResource(R.string.folders_mapping), 15, Modifier.fillMaxWidth()
                                .clickable(enabled = !model.navigationBusy && !running, role = Role.Button) {
                                    model.checkFolders(profile)
                                }.padding(14.dp), if (running) Ink.muted else Ink.link)
                        }
                    }
                    Label(stringResource(if (profile.mirrorFolders) R.string.profiles_new_folder
                        else R.string.profiles_folder_create), 15, Modifier.fillMaxWidth()
                        .clickable(enabled = !model.navigationBusy, role = Role.Button) {
                            model.showFolderCommands(profile, "", byPath)
                        }
                        .padding(14.dp), color = Ink.link, lines = 2)
                }
            }
        }
        if (!BuildConfig.DEMO) {
            Divider()
            Row(Modifier.fillMaxWidth().clickable(enabled = !model.editing, role = Role.Button) { rules = true }
                .padding(horizontal = 20.dp, vertical = 15.dp), verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                Icon(Glyph.Rules, Ink.link, 22)
                Label(stringResource(R.string.rules_title), 16, Modifier.weight(1f), Ink.link, FontWeight.Medium)
                Icon(Glyph.Forward, Ink.muted, 18)
            }
        }
        if (model.editing && model.folderTask == null) {
            Label(stringResource(R.string.profiles_opening), 14, Modifier.padding(14.dp), Ink.link)
        } else model.problem?.let {
            Label(stringResource(it), 14, Modifier.padding(14.dp), Ink.problem(it), lines = Int.MAX_VALUE)
        }
    }
}

@Composable
private fun FolderTreeRow(
    branch: FolderBranch, folder: LocalFolder?, current: Boolean, enabled: Boolean,
    collapsed: Boolean, owner: String?, toggle: () -> Unit, open: () -> Unit,
    aliases: Map<String, String>, commands: () -> Unit,
) {
    val color = if (current) Ink.link else Ink.primary
    val glyph = when (FolderKind.of(branch.path)) {
        FolderKind.Inbox -> Glyph.Envelope
        FolderKind.Personal -> Glyph.Folder
        FolderKind.Sent -> Glyph.Sent
        FolderKind.Drafts -> Glyph.Drafts
        FolderKind.Spam -> Glyph.Spam
        FolderKind.Trash -> Glyph.Trash
    }
    val toggleLabel = stringResource(
        if (collapsed) R.string.folders_expand else R.string.folders_collapse, displayFolder(branch.path, aliases),
    )
    val toggleAction = Modifier.semantics { contentDescription = toggleLabel }
        .clickable(enabled = enabled, role = Role.Button, onClick = toggle)
    val selectableFolder = folder != null || branch.path == DRAFTS
    val select = if (selectableFolder) {
        val label = if (owner == null) stringResource(R.string.folders_open, displayFolder(branch.path, aliases))
            else stringResource(R.string.folders_open_in, displayFolder(branch.path, aliases), owner)
        val modifier = Modifier.semantics { contentDescription = label }
        if (!BuildConfig.DEMO) {
            modifier.semantics { selected = current }.combinedClickable(
                enabled = enabled, role = Role.RadioButton, onClick = open,
                onLongClickLabel = stringResource(R.string.folder_commands), onLongClick = commands,
            )
        } else modifier.selectable(current, enabled = enabled, role = Role.RadioButton, onClick = open)
    } else Modifier
    Row(
        Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(if (current) Ink.top else Ink.paper)
            .then(if (!selectableFolder) toggleAction else Modifier),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier.weight(1f).then(select).heightIn(min = 48.dp)
                .padding(start = (24 + 22 * branch.depth.coerceAtMost(4)).dp, end = 12.dp, top = 9.dp, bottom = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Icon(glyph, color)
            Column(Modifier.weight(1f)) {
                Label(if (branch.depth == 0) displayFolder(branch.name, aliases) else branch.name, 16, color = color, lines = 2,
                    weight = if (current) FontWeight.Bold else FontWeight.Medium)
                if (folder != null) {
                    val saved = if (folder.server >= 0)
                        stringResource(R.string.sync_loaded, number(folder.loaded), number(folder.server))
                    else stringResource(R.string.folders_saved, number(folder.loaded))
                    Label(saved, 13, color = Ink.muted, lines = 2)
                }
            }
            if (folder != null && folder.unread > 0) {
                val unread = stringResource(R.string.folders_unread, number(folder.unread))
                Label(number(folder.unread), 14,
                    Modifier.background(Ink.blue, RoundedCornerShape(14.dp))
                        .semantics { contentDescription = unread }.padding(horizontal = 10.dp, vertical = 3.dp),
                    color = Color.White, weight = FontWeight.Bold)
            }
        }
        if (branch.hasChildren) {
            Box(
                Modifier.size(48.dp).then(if (selectableFolder) toggleAction else Modifier)
                    .rotate(if (collapsed) 0f else 90f),
                contentAlignment = Alignment.Center,
            ) {
                Icon(Glyph.Forward, if (current) Ink.link else Ink.muted, 18)
            }
        }
    }
}

@Composable
internal fun FolderMappingScreen(model: InboxModel) {
    val source = model.mapping ?: return
    // Keep edits separate from the confirmed selection until the user saves.
    var choices by remember(source) { mutableStateOf(source) }
    var editing by remember(source) { mutableStateOf<String?>(null) }
    val list = rememberLazyListState()
    val busy = model.checkingFolders
    val available = choices.filter { it.selectable }
    val selected = available.count { it.selected }
    fun replace(row: FolderMapping) {
        choices = choices.map { if (it.remote == row.remote) row else it }
    }
    val target = choices.firstOrNull { it.remote == editing }
    if (target != null) {
        FolderNameEditor(target, choices, back = { editing = null }) { name ->
            replace(target.copy(local = name))
            editing = null
        }
        return
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(R.string.folders_mapping, busy, model::cancelMapping)
        Row(Modifier.padding(horizontal = 20.dp), verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Icon(Glyph.Lock, Ink.link, 17)
            Label(stringResource(R.string.folders_verified), 15, color = Ink.link, weight = FontWeight.Medium, lines = 2)
        }
        Row(Modifier.fillMaxWidth().padding(horizontal = 20.dp), verticalAlignment = Alignment.CenterVertically) {
            Label(stringResource(R.string.folders_selected, selected, available.size),
                15, Modifier.weight(1f), weight = FontWeight.SemiBold, lines = 2)
            if (available.size > 1) {
                val all = selected == available.size
                Label(stringResource(if (all) R.string.folders_clear else R.string.folders_all), 15,
                    Modifier.clickable(enabled = !busy, role = Role.Button) {
                        choices = choices.map { it.copy(selected = it.selectable && (!all || it.remote == "INBOX")) }
                    }.padding(vertical = 14.dp), color = Ink.link, weight = FontWeight.Medium)
            }
        }
        LazyColumn(Modifier.fillMaxWidth().weight(1f), state = list) {
            item {
                Label(stringResource(R.string.folders_help), 14,
                    Modifier.padding(start = 20.dp, end = 20.dp, bottom = 10.dp), Ink.muted, lines = Int.MAX_VALUE)
            }
            items(choices, key = { it.remote }) { item ->
                MappingRow(item, busy, { replace(item.copy(selected = it)) }, { editing = item.remote })
            }
        }
        FolderFooter(model.problem, if (busy) R.string.folders_saving else null, R.string.folders_save) {
            model.saveFolders(choices)
        }
    }
}

@Composable
private fun MappingRow(item: FolderMapping, busy: Boolean, toggle: (Boolean) -> Unit, edit: () -> Unit) {
    val editable = item.selectable && item.remote != "INBOX"
    val include = stringResource(R.string.folders_include, item.remote)
    val target = stringResource(R.string.folders_target, item.remote)
    Row(Modifier.fillMaxWidth().padding(start = 6.dp, end = 18.dp), verticalAlignment = Alignment.CenterVertically) {
        Box(
            Modifier.size(52.dp).semantics { contentDescription = include }
                .toggleable(item.selected, enabled = editable && !busy, role = Role.Checkbox, onValueChange = toggle),
            contentAlignment = Alignment.Center,
        ) {
            val shape = RoundedCornerShape(6.dp)
            val color = if (!editable) Ink.muted else Ink.blue
            Box(Modifier.size(23.dp).background(if (item.selected) color else Ink.paper, shape)
                .border(1.dp, if (item.selected) color else Ink.muted, shape), contentAlignment = Alignment.Center) {
                if (item.selected) Label("✓", 15, color = Color.White, weight = FontWeight.Bold)
            }
        }
        Row(
            Modifier.weight(1f).semantics { contentDescription = target }
                .clickable(enabled = editable && !busy, role = Role.Button, onClick = edit)
                .padding(vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Label(item.remote, 13, color = Ink.muted, lines = 2)
                Label(if (item.selectable) displayFolder(item.local, emptyMap()) else stringResource(R.string.folders_not_selectable),
                    16, weight = FontWeight.Medium, lines = 2)
            }
            if (editable) Icon(Glyph.Forward, Ink.link, 18)
            else if (item.selected) Icon(Glyph.Lock, Ink.muted, 17)
        }
    }
}

@Composable
private fun FolderNameEditor(
    item: FolderMapping,
    choices: List<FolderMapping>,
    back: () -> Unit,
    apply: (String) -> Unit,
) {
    val english = LocalSettings.current.language == AppLanguage.ENGLISH
    val name = remember(item, english) { TextFieldState(item.local.folderForDisplay(english)) }
    val label = stringResource(R.string.folders_on_device)
    val path = item.local.split('/')
    val shortened = if (path.size > 2) path.first() + "/" + path.last() else null
    val value = name.text.toString().trim().folderForStorage(english, item.local)
    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        FolderHeader(R.string.folders_name, back = back)
        Column(Modifier.verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp)) {
            Column {
                Label(stringResource(R.string.folders_on_server), 14, color = Ink.muted)
                Label(item.remote, 17, weight = FontWeight.SemiBold, lines = Int.MAX_VALUE)
            }
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Label(label, 14, color = Ink.muted)
                BasicTextField(
                    state = name,
                    modifier = Modifier.fillMaxWidth().semantics { contentDescription = label }
                        .border(1.dp, Ink.link, RoundedCornerShape(14.dp)).padding(15.dp),
                    lineLimits = TextFieldLineLimits.SingleLine,
                    textStyle = TextStyle(fontSize = 16.sp, color = Ink.primary), cursorBrush = SolidColor(Ink.link),
                    keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, imeAction = ImeAction.Done),
                    onKeyboardAction = { if (value.isNotEmpty()) apply(value) },
                )
            }
            Label(stringResource(R.string.folders_name_help), 14, color = Ink.muted, lines = Int.MAX_VALUE)
            if (value.isNotEmpty()) PrimaryButton(stringResource(R.string.folders_apply)) { apply(value) }
            if (shortened != null && choices.none { it.local.equals(shortened, ignoreCase = true) }) {
                Column {
                    Label(stringResource(R.string.folders_shorter), 14, color = Ink.muted, lines = 2)
                    Label(displayFolder(shortened, emptyMap()), 16,
                        Modifier.fillMaxWidth().clickable(role = Role.Button) { apply(shortened) }.padding(vertical = 14.dp),
                        color = Ink.link, weight = FontWeight.SemiBold, lines = Int.MAX_VALUE)
                }
            }
        }
    }
}
