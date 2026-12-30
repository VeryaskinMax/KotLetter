package ru.kotletter.android

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp

internal enum class FolderCommand(val key: String, val title: Int, val icon: Glyph) {
    MENU("", R.string.folder_commands, Glyph.More),
    RENAME("rename", R.string.folder_rename, Glyph.Pencil),
    CREATE("create", R.string.folder_add_child, Glyph.AddFolder),
    MOVE("move", R.string.folder_move, Glyph.Move),
    READ("seen", R.string.folder_mark_read, Glyph.Read),
    DELETE("delete", R.string.folder_delete, Glyph.Trash),
}

// Freeze the displayed branch before confirmation. The bridge verifies it
// again before changing storage, even if another client updated the server.
internal class FolderTask(val profile: Account, val path: String, val folders: Map<String, LocalFolder>) {
    val kind = FolderKind.of(path)
    val canClean = path == TRASH || folders.canTrashContents(path)
    val branch = folders.branchPaths(path)
    val sourceCount = branch.sumOf { folders.getValue(it).sources }
    val mirror get() = profile.mirrorFolders && (path.isEmpty() ||
        if (command == FolderCommand.DELETE) sourceCount > 0 else folders[path]?.sources != 0)
    var command by mutableStateOf(if (path.isEmpty()) FolderCommand.CREATE else FolderCommand.MENU)
    var running by mutableStateOf(false)
    var error by mutableStateOf<Int?>(null)
    var finished by mutableStateOf(false)
    val systemAlias get() = command == FolderCommand.RENAME && kind != FolderKind.Personal

    fun changes(value: String): Map<String, String> {
        if (systemAlias) return emptyMap()
        val dest = when (command) {
            FolderCommand.RENAME -> value.inFolder(path.substringBeforeLast('/', ""))
            FolderCommand.MOVE -> path.substringAfterLast('/').inFolder(value)
            FolderCommand.DELETE -> return branch.associateWith { value }
            else -> return emptyMap()
        }
        return branch.associateWith { dest + it.removePrefix(path) }
    }
}

@Composable
private fun CommandItem(icon: Glyph, title: Int, destructive: Boolean = false, click: () -> Unit) {
    val color = if (destructive) Ink.error else Ink.primary
    Row(Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = click)
        .heightIn(min = 50.dp).padding(vertical = 8.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Icon(icon, color, 21)
        Label(stringResource(title), 16, Modifier.weight(1f), color, lines = Int.MAX_VALUE)
    }
}

@Composable
private fun Commands(task: FolderTask, rules: () -> Unit, cleanup: () -> Unit) {
    fun command(item: FolderCommand) = { task.command = item }
    CommandItem(Glyph.Pencil, R.string.folder_rename, click = command(FolderCommand.RENAME))
    CommandItem(Glyph.Tune, R.string.folder_rules, click = rules)
    val personal = task.kind == FolderKind.Personal
    if (personal || task.kind == FolderKind.Inbox) {
        CommandItem(Glyph.AddFolder, R.string.folder_add_child, click = command(FolderCommand.CREATE))
        if (personal) CommandItem(Glyph.Move, R.string.folder_move, click = command(FolderCommand.MOVE))
        CommandItem(Glyph.Read, R.string.folder_mark_read, click = command(FolderCommand.READ))
    }
    if (task.canClean) {
        if (task.path == TRASH) Divider()
        CommandItem(Glyph.Trash, cleanupLabel(task.path), task.path == TRASH, cleanup)
    }
    if (personal) {
        Divider()
        CommandItem(Glyph.Trash, R.string.folder_delete, true, command(FolderCommand.DELETE))
    }
}

@Composable
private fun FolderForm(task: FolderTask, submit: (String) -> Unit) {
    val path = task.path
    val command = task.command
    val parent = path.substringBeforeLast('/', "")
    val alias = task.systemAlias
    val initial = if (command == FolderCommand.RENAME) displayFolder(path).substringAfterLast('/') else ""
    val text = remember(task, command) { TextFieldState(initial) }
    val value = text.text.toString().trim()
    when (command) {
        FolderCommand.RENAME, FolderCommand.CREATE -> {
            val location = if (command == FolderCommand.CREATE) path else parent
            val names = task.folders.keys.map { displayFolder(it) }
            val duplicate = names.any { it.equals(value.inFolder(displayFolder(location)), true) } ||
                (location.isEmpty() && FolderKind.of(value) != FolderKind.Personal && value != path)
            val hint = when {
                alias -> R.string.folder_alias_help
                !task.mirror -> R.string.folder_local_help
                command == FolderCommand.CREATE -> R.string.profiles_folder_info
                else -> R.string.folder_server_help
            }
            Hint(hint)
            AccountField(R.string.profiles_reset, "", text, KeyboardType.Text, true)
            when {
                value.isEmpty() || value == initial -> Unit
                !value.validFolderSegment() -> Hint(R.string.folder_invalid)
                duplicate -> Hint(R.string.folder_conflict)
                else -> PrimaryButton(stringResource(if (command == FolderCommand.CREATE)
                    R.string.profiles_folder_create else R.string.folder_rename)) { submit(value) }
            }
        }
        FolderCommand.READ -> {
            Hint(R.string.folder_read_help)
            PrimaryButton(stringResource(R.string.folder_mark_read)) { submit("") }
        }
        FolderCommand.DELETE, FolderCommand.MOVE -> {
            val delete = command == FolderCommand.DELETE
            val destinations = if (delete) task.folders.deletionTargets(path, task.mirror)
                else task.folders.parentTargets(path, task.mirror)
            if (delete) {
                val warning = if (task.mirror) stringResource(R.string.folder_delete_server, task.branch.size, task.sourceCount)
                    else stringResource(R.string.folder_delete_device, task.branch.size)
                Label(warning, 15, color = Ink.error, lines = Int.MAX_VALUE)
            } else Hint(if (task.mirror) R.string.folder_server_help else R.string.folder_local_help)
            var target by remember(task) { mutableStateOf<String?>(null) }
            val selected = target
            if (destinations.isEmpty()) Hint(R.string.folder_no_target)
            else if (selected == null) {
                Label(stringResource(if (delete) R.string.folder_destination else R.string.folder_parent), 15,
                    weight = FontWeight.Medium, lines = 3)
                for (dest in destinations) {
                    Label(if (dest.isEmpty()) stringResource(R.string.folder_top) else displayFolder(dest), 16,
                        Modifier.fillMaxWidth().clickable(role = Role.Button) { target = dest }
                            .padding(vertical = 14.dp), Ink.link, lines = Int.MAX_VALUE)
                }
            } else {
                Label(stringResource(if (delete) R.string.folder_destination else R.string.folder_parent), 15,
                    weight = FontWeight.Medium, lines = 3)
                Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { target = null }.heightIn(min = 48.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    Label(if (selected.isEmpty()) stringResource(R.string.folder_top) else displayFolder(selected),
                        16, Modifier.weight(1f), Ink.link, lines = Int.MAX_VALUE)
                    Icon(Glyph.Pencil, Ink.link, 18)
                }
                PrimaryButton(stringResource(if (delete) R.string.folder_delete_confirm else R.string.folder_move)) {
                    submit(selected)
                }
            }
        }
        FolderCommand.MENU -> Unit
    }
}

@Composable
internal fun FolderCommandsDialog(model: InboxModel, task: FolderTask, rules: () -> Unit) {
    val dismiss = { model.dismissFolderTask() }
    val title = when {
        task.command == FolderCommand.MENU -> displayFolder(task.path)
        task.path.isEmpty() -> stringResource(if (task.mirror) R.string.profiles_new_folder else R.string.profiles_folder_create)
        else -> stringResource(task.command.title)
    }
    MailDialog(onDismissRequest = dismiss) {
        Column(Modifier.fillMaxWidth().background(Ink.paper, RoundedCornerShape(22.dp))
            .verticalScroll(rememberScrollState()).padding(20.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Label(title, 19, weight = FontWeight.Bold, lines = Int.MAX_VALUE)
            Label(task.profile.address, 14, color = Ink.muted, lines = Int.MAX_VALUE)
            if (task.command != FolderCommand.MENU && task.path.isNotEmpty()) {
                Label(displayFolder(task.path), 16, color = Ink.link, lines = Int.MAX_VALUE)
            }
            Divider()
            val problem = task.error
            when {
                task.running -> Hint(R.string.folder_working)
                problem != null -> Label(stringResource(problem), 15, color = Ink.error, lines = Int.MAX_VALUE)
                task.command == FolderCommand.MENU -> Commands(task, {
                    dismiss()
                    rules()
                }, {
                    model.prepareCleanup(task)
                })
                else -> FolderForm(task) { model.performFolderTask(task, it) }
            }
            if (!task.running) Label(stringResource(if (problem == null) R.string.cancel else R.string.close),
                16, Modifier.align(Alignment.End).clickable(role = Role.Button, onClick = dismiss)
                    .padding(horizontal = 14.dp, vertical = 12.dp), Ink.link)
        }
    }
}
