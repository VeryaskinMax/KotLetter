package ru.kotletter.android

import android.util.JsonReader
import android.util.JsonToken
import org.json.JSONArray
import org.json.JSONObject
import java.io.StringReader
import java.util.UUID

// Do not let JSONObject silently accept a duplicate key, a string in place of
// a boolean, or unbounded recursion in a file received from another device.
private fun JsonReader.valueAt(depth: Int): Any {
    require(depth <= 9)
    return when (peek()) {
        JsonToken.BEGIN_OBJECT -> JSONObject().also { obj ->
            beginObject()
            while (hasNext()) {
                val key = nextName()
                require(!obj.has(key) && obj.length() < 40)
                obj.put(key, valueAt(depth + 1))
            }
            endObject()
        }
        JsonToken.BEGIN_ARRAY -> JSONArray().also { array ->
            beginArray()
            while (hasNext()) {
                require(array.length() < 10000)
                array.put(valueAt(depth + 1))
            }
            endArray()
        }
        JsonToken.STRING -> nextString()
        JsonToken.NUMBER -> nextString().toInt()
        JsonToken.BOOLEAN -> nextBoolean()
        else -> throw IllegalArgumentException()
    }
}

private fun JSONObject.fields(vararg allowed: String) {
    require(keys().asSequence().all { it in allowed })
}

private fun JSONObject.text(key: String, limit: Int = 512, default: String? = null): String {
    val value = if (has(key)) get(key) as String else requireNotNull(default)
    require(value.length <= limit && value.none { it.isISOControl() || it in '\u202a'..'\u202e' || it in '\u2066'..'\u2069' })
    return value
}

private fun JSONObject.flag(key: String, fallback: Boolean = false) =
    if (has(key)) get(key) as Boolean else fallback

private fun JSONObject.port() = (get("port") as Int).also { require(it in 1..65535) }

private fun String.localPath() = apply {
    require(trim() == this && split('/').none { it.isBlank() || it == "." || it == ".." })
}

private fun JSONObject.rows(key: String, max: Int): List<JSONObject>? {
    if (!has(key)) return null
    val rows = getJSONArray(key)
    require(rows.length() <= max)
    return List(rows.length()) { rows.getJSONObject(it) }
}

internal class MacSettings(data: JSONObject) {
    init {
        data.fields("language", "theme", "grouped", "intervalSeconds", "images", "logos", "notifications", "accent", "scale")
    }
    val language = data.opt("language")?.let { (it as String).also { code -> require(code in listOf("ru", "en")) } }
    val theme = data.opt("theme")?.let { (it as String).uppercase().also { v -> require(v in listOf("LIGHT", "DARK")) } }
    val accent = data.opt("accent")?.let { (it as String).uppercase().also { v -> require(v in listOf("BLUE", "GREEN", "ORANGE")) } }
    val grouped = data.opt("grouped") as Boolean?
    val images = data.opt("images")?.let { ImagePolicy.valueOf((it as String).uppercase()) }
    val logos = data.opt("logos") as Boolean?
    val notifications = data.opt("notifications") as Boolean?
    val seconds = (data.opt("intervalSeconds") as Int?)?.also { require(it in 1..86400) }
    val scale = (data.opt("scale") as Int?)?.also { require(it in 1..1000) }
    val minutes = seconds?.let { n -> listOf(15, 30, 60).firstOrNull { it * 60 >= n } ?: 60 }
    val percent = scale?.let { n -> listOf(90, 100, 115).minBy { kotlin.math.abs(it - n) } }
}

// Store only the choices made on the phone. Re-read the policy at commit time.
internal data class ImportConsent(val images: Boolean = false, val logos: Boolean = false) {
    fun resolve(local: ImportPrivacy, settings: MacSettings) =
        local.incoming(settings).applyTo(local, images, logos)
}

// Compare effective access. NEVER also disables a previously enabled logo
// preference, so importing ASK must not silently turn those requests back on.
internal data class ImportPrivacy(val images: ImagePolicy, val logos: Boolean) {
    val onlineLogos get() = images.allowLogos(logos)

    fun increasesImages(previous: ImportPrivacy): Boolean = when (images) {
        ImagePolicy.NEVER -> false
        ImagePolicy.ASK -> previous.images == ImagePolicy.NEVER
        ImagePolicy.ALWAYS -> previous.images != ImagePolicy.ALWAYS
    }

    fun requestsLogos(previous: ImportPrivacy) = onlineLogos && !previous.onlineLogos

    fun incoming(settings: MacSettings) = ImportPrivacy(settings.images ?: images, settings.logos ?: logos)

    fun applyTo(previous: ImportPrivacy, allowImages: Boolean = false, allowLogos: Boolean = false): ImportPrivacy {
        val mode = if (increasesImages(previous) && !allowImages) previous.images else images
        return ImportPrivacy(mode, mode.allowLogos(onlineLogos && (previous.onlineLogos || allowLogos)))
    }
}

// Only the encrypted local waiting list carries Android's notification choice.
// It is outside the wire format and contains no text from the password fields.
internal class MacProfile(val raw: JSONObject, val notifyOnLogin: Boolean? = null) {
    init {
        raw.fields("ref", "name", "provider", "address", "imap", "smtp", "samePassword", "paused",
            "mirrorFolders", "folders", "rules", "blocked", "signature", "auth")
    }
    val ref = raw.text("ref", 96).also { require(it.isNotBlank()) }
    private fun endpoint(key: String) = raw.getJSONObject(key).also {
        it.fields("host", "port", "security", "login")
        require(validHost(it.text("host")))
    }
    private val imap = endpoint("imap")
    private val smtp = endpoint("smtp")
    val account = Account(UUID.randomUUID().toString(), imap.text("host"), imap.port(), imap.text("login"),
        raw.text("address").also { require(senderAddress(it)) }, raw.text("name", default = ""),
        MailService.from(raw.text("provider", default = "custom")).id, raw.flag("mirrorFolders"))
    val smtpLogin = smtp.text("login")
    val shared = raw.flag("samePassword", true)
    val paused = raw.flag("paused")
    val signature = raw.opt("signature") as JSONObject?
    private val body = signature?.get("text") as String? ?: ""
    init {
        signature?.fields("text", "styles", "simplified")
        require('\u0000' !in body)
    }
    private val styles = signature?.text("styles", 65536, "") ?: ""
    val outgoing = Outgoing(smtp.text("host"), smtp.port(), account.address, body, smtp.text("security"),
        SignatureText(body, styles).encoded)
    val simplified = signature?.flag("simplified") == true || (styles.isNotEmpty() && outgoing.signatureStyles != styles)
    val supported = raw.text("auth", default = "password") == "password" &&
        imap.text("security") == "TLS" && outgoing.ready
    val folders = raw.rows("folders", 2048)?.map {
        it.fields("remote", "local", "delimiter", "selected")
        val selected = it.get("selected") as Boolean
        val remote = it.text("remote", 2048).also { name -> require(name.isNotBlank()) }
        val path = it.text("local", 2048)
        FolderMapping(remote, if (selected) path.localPath() else path, it.text("delimiter", 1), true, selected)
    }?.also { require(it.validateMapping(it)) }
    val rules = raw.rows("rules", 4096)?.map {
        it.fields("name", "field", "op", "value", "target", "enabled")
        MailRule(name = it.text("name"), field = it.text("field"), op = it.text("op"),
            value = it.text("value", 4096), target = it.text("target", 2048).localPath(),
            enabled = it.get("enabled") as Boolean).also { rule -> require(rule.valid()) }
    }
    val blocked = if (raw.has("blocked")) raw.getJSONArray("blocked").let { rows ->
        List(rows.length()) { (rows.get(it) as String).also { email -> require(senderAddress(email)) } }.distinct()
    } else null

    // A different account, sender or SMTP endpoint can never inherit a stored password.
    fun compatible(item: Credentials) = item.account.sameMailbox(account) && item.account.address == account.address &&
        item.outgoing.host.equals(outgoing.host, true) && item.outgoing.port == outgoing.port &&
        item.outgoing.security == outgoing.security && item.smtpLogin == smtpLogin

    fun choices(live: List<FolderMapping>): List<FolderMapping> {
        val imported = folders.orEmpty().associateBy { it.remote }
        val active = live.filter { it.selectable }.associateBy { it.remote }
        require(imported.values.filter { it.selected }.all { active[it.remote]?.delimiter == it.delimiter })
        return live.map { row ->
            val source = imported[row.remote]
            if (source == null || !source.selected) row.copy(selected = row.remote == "INBOX")
            else row.copy(local = source.local, selected = true)
        }.also { require(it.validateMapping(live)) }
    }

    fun mergedRules(old: MailRules): MailRules {
        // Preserve local IDs on replay, including for duplicate conditions.
        val previous = old.rules.groupBy { it.copy(id = "") }.mapValues { it.value.toMutableList() }
        return MailRules(rules?.map { previous[it.copy(id = "")]?.removeLastOrNull() ?: it } ?: old.rules,
            blocked ?: old.blocked)
    }

    fun deferred(withFolders: Boolean, withRules: Boolean, sharedPassword: Boolean, notify: Boolean?): MacProfile {
        if (withFolders == (folders != null) && withRules == (rules != null || blocked != null) &&
            shared == sharedPassword && notify == notifyOnLogin) return this
        val next = JSONObject(raw.toString())
        if (!withFolders) next.remove("folders")
        if (!withRules) {
            next.remove("rules")
            next.remove("blocked")
        }
        next.put("samePassword", sharedPassword)
        return MacProfile(next, notify)
    }

    fun waitingRecord(): JSONObject = JSONObject().put("profile", raw).put("notify", notifyOnLogin)

    companion object {
        fun fromWaitingRecord(entry: JSONObject) = MacProfile(entry.getJSONObject("profile"), entry.opt("notify") as Boolean?)
    }
}

// Refs are local to one transfer and may repeat after a second scan.
internal data class WaitingMailbox(val address: String, val host: String, val port: Int, val login: String) {
    constructor(profile: MacProfile) : this(profile.account.address, profile.account.host,
        profile.account.port, profile.account.login)
}

internal fun remainingProfiles(current: List<MacProfile>, snapshot: List<WaitingMailbox>, selected: Set<Int>): List<MacProfile> {
    require(selected.isNotEmpty() && selected.all { it in current.indices })
    check(current.map(::WaitingMailbox) == snapshot)
    return current.filterIndexed { index, _ -> index !in selected }
}

internal fun MailRules.resolvedBy(folders: List<FolderMapping>): Boolean {
    val counts = folders.filter { it.selected }.groupingBy { it.local }.eachCount()
    return rules.all { !it.enabled || counts[it.target] == 1 } && (blocked.isEmpty() || counts[SPAM] == 1)
}

internal class MacTransfer(
    val settings: MacSettings?, val profiles: List<MacProfile>, val passwordRefs: Set<String> = emptySet(),
) {
    companion object {
        fun decode(bytes: ByteArray): MacTransfer {
            require(bytes.size in 1..2097152)
            val root = JsonReader(StringReader(bytes.decodeToString(throwOnInvalidSequence = true))).use {
                val value = it.valueAt(0) as JSONObject
                require(it.peek() == JsonToken.END_DOCUMENT)
                value
            }
            root.fields("version", "settings", "profiles", "passwordRefs")
            require(root.get("version") == 1)
            val settings = (root.opt("settings") as JSONObject?)?.let(::MacSettings)
            val profiles = requireNotNull(root.rows("profiles", 64)).map(::MacProfile)
            require(settings != null || profiles.isNotEmpty())
            require(profiles.distinctBy { it.ref }.size == profiles.size)
            require(profiles.filter { it.account.login.isNotBlank() }.distinctBy {
                Triple(it.account.host.lowercase(), it.account.port, it.account.login)
            }.size == profiles.count { it.account.login.isNotBlank() })
            val refs = if (root.has("passwordRefs")) {
                val offered = root.getJSONArray("passwordRefs")
                require(offered.length() in 1..profiles.size)
                List(offered.length()) { i ->
                    val ref = offered.get(i) as String
                    val profile = profiles.single { it.ref == ref }
                    require(ref == "p${profiles.indexOf(profile) + 1}" && profile.supported &&
                        profile.account.login.isNotBlank() && profile.smtpLogin.isNotBlank())
                    ref
                }.toSet().also { require(it.size == offered.length()) }
            } else emptySet()
            return MacTransfer(settings, profiles, refs)
        }
    }
}

// Decode the complete response in the approved order before contacting any
// mail server. Nothing from this frame enters waitingRecord or a text field.
internal class IncomingPasswords(val imap: String, val smtp: String?)

internal fun decodePasswords(packet: ByteArray, requested: List<MacProfile>): List<IncomingPasswords> {
    var offset = 0
    fun read(): String {
        require(offset + 2 <= packet.size)
        val length = (packet[offset].toInt() and 255) * 256 + (packet[offset + 1].toInt() and 255)
        offset += 2
        require(length in 1..4096 && offset + length <= packet.size)
        return packet.decodeToString(offset, offset + length, throwOnInvalidSequence = true).also { offset += length }
    }
    try {
        require(requested.size in 1..64 && requested.distinctBy { it.ref }.size == requested.size)
        return requested.map { profile ->
            require(profile.supported && read() == profile.ref)
            val imap = read()
            val smtp = read()
            require((imap == smtp) == profile.shared)
            IncomingPasswords(imap, smtp.takeUnless { profile.shared })
        }.also { require(offset == packet.size) }
    } finally {
        packet.fill(0)
    }
}
