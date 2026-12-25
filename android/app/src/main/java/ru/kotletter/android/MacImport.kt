package ru.kotletter.android

import android.content.Context
import bridge.Bridge
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONObject

// Only the non-secret part of an existing profile goes to the preview.
internal class ImportMatch(item: Credentials) {
    val account = item.account
    val outgoing = item.outgoing
    val smtpLogin = item.smtpLogin
    val rules = item.rules
    fun unchanged(item: Credentials) = account == item.account && outgoing == item.outgoing &&
        smtpLogin == item.smtpLogin && rules == item.rules
}

internal class VerifiedImport(
    val source: MacProfile,
    val previous: ImportMatch?,
    val item: Credentials,
    val before: String?,
    val mapping: List<FolderMapping>?,
    val selected: List<FolderMapping>,
    val importRules: Boolean,
) {
    val id get() = item.account.id
    val fresh get() = previous == null
}

private fun String.selectedFolders(): List<FolderMapping> {
    val rows = JSONObject(this).getJSONArray("folders")
    return List(rows.length()) { rows.getJSONObject(it) }.filter {
        it.getInt("Present") == 1 && it.getInt("Selected") == 1
    }.map { FolderMapping(it.getString("Remote"), it.getString("Local"), it.getString("Delimiter"), true, true) }
}

internal suspend fun MacProfile.verify(
    context: Context, match: ImportMatch?, incoming: String, outgoingPassword: String?,
    importFolders: Boolean, importRules: Boolean,
): VerifiedImport {
    require(supported && account.login.isNotBlank() && smtpLogin.isNotBlank())
    val store = AccountStore(context)
    val old = withContext(profileIO) {
        if (match == null) {
            check(store.profiles().none { it.sameMailbox(account) })
            null
        } else checkNotNull(store.load(match.account.id)).also {
            check(match.unchanged(it) && compatible(it))
        }
    }
    val profile = if (old == null) account else account.copy(id = old.account.id, folderNames = old.account.folderNames)
    val smtp = if (old != null && signature == null) old.outgoing else outgoing
    val merged = if (importRules) mergedRules(old?.rules ?: MailRules()) else old?.rules ?: MailRules()
    val item = if (old == null) Credentials(profile, incoming, smtp, smtpLogin, outgoingPassword, merged)
        else Credentials(profile, old.password, smtp, smtpLogin, old.smtpPassword.takeUnless { old.samePassword }, merged)
    val live = withContext(Dispatchers.IO) {
        val found = item.discover(emptyList(), configured = true)
        Bridge.checkSMTPWithSecurity(smtp.host, smtp.port.toLong(), item.smtpLogin, item.smtpPassword, smtp.security)
        found
    }
    val before = if (old == null) null else withContext(profileIO) {
        Bridge.existingAccount(context.filesDir.absolutePath, profile.id).transferCatalog().decodeToString()
    }
    val saved = before?.selectedFolders()
    val candidate = when {
        importFolders && folders != null -> try { choices(live) } catch (_: IllegalArgumentException) {
            throw IllegalStateException("folder_conflict")
        }
        saved != null -> saved
        else -> live // only INBOX is preselected for a new, unmapped account
    }
    val selected = candidate.filter { it.selected }
    if (selected.any { choice -> live.none { it.selectable && it.remote == choice.remote && it.delimiter == choice.delimiter } }) {
        throw IllegalStateException("folder_conflict")
    }
    if (!merged.resolvedBy(selected)) throw IllegalStateException("rule_conflict")
    val change = candidate.takeUnless { saved != null && saved.toSet() == selected.toSet() }
    return VerifiedImport(this, match, item, before, change, selected, importRules)
}

// Changes span several SharedPreferences files. Capture just affected keys,
// so recovery never overwrites unrelated profile updates or check history.
internal class ImportPreferences(private val context: Context) {
    private val changes = JSONObject()
    private fun put(file: String, key: String, value: Any?) {
        if (value == null) return
        if (!changes.has(file)) changes.put(file, JSONObject())
        changes.getJSONObject(file).put(key, value)
    }

    fun prepare(settings: MacSettings?, items: List<VerifiedImport>, consent: ImportConsent): JSONObject {
        settings?.run {
            put("android_settings", "language", language)
            put("android_settings", "theme", theme)
            put("android_settings", "accent", accent)
            put("android_settings", "scale", percent)
            put("android_settings", "group_conversations", grouped)
            put("android_settings", "check_minutes", minutes)
            if (images != null || logos != null) {
                val prefs = context.getSharedPreferences("android_settings", Context.MODE_PRIVATE)
                val local = ImportPrivacy(ImagePolicy.fromSetting(prefs.getString("mail_images", null)),
                    prefs.getBoolean("sender_logos", false))
                val approved = consent.resolve(local, this)
                put("android_settings", "mail_images", approved.images.name)
                put("android_settings", "sender_logos", approved.logos)
            }
        }
        for (row in items) {
            val id = row.id
            if (row.mapping != null) {
                put("folder_setup", id, true)
                put("folder_setup", "baseline.$id", true)
            }
            if (row.fresh) put("inbox_sync", "initial.$id", true)
            if (row.fresh || row.source.paused || row.mapping != null) {
                put("inbox_sync", "mode.$id", "paused")
            }
        }
        val saved = JSONObject()
        changes.keys().forEach { file ->
            val old = context.getSharedPreferences(file, Context.MODE_PRIVATE).all
            val subset = JSONObject()
            changes.getJSONObject(file).keys().forEach { key -> subset.put(key, old[key] ?: JSONObject.NULL) }
            saved.put(file, subset)
        }
        return saved
    }

    @android.annotation.SuppressLint("UseKtx")
    fun commit(values: JSONObject = changes) {
        values.keys().forEach { file ->
            val editor = context.getSharedPreferences(file, Context.MODE_PRIVATE).edit()
            val subset = values.getJSONObject(file)
            subset.keys().forEach { key ->
                when (val value = subset.get(key)) {
                    is Boolean -> editor.putBoolean(key, value)
                    is Int -> editor.putInt(key, value)
                    is String -> editor.putString(key, value)
                    JSONObject.NULL -> editor.remove(key)
                    else -> error("storage")
                }
            }
            check(editor.commit())
        }
    }
}
