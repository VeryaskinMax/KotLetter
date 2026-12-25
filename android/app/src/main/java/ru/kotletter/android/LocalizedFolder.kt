package ru.kotletter.android

import androidx.compose.runtime.Composable
import androidx.compose.runtime.compositionLocalOf

// Folder paths are stable keys shared with mailcore. Translate only the
// reserved root, never a server name or a user-created leaf of the same name.
private val roots = mapOf(
    FolderKind.Inbox.path!! to "Inbox",
    FolderKind.Sent.path!! to "Sent",
    FolderKind.Drafts.path!! to "Drafts",
    FolderKind.Spam.path!! to "Spam",
    FolderKind.Trash.path!! to "Trash",
)
private val storedRoots = roots.entries.associate { (key, value) -> value to key }

internal fun String.folderForDisplay(english: Boolean): String {
    if (!english) return this
    val root = substringBefore('/')
    return (roots[root] ?: return this) + drop(root.length)
}

internal fun String.folderForStorage(english: Boolean, original: String): String {
    if (!english) return this
    val root = substringBefore('/')
    // Preserve a personal path whose actual stored name is already English.
    if (root == original.substringBefore('/')) return this
    return (storedRoots[root] ?: return this) + drop(root.length)
}

internal val LocalFolderNames = compositionLocalOf<Map<String, String>> { emptyMap() }

@Composable
internal fun displayFolder(value: String, aliases: Map<String, String> = LocalFolderNames.current): String {
    val root = value.substringBefore('/')
    return aliases[root]?.let { it + value.drop(root.length) }
        ?: value.folderForDisplay(LocalSettings.current.language == AppLanguage.ENGLISH)
}
