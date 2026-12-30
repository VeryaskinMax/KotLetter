package ru.kotletter.android

// Root order in the menu. A nested folder named "Спам" is a regular folder.
internal enum class FolderKind(val path: String? = null) {
    Inbox("Входящие"), Personal, Sent("Отправленные"), Drafts("Черновики"), Spam("Спам"), Trash("Корзина");

    companion object {
        fun of(path: String) = entries.firstOrNull { it.path == path } ?: Personal
    }
}

internal data class FolderBranch(val path: String, val hasChildren: Boolean) {
    val name = path.substringAfterLast('/')
    val depth = path.count { it == '/' }
}

internal data class LocalFolder(val loaded: Int, val server: Int, val unread: Int, val sources: Int)

// Expansion belongs to a profile, even for identical local paths. Collapsing
// an account must not reset the user's choices for its child folders.
internal data class FolderExpansion(
    val expanded: Set<String>,
    val collapsed: Map<String, Set<String>> = emptyMap(),
) {
    fun toggleProfile(id: String) = copy(expanded = expanded.toggle(id))
    fun toggleFolder(id: String, path: String) =
        copy(collapsed = collapsed + (id to collapsed[id].orEmpty().toggle(path)))

    private fun Set<String>.toggle(value: String) = if (value in this) this - value else this + value
}

// Each target must be a local folder or have exactly one IMAP source.
// Synthetic parents and merged IMAP folders are not valid destinations.
internal fun Map<String, LocalFolder>.canMoveTo(source: String, target: String): Boolean =
    target != source && target != FolderKind.Drafts.path && get(target)?.let { it.sources <= 1 } == true

// Merged folders are valid sources. Only the real Trash root can be purged.
internal fun Map<String, LocalFolder>.canTrashContents(path: String): Boolean =
    path in this && path != FolderKind.Drafts.path && path != FolderKind.Trash.path

internal fun Map<String, LocalFolder>.moveTargets(source: String): List<FolderBranch> {
    val targets = keys.filterTo(linkedSetOf()) { canMoveTo(source, it) }
    return folderTree(targets, emptySet()).filter { it.path in targets }
}

internal fun folderTree(paths: Collection<String>, collapsed: Set<String>): List<FolderBranch> {
    // Only the local mapping defines nesting. Intermediate groups may not
    // correspond to a selected IMAP mailbox and must never be opened as one.
    val children = mutableMapOf<String, MutableSet<String>>()
    for (path in paths) {
        var child = path
        while (child.isNotEmpty()) {
            val parent = child.substringBeforeLast('/', "")
            if (!children.getOrPut(parent) { linkedSetOf() }.add(child)) break
            child = parent
        }
    }
    val pending = ArrayDeque(children[""].orEmpty().sortedBy { FolderKind.of(it) })
    return buildList {
        while (pending.isNotEmpty()) {
            val path = pending.removeFirst()
            val nested = children[path].orEmpty()
            add(FolderBranch(path, nested.isNotEmpty()))
            if (path !in collapsed) {
                for (child in nested.reversed()) pending.addFirst(child)
            }
        }
    }
}

internal fun String.insideFolder(root: String) = this == root || startsWith("$root/")

internal fun String.inFolder(parent: String) = if (parent.isEmpty()) this else "$parent/$this"

internal fun String.validFolderSegment() = isNotBlank() && this != "." && this != ".." &&
    none { it.isISOControl() || it == '/' }

// Only real folders are IMAP identities. Never include implicit display groups
// or other branches sharing a textual prefix in a deletion confirmation.
internal fun Map<String, LocalFolder>.branchPaths(root: String) =
    keys.filter { it.insideFolder(root) }.sorted()

internal fun Map<String, LocalFolder>.deletionTargets(root: String, mirror: Boolean) =
    keys.filter { !it.insideFolder(root) && (!mirror || getValue(it).sources == 1) &&
        FolderKind.of(it) in listOf(FolderKind.Inbox, FolderKind.Personal, FolderKind.Trash) }

internal fun Map<String, LocalFolder>.parentTargets(root: String, mirror: Boolean): List<String> {
    val previous = root.substringBeforeLast('/', "")
    val name = root.substringAfterLast('/')
    return (listOf("") + keys).filter { parent ->
        parent != previous && !parent.insideFolder(root) && name.inFolder(parent) !in keys &&
            (parent.isEmpty() || (FolderKind.of(parent) in listOf(FolderKind.Inbox, FolderKind.Personal) &&
                (!mirror || getValue(parent).sources == 1)))
    }
}
