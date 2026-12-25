package ru.kotletter.android

import android.content.Context
import androidx.core.content.edit
import bridge.Mailbox
import org.json.JSONArray
import org.json.JSONObject

internal data class MailRef(val valid: Long, val uid: Long, val id: Long)
internal data class NewMail(
    val valid: Long, val uid: Long, val id: Long, val folder: String, val sender: String, val subject: String,
)

// Every selected folder has its own UID sequence, even inside one account.
// The bridge owns the opaque folder keys and checks UIDVALIDITY on each read.
internal class MailArrivals(private val context: Context, private val account: Account, private val box: Mailbox) {
    private val id = account.id
    private val prefs = context.getSharedPreferences(STORE, Context.MODE_PRIVATE)
    private val epoch = MailNotifications.epoch(context, id)
    private var cursors: JSONObject? = null
    private var pending = emptySet<String>()

    private fun current() = epoch.isNotEmpty() && MailNotifications.epoch(context, id) == epoch &&
        BackgroundSync.mode(context, id) == SyncMode.ENABLED

    private fun snapshot(migrateInbox: Boolean = false): JSONObject {
        val payload = JSONObject()
        cursors?.let { payload.put("cursors", it) }
        if (pending.isNotEmpty()) payload.put("pending", JSONArray(pending))
        if (migrateInbox) {
            payload.put("valid", prefs.getLong("valid.$id", 0L))
            payload.put("after", prefs.getLong("after.$id", 0L))
        }
        return JSONObject(box.folderArrivals(payload.toString().encodeToByteArray()).decodeToString())
    }

    private fun JSONObject.pendingMoves(): Set<String> {
        val rows = getJSONArray("pending")
        return (0 until rows.length()).mapTo(mutableSetOf()) { rows.getString(it) }
    }

    @android.annotation.SuppressLint("UseKtx")
    private fun save(next: JSONObject, moves: Set<String>): Boolean = synchronized(MailNotifications) {
        // The user may have changed the subscription while SQLite was busy.
        if (!current()) return@synchronized false
        prefs.edit().putString("epoch.$id", epoch).putString("cursors.$id", next.toString())
            .putStringSet("moves.$id", moves).remove("valid.$id").remove("after.$id").commit()
    }

    // The previous high-water mark survives a failed/partial sync. Suppress
    // our own moves even if the process stops just after IMAP accepts MOVE.
    fun prepare(): Boolean {
        if (!current()) return false
        val existing = prefs.getString("epoch.$id", null) == epoch
        val stored = if (existing) prefs.getString("cursors.$id", null) else null
        cursors = stored?.let { JSONObject(it) }
        if (existing) pending = prefs.getStringSet("moves.$id", null).orEmpty()
        val before = snapshot(migrateInbox = existing && stored == null && prefs.contains("valid.$id"))
        // Keep previous boundaries for known folders, silently baseline newly
        // enabled folders and preserve an existing INBOX cursor on upgrade.
        val start = before.getJSONObject("start")
        val moves = pending + before.pendingMoves()
        if ((stored != start.toString() || pending != moves) && !save(start, moves)) return false
        cursors = start
        pending = moves
        return true
    }

    // Run on the single sync writer after a successful, committed sync. No
    // message text, folder name or address is persisted by this cursor.
    fun complete() {
        if (!current()) return
        val state = snapshot()
        val items = state.getJSONArray("items")
        val newMail = buildList {
            for (i in 0 until items.length()) {
                val row = items.getJSONObject(i)
                if (row.getString("fingerprint") in pending) continue
                add(NewMail(row.getLong("valid"), row.getLong("uid"), row.getLong("id"),
                    row.getString("folder"), row.getString("sender"), row.getString("subject")))
            }
        }
        if (!save(state.getJSONObject("cursors"), state.pendingMoves())) return
        for (old in MailNotifications.active(context, id)) {
            try {
                box.arrival(old.valid, old.uid, old.id)
            } catch (e: Exception) {
                if (e.message == "stale" && current()) MailNotifications.dismiss(context, id, old.id)
            }
        }
        synchronized(MailNotifications) {
            if (current()) MailNotifications.publish(context, account, newMail)
        }
    }

    companion object {
        private const val STORE = "mail_cursors"
        fun forget(context: Context, profile: String?) = synchronized(MailNotifications) {
            val prefs = context.getSharedPreferences(STORE, Context.MODE_PRIVATE)
            if (profile == null) {
                prefs.edit { clear() }
                MailNotifications.forgetAll(context)
            } else {
                prefs.edit {
                    for (key in listOf("epoch", "cursors", "valid", "after", "moves")) remove("$key.$profile")
                }
                MailNotifications.forget(context, profile)
            }
        }
    }
}
