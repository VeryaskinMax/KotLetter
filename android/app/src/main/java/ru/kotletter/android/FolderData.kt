package ru.kotletter.android

import bridge.Bridge
import org.json.JSONArray
import org.json.JSONObject

internal const val INBOX = "Входящие"

internal data class FolderMapping(
    val remote: String,
    val local: String,
    val delimiter: String,
    val selectable: Boolean,
    val selected: Boolean,
)

internal data class FolderSnapshot(
    val remote: String, val local: String, val loaded: Int, val server: Int, val unread: Int,
    val skipped: Int, val headers: Int, val validity: Long, val ids: String, val flags: String, val content: String,
    val localLoaded: Int = loaded, val localUnread: Int = unread, val hidden: Boolean = false,
)

// The bridge repeats local totals on every source of the path. Summing the
// physical mailboxes would count copies under several Gmail labels twice.
// UID validity and the comparison digests always belong to one remote.
internal fun List<FolderSnapshot>.localFolders(): Map<String, LocalFolder> =
    filterNot { it.hidden }.groupBy { it.local }.mapValues { (_, sources) ->
        val row = sources.first()
        LocalFolder(
            loaded = row.localLoaded,
            server = if (sources.size == 1) row.server else -1,
            unread = row.localUnread,
            sources = sources.count { it.remote.isNotEmpty() },
        )
    }

internal fun JSONObject.folderSnapshots(): List<FolderSnapshot> {
    val rows = getJSONArray("folders")
    return List(rows.length()) { i ->
        val row = rows.getJSONObject(i)
        val loaded = row.getInt("loaded")
        val unread = row.getInt("unread")
        FolderSnapshot(
            row.getString("remote"), row.getString("local"), loaded,
            row.getInt("server"), unread, row.getInt("skipped"),
            row.getInt("headersOnly"), row.getLong("validity"), row.optString("idDigest"),
            row.optString("flagDigest"), row.optString("contentDigest"),
            row.optInt("localLoaded", loaded), row.optInt("localUnread", unread), row.optBoolean("hidden"),
        )
    }
}

// Discover before touching the local profile. A previously confirmed selection
// must not expand automatically if a new mailbox appears in a subsequent LIST.
internal fun Credentials.discover(
    previous: List<FolderSnapshot>, configured: Boolean,
): List<FolderMapping> {
    val raw = Bridge.checkFolders(account.host, account.port.toLong(), account.login, password)
    return JSONArray(raw.decodeToString()).folderChoices(previous, configured)
}

internal fun JSONArray.folderChoices(
    previous: List<FolderSnapshot>, configured: Boolean,
): List<FolderMapping> {
    val saved = previous.associateBy { it.remote }
    return List(length()) { i ->
        val item = getJSONObject(i)
        val remote = item.getString("Remote")
        val known = saved[remote]
        val selectable = item.getBoolean("Selectable")
        FolderMapping(
            remote, known?.local ?: item.getString("Local"), item.getString("Delimiter"),
            selectable, selectable && (!configured || known != null || remote == "INBOX"),
        )
    }.sortedBy { it.remote != "INBOX" }
}

internal fun List<FolderMapping>.validateMapping(original: List<FolderMapping>): Boolean {
    if (size != original.size) return false
    val source = original.associateBy { it.remote }
    val names = mutableSetOf<String>()
    for (item in this) {
        val checked = source[item.remote] ?: return false
        if (!names.add(item.remote) || checked.delimiter != item.delimiter ||
            checked.selectable != item.selectable || (item.selected && !item.selectable)) return false
        if (item.remote == "INBOX" && (!item.selected || item.local != INBOX)) return false
        if (item.selected && (item.local.any { it.isISOControl() } ||
                item.local.split('/').any { it.isBlank() || it == "." || it == ".." })) return false
    }
    return "INBOX" in names
}

internal fun List<FolderMapping>.encodeMapping(): ByteArray {
    val rows = JSONArray()
    for (item in this) {
        rows.put(JSONObject().put("Remote", item.remote).put("Local", item.local)
            .put("Delimiter", item.delimiter).put("Selectable", item.selectable).put("Selected", item.selected))
    }
    return rows.toString().encodeToByteArray()
}
