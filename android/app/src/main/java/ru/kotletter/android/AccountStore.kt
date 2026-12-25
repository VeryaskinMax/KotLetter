package ru.kotletter.android

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.AtomicFile
import bridge.Bridge
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.FileNotFoundException
import java.nio.file.Files
import java.security.KeyStore
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec
import kotlinx.coroutines.Dispatchers

// Keep all KeyStore and profile-directory operations ordered. A long native
// transfer runs separately so that a recreated activity can read the inbox.
@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
internal val profileIO = Dispatchers.IO.limitedParallelism(1)

// profileIO serializes the UI, background service and scheduled job. The active
// id and all profiles are one authenticated record. No directory listing or
// account name can ever pick an IMAP identity.
internal class AccountStore(private val context: Context) {
    private val record = AtomicFile(File(context.noBackupFilesDir, "account.bin"))
    private val undo = AtomicFile(File(context.noBackupFilesDir, "transfer-undo.bin"))
    private val deferred = AtomicFile(File(context.noBackupFilesDir, "transfer-pending.bin"))
    private val pending = File(context.noBackupFilesDir, "pending-profile")
    private val accounts = File(context.filesDir, "accounts")
    private val alias = "kotletter.imap.v1"
    private val aad = (context.packageName + "/" + alias).toByteArray()
    private val store by lazy { KeyStore.getInstance("AndroidKeyStore").apply { load(null) } }

    private fun newKey(): SecretKey {
        val purposes = KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
        val spec = KeyGenParameterSpec.Builder(alias, purposes)
            .setKeySize(256)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setRandomizedEncryptionRequired(true)
            .build()
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").run {
            init(spec)
            generateKey()
        }
    }

    private fun key() = store.getKey(alias, null) as SecretKey

    fun load(id: String? = null): Credentials? {
        val book = read() ?: return null
        return if (id == null) book.active else book.entries.firstOrNull { it.account.id == id }
    }

    fun profiles(): List<Account> = read()?.entries.orEmpty().map { it.account }

    private fun read(): ProfileBook? {
        recoverTransfer()
        return readObject(record)?.let { ProfileBook.decode(it) }
    }

    private fun binding(file: AtomicFile) =
        if (file === record) aad else aad + file.baseFile.name.toByteArray()

    private fun readObject(file: AtomicFile): JSONObject? {
        val bytes = try {
            file.readFully()
        } catch (e: FileNotFoundException) {
            if (file.baseFile.exists() || File(file.baseFile.path + ".bak").exists()) throw e
            return null
        }
        check(bytes.size > 12 + 16)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(128, bytes, 0, 12))
        cipher.updateAAD(binding(file))
        val plain = cipher.doFinal(bytes, 12, bytes.size - 12)
        try {
            return JSONObject(plain.decodeToString())
        } finally {
            plain.fill(0)
        }
    }

    private fun write(book: ProfileBook, encryptionKey: SecretKey = key()) =
        writeObject(record, book.encode(), encryptionKey)

    private fun writeObject(file: AtomicFile, data: JSONObject, encryptionKey: SecretKey = key()) {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, encryptionKey)
        cipher.updateAAD(binding(file))
        check(cipher.iv.size == 12)
        val plain = data.toString().toByteArray()
        val encrypted = try { cipher.doFinal(plain) } finally { plain.fill(0) }
        val stream = file.startWrite()
        try {
            stream.write(cipher.iv)
            stream.write(encrypted)
            file.finishWrite(stream)
        } catch (e: Exception) {
            file.failWrite(stream)
            throw e
        }
        // AtomicFile can log a failed rename without throwing. Verify the
        // committed bytes before updating UI or removing a previous cache.
        check(file.readFully().contentEquals(cipher.iv + encrypted))
    }

    // profileIO is the only reader/writer of these files. A crash leaves the
    // authenticated journal in place. Restore it before returning any account
    // to an activity, scheduled job or foreground service.
    private fun recoverTransfer() {
        if (!undo.baseFile.exists() && !File(undo.baseFile.path + ".bak").exists()) return
        val backup = checkNotNull(readObject(undo))
        val catalogs = backup.getJSONObject("catalogs")
        catalogs.keys().forEach { id ->
            check(validProfileID(id))
            val box = Bridge.existingAccount(context.filesDir.absolutePath, id)
            box.restoreTransferCatalog(catalogs.getString(id).encodeToByteArray())
        }
        val old = backup.optJSONObject("book")
        replace(record, old)
        replace(deferred, backup.optJSONObject("waiting"))
        ImportPreferences(context).commit(backup.getJSONObject("prefs"))
        val created = backup.getJSONArray("created")
        val existing = old?.let { ProfileBook.decode(it).entries.map { row -> row.account.id } }.orEmpty()
        for (i in 0 until created.length()) {
            val id = created.getString(i)
            check(validProfileID(id) && id !in existing && !Files.isSymbolicLink(accounts.toPath()))
            val dir = File(accounts, id)
            check(!Files.isSymbolicLink(dir.toPath()) && dir.deleteRecursively())
        }
        replace(undo, null)
    }

    private fun replace(file: AtomicFile, value: JSONObject?) {
        if (value != null) writeObject(file, value) else {
            file.delete()
            check(!file.baseFile.exists() && !File(file.baseFile.path + ".bak").exists())
        }
    }

    fun waitingForLogin(): List<MacProfile> {
        recoverTransfer()
        val list = readObject(deferred)?.getJSONArray("profiles") ?: return emptyList()
        return List(list.length()) { MacProfile.fromWaitingRecord(list.getJSONObject(it)) }
    }

    private fun waitingDocument(profiles: List<MacProfile>): JSONObject? {
        require(profiles.size <= 64)
        return if (profiles.isEmpty()) null else JSONObject().put("profiles",
            JSONArray().apply { profiles.forEach { put(it.waitingRecord()) } })
    }

    // Run on profileIO. Never remove a connected account, its key, or its
    // messages when cancelling an unfinished import.
    fun discardWaiting(snapshot: List<WaitingMailbox>, selected: Set<Int>) {
        val current = waitingForLogin()
        val remaining = remainingProfiles(current, snapshot, selected)
        replace(deferred, waitingDocument(remaining))
    }

    fun importProfiles(items: List<VerifiedImport>, settings: MacSettings?, waiting: List<MacProfile>,
        consent: ImportConsent = ImportConsent()) {
        val book = read()
        check(!pending.exists())
        val entries = book?.entries.orEmpty().toMutableList()
        val catalogs = JSONObject()
        val created = JSONArray()
        val files = context.filesDir.absolutePath
        for (row in items) {
            val index = entries.indexOfFirst { it.account.sameMailbox(row.item.account) }
            if (row.previous == null) {
                check(index < 0 && !File(accounts, row.id).exists() && validProfileID(row.id))
                created.put(row.id)
                entries.add(row.item)
            } else {
                check(index >= 0 && row.previous.unchanged(entries[index]))
                val current = entries[index]
                check(row.item.password == current.password && row.item.smtpPassword == current.smtpPassword &&
                    row.item.samePassword == current.samePassword && row.source.compatible(current))
                val target = Bridge.existingAccount(files, row.id)
                check(target.transferCatalog().decodeToString() == row.before)
                if (row.mapping != null) catalogs.put(row.id, row.before)
                entries[index] = row.item
            }
        }
        val deferredProfiles = waiting.filter { p -> entries.none { it.account.sameMailbox(p.account) } }
        val nextWaiting = waitingDocument(deferredProfiles)
        val preferences = ImportPreferences(context)
        val backup = JSONObject().put("book", book?.encode()).put("catalogs", catalogs)
            .put("prefs", preferences.prepare(settings, items, consent)).put("waiting", readObject(deferred))
            .put("created", created)
        writeObject(undo, backup, if (store.containsAlias(alias)) key() else newKey())
        try {
            for (row in items) {
                val mapping = row.mapping ?: continue
                val box = if (row.fresh) Bridge.openAccount(files, row.id) else Bridge.existingAccount(files, row.id)
                box.configureFolders(mapping.encodeMapping())
            }
            preferences.commit()
            replace(deferred, nextWaiting)
            if (items.isNotEmpty()) write(ProfileBook(entries, book?.activeID ?: entries.first().account.id))
            replace(undo, null)
        } catch (e: Exception) {
            recoverTransfer()
            throw e
        }
    }

    private fun prepare(id: String) {
        check(validProfileID(id) && !pending.exists())
        pending.outputStream().use {
            it.write(id.toByteArray())
            it.fd.sync()
        }
    }

    // Only an unreferenced UUID marked by begin/remove can be discarded.
    // Process death on either side of a registry commit is recoverable.
    fun restore(): Account? {
        val book = read()
        if (pending.exists()) {
            val id = pending.readText()
            if (validProfileID(id) && book?.entries.orEmpty().none { it.account.id == id }) {
                check(!Files.isSymbolicLink(accounts.toPath()))
                val dir = File(accounts, id)
                check(!Files.isSymbolicLink(dir.toPath()) && dir.deleteRecursively())
            }
            check(pending.delete())
        }
        return book?.active?.account
    }

    fun begin(account: Account) {
        check(!File(accounts, account.id).exists())
        check(profiles().none { it.id == account.id || it.sameMailbox(account) })
        prepare(account.id)
    }

    fun save(credentials: Credentials) {
        val previous = read()
        val account = credentials.account
        check(pending.readText() == account.id)
        val entries = previous?.entries.orEmpty()
        check(entries.none { it.account.sameMailbox(account) })
        val next = ProfileBook(entries + credentials, account.id)
        write(next, if (previous == null && !store.containsAlias(alias)) newKey() else key())
        check(restore() == account)
    }

    fun activate(id: String): Account {
        val book = checkNotNull(read())
        if (book.activeID == id) return book.active.account
        val updated = ProfileBook(book.entries, id)
        write(updated)
        return updated.active.account
    }

    fun reorder(ids: List<String>): List<Account> {
        val next = checkNotNull(read()).reordered(ids)
        write(next)
        return next.entries.map { it.account }
    }

    fun update(credentials: Credentials, approval: SmtpApproval? = null) {
        val book = checkNotNull(read())
        val profile = credentials.account
        val original = book.entries.single { it.account.id == profile.id }
        check(credentials.canReplace(original, approval))
        val next = book.entries.map { if (it.account.id == profile.id) credentials.withRules(it.rules) else it }
        write(ProfileBook(next, book.activeID))
    }

    // Called on profileIO. Never reactivate a different profile to edit its rules.
    fun updateRules(id: String, previous: MailRules, next: MailRules) {
        val book = checkNotNull(read())
        val current = book.entries.single { it.account.id == id }
        check(current.rules == previous)
        if (previous == next) return
        val entries = book.entries.map { if (it === current) it.withRules(next) else it }
        write(ProfileBook(entries, book.activeID))
    }

    fun updateOutgoing(previous: Credentials, next: Credentials, approval: SmtpApproval?) {
        check(next.outgoing.ready)
        val current = checkNotNull(load(previous.account.id))
        check(current.account == previous.account && current.outgoing == previous.outgoing &&
            current.smtpTarget == previous.smtpTarget && current.smtpPassword == previous.smtpPassword &&
            current.password == previous.password && current.password == next.password)
        update(next, approval)
    }

    fun remove(id: String): Account? {
        val book = checkNotNull(read())
        check(book.entries.any { it.account.id == id })
        val rest = book.entries.filterNot { it.account.id == id }
        if (rest.isEmpty()) {
            signOut()
            return null
        }
        val active = if (book.activeID == id) rest.first().account.id else book.activeID
        prepare(id)
        write(ProfileBook(rest, active))
        return restore()
    }

    // Only the final account or an explicit reset of an unreadable registry.
    fun signOut() {
        check(runCatching { profiles().size }.getOrNull()?.let { it <= 1 } != false)
        if (store.containsAlias(alias)) store.deleteEntry(alias)
        check(!store.containsAlias(alias))
        check(!Files.isSymbolicLink(accounts.toPath()) && accounts.deleteRecursively())
        Files.deleteIfExists(pending.toPath())
        record.delete()
        undo.delete()
        deferred.delete()
        check(load() == null)
    }
}

private fun validProfileID(id: String): Boolean =
    runCatching { UUID.fromString(id).toString() == id }.getOrDefault(false)

// Versions up to 0.6 stored a single object. Read it in place, leaving its
// original UUID, key, folder mapping and pending operations intact. The first
// explicit mutation writes the collection format under the very same key.
internal class ProfileBook(val entries: List<Credentials>, val activeID: String) {
    val active = entries.single { it.account.id == activeID }

    init {
        check(entries.all { validProfileID(it.account.id) })
        check(entries.distinctBy { it.account.id }.size == entries.size)
    }

    // A stale editor must never discard a newly added profile or revive a removed one.
    fun reordered(ids: List<String>): ProfileBook {
        val current = entries.associateBy { it.account.id }
        require(ids.size == entries.size && ids.toSet() == current.keys)
        return ProfileBook(ids.map(current::getValue), activeID)
    }

    fun encode(): JSONObject {
        val rows = JSONArray()
        for (credentials in entries) {
            val a = credentials.account
            val item = JSONObject().put("id", a.id).put("host", a.host).put("port", a.port)
                .put("login", a.login).put("password", credentials.password)
                .put("address", a.address).put("name", a.name).put("provider", a.provider)
                .put("mirrorFolders", a.mirrorFolders).put("smtpLogin", credentials.smtpLogin)
                .put("folderNames", JSONObject(a.folderNames))
                .put("mailRules", credentials.rules.encode())
                .put("outgoing", credentials.outgoing.run {
                    JSONObject().put("host", host).put("port", port).put("address", address)
                        .put("signature", signature).put("security", security)
                        .put("signatureStyles", signatureStyles)
                })
            if (!credentials.samePassword) item.put("smtpPassword", credentials.smtpPassword)
            rows.put(item)
        }
        return JSONObject().put("version", 2).put("active", activeID).put("profiles", rows)
    }

    companion object {
        fun decode(json: JSONObject): ProfileBook {
            if (!json.has("version") && !json.has("profiles")) {
                val only = profile(json)
                return ProfileBook(listOf(only), only.account.id)
            }
            check(json.getInt("version") == 2)
            val rows = json.getJSONArray("profiles")
            return ProfileBook(List(rows.length()) { profile(rows.getJSONObject(it)) }, json.getString("active"))
        }

        private fun profile(json: JSONObject): Credentials {
            val host = json.getString("host")
            val port = json.getInt("port")
            val login = json.getString("login")
            val outgoing = json.optJSONObject("outgoing")?.let {
                Outgoing(it.getString("host"), it.getInt("port"), it.getString("address"),
                    it.getString("signature"), it.optString("security", "TLS"), it.optString("signatureStyles", ""))
            } ?: defaultOutgoing(host, port, login)
            val address = json.optString("address", login.takeIf(::senderAddress)
                ?: outgoing.address.ifBlank { login })
            val service = MailService.detect(address).takeIf {
                it.imap == host && it.imapLogin(address) == login && it.smtp == outgoing.host
            } ?: MailService.CUSTOM
            val account = Account(json.getString("id"), host, port, login, address, json.optString("name", ""),
                json.optString("provider", service.id), json.optBoolean("mirrorFolders", false),
                json.optJSONObject("folderNames")?.let { names ->
                    names.keys().asSequence().associateWith { names.getString(it) }
                }.orEmpty())
            return Credentials(account, json.getString("password"), outgoing, json.optString("smtpLogin", login),
                if (json.has("smtpPassword")) json.getString("smtpPassword") else null,
                MailRules.decode(json.optJSONObject("mailRules")))
        }
    }
}
