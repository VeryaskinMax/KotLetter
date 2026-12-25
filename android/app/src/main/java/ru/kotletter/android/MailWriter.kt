package ru.kotletter.android

import android.app.Application
import android.net.Uri
import android.provider.OpenableColumns
import android.widget.Toast
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.runtime.*
import bridge.Bridge
import bridge.Mailbox
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.drop
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.*
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import org.json.JSONObject

private fun writeError(e: Exception): Int = when (e.message) {
    "pending", "uncertain" -> R.string.out_uncertain
    "sent_cleanup" -> R.string.out_cleanup
    "authentication" -> R.string.auth_failure
    "tls" -> R.string.tls_failure
    "timeout" -> R.string.sync_timeout
    "network" -> R.string.network_failure
    "draft_copy" -> R.string.out_sender_copy
    "draft_mapping" -> R.string.out_folder
    "draft_sync" -> R.string.out_sync_failed
    "sent_folder" -> R.string.out_sent_folder
    "attachment" -> R.string.out_file_error
    "too_large" -> R.string.out_file_size
    "duplicate" -> R.string.out_duplicate
    "headers_only", "draft_large" -> R.string.header_only
    "draft_changed", "stale" -> R.string.out_conflict
    "recipients" -> R.string.out_bad_to
    "subject" -> R.string.out_bad_subject
    "invalid" -> R.string.out_invalid
    "busy" -> R.string.out_busy
    "smtp" -> R.string.out_refused
    else -> R.string.out_storage
}

// The editor and all actions (including onStop) read the same live values.
// Do not serialize mail content into an Activity's saved instance state.
internal class DraftFields(draft: Draft, val recipients: RecipientLookup, val signature: String) {
    val to = TextFieldState(draft.to)
    val cc = TextFieldState(draft.cc)
    val subject = TextFieldState(draft.subject)
    private val formatted = messageText(draft.body, draft.html)
    var externalHtml by mutableStateOf(formatted == null)
        private set
    val editor = SignatureEditor(formatted ?: SignatureText(draft.body), message = true)
    private val markup by derivedStateOf { editor.value.messageHtml() }

    fun convert() { externalHtml = false }

    fun read(envelope: Draft): Draft {
        val text = editor.input.text.toString()
        return envelope.copy(
            to = to.text.toString(), cc = cc.text.toString(), subject = subject.text.toString(),
            body = text, html = if (externalHtml) envelope.html else markup,
        )
    }
}

internal class MailWriter(
    private val model: InboxModel, private val app: Application, private val store: AccountStore,
) {
    private val scope get() = model.viewModelScope
    // A sender change is local to this editor. The mailbox behind the editor
    // and the active profile in the account store must stay where they were.
    private var editorBox: Mailbox? = null
    private var lease: bridge.DraftEditor? = null

    // Also protect imports that have not reached their first autosave.
    private suspend fun withEditor(target: Mailbox, action: suspend () -> Unit) {
        var next: bridge.DraftEditor? = null
        try {
            withContext(Dispatchers.IO) { next = target.beginDraftEdit() }
            action()
            releaseParts()
            lease = next
            next = null
        } finally {
            next?.let { withContext(NonCancellable + Dispatchers.IO) { it.close() } }
        }
    }

    fun releaseParts() {
        val previous = lease ?: return
        lease = null
        scope.launch(NonCancellable + Dispatchers.IO) { previous.close() }
    }
    private var editorAccount by mutableStateOf<Account?>(null)
    private var editorHasDrafts by mutableStateOf(false)
    private var movedAutosave = false
    private var automatic: SignatureText? = null
    private val box get() = editorBox ?: model.mailbox
    val senderID get() = (editorAccount ?: model.account)?.id
    val senderProfiles get() = model.profiles
    private val saveLock = Mutex()
    private var timer: Job? = null
    private var syncTimer: Job? = null
    private var listing: Job? = null
    private var original: Draft? = null
    private var revision = ""
    private var persisted by mutableStateOf<Draft?>(null)
    private var request: Start? = null
    private data class Start(val mode: String, val id: Long, val key: String?)

    private var envelope by mutableStateOf<Draft?>(null)
    private var observer: Job? = null
    var fields by mutableStateOf<DraftFields?>(null)
        private set
    val current: Draft? get() = envelope?.let { fields?.read(it) }
    var mode by mutableStateOf("new")
        private set
    var progress by mutableIntStateOf(0)
        private set
    var error by mutableIntStateOf(0)
        private set
    var configure by mutableStateOf(false)
        private set
    var rows by mutableStateOf<List<DraftRow>?>(null)
        private set
    var draftSelection by mutableStateOf<Map<String, String>>(emptyMap())
        private set
    val selectingDrafts get() = draftSelection.isNotEmpty()
    var listFailed by mutableStateOf(false)
        private set
    var pending by mutableStateOf<List<PendingSubmission>>(emptyList())
        private set
    var selected by mutableStateOf<PendingSubmission?>(null)
        private set
    var verified by mutableStateOf<Boolean?>(null)
        private set
    val busy get() = progress != 0
    val paused get() = if (senderID == model.account?.id) model.mode == SyncMode.PAUSED
        else BackgroundSync.mode(app, checkNotNull(senderID)) == SyncMode.PAUSED
    val hasServerFolder get() = if (senderID != model.account?.id) editorHasDrafts else model.snapshot?.folders?.any { it.local == DRAFTS } == true
    val dirty get() = current != (persisted ?: original)
    val saved get() = persisted != null
    val serverDraft get() = mode == "draft"
    var sender by mutableStateOf("")
        private set
    val addressChanged get() = !sender.equals(current?.from, ignoreCase = true)

    fun reset() {
        listing?.cancel()
        syncTimer?.cancel()
        timer?.cancel()
        clearDraftSelection()
        rows = null
        pending = emptyList()
        selected = null
        request = null
        configure = false
        closeEditor()
    }

    fun refreshList(query: String, debounce: Boolean = false) {
        listing?.cancel()
        val account = model.account ?: return
        val drafts = model.folder == DRAFTS
        val target = model.mailbox
        listing = scope.launch {
            if (debounce) delay(140)
            try {
                val (outbox, result) = withContext(Dispatchers.IO) {
                    target.pendingSubmissions().decodeRows(::PendingSubmission) to
                        if (drafts) target.draftList(query).decodeRows(::DraftRow) else null
                }
                if (model.account != account) return@launch
                pending = outbox
                rows = result
                if (selectingDrafts) {
                    draftSelection = result.orEmpty()
                        .filter { !it.pending && draftSelection[it.key] == it.revision }
                        .associate { it.key to it.revision }
                }
                listFailed = false
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                listFailed = true
            }
        }
    }

    fun retryList() = refreshList(model.query)

    private suspend fun credentials(profile: Account = checkNotNull(editorAccount ?: model.account)): Credentials {
        return withContext(profileIO) { checkNotNull(store.load(profile.id)).also { check(it.account == profile) } }
    }

    private fun message(id: Int) = Toast.makeText(app.localized(), id, Toast.LENGTH_LONG).show()

    private fun runAction(label: Int, action: suspend () -> Unit) {
        if (busy || model.screen != Screen.MAIL || BuildConfig.DEMO) return
        progress = label
        error = 0
        scope.launch {
            try {
                action()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = writeError(e)
                if (current == null && selected == null) message(error)
            } finally {
                progress = 0
            }
        }
    }

    fun begin(kind: String, id: Long = 0L, key: String? = null) {
        if (current != null || model.account == null) return
        runAction(R.string.out_opening) {
            val outgoing = credentials().outgoing
            if (!outgoing.ready || outgoing.address.isBlank()) {
                request = Start(kind, id, key)
                configure = true
                return@runAction
            }
            withEditor(box) {
                val (draft, version) = withContext(Dispatchers.IO) {
                    Draft.decode(if (key != null) box.openDraft(key)
                        else box.composeLocalizedMessage(kind, id, outgoing.address, app.mailLocale().language))
                }
                val signature = outgoing.automaticSignature()
                val initial = if (key == null && signature.text.isNotEmpty()) {
                    val body = SignatureText(draft.body).withSender(SignatureText(""), signature)
                    draft.copy(body = body.text, html = body.messageHtml())
                } else draft
                mode = kind
                bind(initial, outgoing, version, signature)
            }
        }
    }

    private fun bind(initial: Draft, outgoing: Outgoing, version: String, signature: SignatureText?) {
        observer?.cancel()
        original = initial
        sender = outgoing.address
        persisted = initial.takeIf { version.isNotEmpty() || serverDraft }
        revision = version
        automatic = signature
        BackgroundSync.editingKey = initial.key
        val inputs = DraftFields(initial, RecipientLookup(box, outgoing.address), outgoing.signature.trim())
        fields = inputs
        envelope = initial
        observer = scope.launch(start = CoroutineStart.UNDISPATCHED) {
            snapshotFlow { inputs.read(initial) }.drop(1).collect { changed() }
        }
    }

    fun changeSender(profile: Account) = runAction(R.string.out_opening) {
        if (mode != "new" || profile !in senderProfiles || profile.id == senderID) return@runAction
        val outgoing = credentials(profile).outgoing
        if (!outgoing.ready) {
            error = R.string.out_sender_unavailable
            return@runAction
        }
        timer?.cancel()
        syncTimer?.cancel()
        try {
            switchSender(profile, outgoing)
        } catch (e: Exception) {
            if (e is CancellationException) throw e
            if (dirty) scheduleSave() else if (saved) scheduleSync()
            throw e
        }
    }

    private suspend fun switchSender(profile: Account, outgoing: Outgoing) {
        saveLock.withLock {
            val old = current ?: return@withLock
            val source = box
            val oldID = checkNotNull(senderID)
            val wasSaved = saved
            val saveCopy = wasSaved || dirty
            val target = withContext(profileIO) { Bridge.existingAccount(app.filesDir.absolutePath, profile.id) }
            withEditor(target) {
                val signature = outgoing.automaticSignature()
                val input = checkNotNull(fields).editor.value
                val body = input.withSender(automatic, signature)
                val language = app.mailLocale().language
                val (next, version, hasFolder) = withContext(Dispatchers.IO) {
                    val hasFolder = target.snapshot()?.folders?.any { it.local == DRAFTS } == true
                    val (blank, _) = Draft.decode(target.composeLocalizedMessage("new", 0L, outgoing.address, language))
                    val files = old.files.map { file ->
                        AttachmentStream(source.openDraftAttachment(file.token, file.size), file.size).use {
                            uploadFile(target, file.name, file.size, it)
                        }
                    }
                    val next = old.copy(key = blank.key, from = outgoing.address, body = body.text,
                        html = body.messageHtml(), files = files)
                    // A new key is unique to this profile. Retire the exact autosave
                    // only after its replacement is durable, never a reopened draft.
                    val version = when {
                        wasSaved -> source.moveAutosave(target, old.key, revision, next.encode(""))
                        saveCopy -> target.saveDraft(next.encode(""))
                        else -> ""
                    }
                    Triple(next, version, hasFolder)
                }
                editorAccount = profile
                editorBox = target
                editorHasDrafts = hasFolder
                bind(next, outgoing, version, signature.takeUnless { body === input })
                movedAutosave = saveCopy
                if (wasSaved) requestSync(oldID)
                if (saveCopy) scheduleSync()
            }
        }
    }

    fun settingsClosed() {
        configure = false
        val previous = request ?: return
        request = null
        scope.launch {
            val ready = runCatching { credentials().outgoing.ready }.getOrDefault(false)
            if (ready) begin(previous.mode, previous.id, previous.key)
        }
    }

    internal fun preview(file: DraftFile): AttachmentStream {
        check(envelope?.files?.contains(file) == true)
        return AttachmentStream(box.openDraftAttachment(file.token, file.size), file.size)
    }

    fun edit(value: Draft) {
        if (busy || current?.key != value.key) return
        envelope = value
        changed()
    }

    private fun changed() {
        if (busy || current == null) return
        error = 0
        scheduleSave()
    }

    private fun scheduleSave() {
        timer?.cancel()
        syncTimer?.cancel()
        timer = scope.launch {
            delay(550)
            flush()
        }
    }

    // Cancelling a debounce timer must never cancel a native write after it
    // committed. Re-read the current revision inside the serial section.
    private suspend fun save(force: Boolean = false) = saveLock.withLock {
        val draft = current ?: return@withLock
        if (!dirty && !force) return@withLock
        val expected = revision
        val next = withContext(Dispatchers.IO) { box.saveDraft(draft.encode(expected)) }
        revision = next
        persisted = draft
    }

    fun flush() {
        if (!dirty || busy || current == null) return
        scope.launch {
            try {
                save()
                if (!dirty && !busy && current != null) scheduleSync()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                error = writeError(e)
            }
        }
    }

    private fun scheduleSync(now: Boolean = false) {
        syncTimer?.cancel()
        val id = senderID ?: return
        if (paused) return
        if (now) requestSync(id) else syncTimer = scope.launch {
            delay(4000)
            requestSync(id)
        }
    }

    private fun requestSync(id: String) {
        scope.launch {
            BackgroundSync.transfers.first { it[id]?.running != true }
            if (senderProfiles.none { it.id == id }) return@launch
            when (BackgroundSync.mode(app, id)) {
                SyncMode.ENABLED -> BackgroundSync.start(app, id)
                SyncMode.MANUAL -> if (model.account?.id == id) model.refresh()
                SyncMode.PAUSED -> Unit
            }
        }
    }

    private fun closeEditor() {
        releaseParts()
        timer?.cancel()
        observer?.cancel()
        editorAccount = null
        editorBox = null
        automatic = null
        movedAutosave = false
        envelope = null
        fields = null
        sender = ""
        original = null
        persisted = null
        revision = ""
        error = 0
        BackgroundSync.editingKey = ""
    }

    fun leave(explicit: Boolean = false) = runAction(R.string.out_saving) {
        val draft = current ?: return@runAction
        val changed = movedAutosave || dirty || persisted != null && persisted != original
        val saveRequested = explicit && (draft.to.isNotBlank() || draft.cc.isNotBlank() ||
            draft.body.isNotBlank() || draft.subject.isNotBlank() || draft.files.isNotEmpty())
        save(saveRequested && !serverDraft)
        val savedChanges = changed || saveRequested
        if (savedChanges) scheduleSync(true)
        closeEditor()
        if (savedChanges) {
            message(R.string.out_saved)
            model.reload()
        }
    }

    fun toggleDraft(row: DraftRow) {
        if (busy || row.pending) return
        draftSelection = if (draftSelection[row.key] == row.revision) draftSelection - row.key
            else draftSelection + (row.key to row.revision)
    }

    fun selectAllDrafts() {
        draftSelection = rows.orEmpty().filterNot { it.pending }.associate { it.key to it.revision }
    }

    fun clearDraftSelection() { draftSelection = emptyMap() }

    fun deleteSelectedDrafts(confirmed: Map<String, String>) = runAction(R.string.out_deleting) {
        if (confirmed.isEmpty() || confirmed != draftSelection || model.folder != DRAFTS) {
            error("draft_changed")
        }
        val target = box
        try {
            saveLock.withLock {
                withContext(Dispatchers.IO) {
                    target.deleteDrafts(JSONObject(confirmed).toString().encodeToByteArray())
                }
            }
            clearDraftSelection()
        } finally {
            model.reload()
        }
        scheduleSync(true)
    }

    fun discard() = runAction(R.string.out_deleting) {
        val draft = current ?: return@runAction
        saveLock.withLock {
            if (serverDraft || persisted != null) {
                withContext(Dispatchers.IO) { box.deleteDraft(draft.key, revision) }
            }
        }
        scheduleSync(true)
        closeEditor()
        model.reload()
    }

    fun attach(uris: List<Uri>) = runAction(R.string.out_importing) {
        val draft = current ?: return@runAction
        val files = withContext(Dispatchers.IO) {
            try {
                val result = draft.files.toMutableList()
                var total = result.sumOf { it.size }
                for (uri in uris.distinct()) {
                    if (result.size >= 64) throw IllegalArgumentException("too_large")
                    val item = importFile(uri, MAX_FILES_BYTES - total)
                    if (result.any { it.token == item.token }) throw IllegalArgumentException("duplicate")
                    result += item
                    total += item.size
                }
                result
            } catch (e: Exception) {
                if (e.message in listOf("too_large", "duplicate")) throw e
                throw IllegalStateException("attachment")
            }
        }
        envelope = draft.copy(files = files)
        save()
        scheduleSync()
    }

    private fun importFile(uri: Uri, available: Long): DraftFile {
        require(uri.scheme == "content")
        val resolver = app.contentResolver
        val name = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
            if (it.moveToFirst()) it.getString(0) else null
        } ?: app.localized().getString(R.string.out_attachment)
        return checkNotNull(resolver.openInputStream(uri)).use { uploadFile(box, name, available, it) }
    }

    private fun uploadFile(target: Mailbox, name: String, available: Long, stream: java.io.InputStream): DraftFile {
        val upload = target.beginUpload(name)
        try {
            val buffer = ByteArray(128 * 1024)
            var remaining = available
            while (true) {
                val n = stream.read(buffer)
                if (n == -1) break
                if (n <= 0) throw IllegalStateException("attachment")
                remaining -= n
                if (remaining < 0) throw IllegalArgumentException("too_large")
                upload.writeChunk(if (n == buffer.size) buffer else buffer.copyOf(n))
            }
            return DraftFile(JSONObject(upload.finish().decodeToString()))
        } finally {
            upload.close()
        }
    }

    private suspend fun exclusive(action: suspend () -> Unit) {
        if (!BackgroundSync.beginConfiguration(checkNotNull(senderID))) throw IllegalStateException("busy")
        try {
            action()
        } finally {
            BackgroundSync.endConfiguration()
        }
    }

    // Only a confirmed tap can reach SMTP. A timeout after DATA is resolved
    // separately, never by retrying the submission in background sync.
    fun send() = runAction(R.string.out_sending) {
        val draft = current ?: return@runAction
        timer?.cancel()
        syncTimer?.cancel()
        if (draft.to.isBlank()) throw IllegalArgumentException("recipients")
        if (draft.subject.isBlank()) throw IllegalArgumentException("subject")
        val profile = checkNotNull(editorAccount ?: model.account)
        val target = box
        if (!BackgroundSync.beginSubmission(profile.id)) throw IllegalStateException("busy")
        try {
            val credentials = credentials(profile)
            val out = credentials.outgoing
            if (!out.ready || !out.address.equals(draft.from, true)) throw IllegalStateException("invalid")
            save(force = true)
            val approved = revision
            withContext(Dispatchers.IO) {
                target.sendWithSettings(draft.key, approved, out.host, out.port.toLong(),
                    credentials.smtpLogin, credentials.smtpPassword, out.security,
                    profile.host, profile.port.toLong(), profile.login, credentials.password)
            }
        } catch (e: Exception) {
            if (e.message != "uncertain" && e.message != "sent_cleanup" && e.message != "pending") throw e
            closeEditor()
            model.back()
            model.reload()
            val context = app.localized()
            Toast.makeText(context, context.getString(R.string.out_profile_result,
                profile.title, context.getString(writeError(e))), Toast.LENGTH_LONG).show()
            return@runAction
        } finally {
            BackgroundSync.endSubmission(profile.id)
        }
        val result = if (paused) R.string.out_sent_paused else R.string.out_sent
        scheduleSync(true)
        closeEditor()
        model.back()
        model.reload()
        message(result)
    }

    // After an account switch the regular outbox refresh may still be running.
    fun inspectDraft(key: String) = runAction(R.string.out_opening) {
        val target = box
        selected = withContext(Dispatchers.IO) {
            target.pendingSubmissions().decodeRows(::PendingSubmission).single { it.key == key }
        }
        verified = null
    }

    fun inspect(value: PendingSubmission?) {
        if (busy) return
        selected = value
        verified = null
        error = 0
    }

    fun checkSubmission() = runAction(R.string.out_checking) {
        val item = selected ?: return@runAction
        val credentials = credentials()
        val profile = credentials.account
        exclusive {
            verified = withContext(Dispatchers.IO) {
                box.checkSubmission(item.token, profile.host, profile.port.toLong(), profile.login, credentials.password)
            }
        }
    }

    fun resolve(sent: Boolean) = runAction(R.string.out_saving) {
        val item = selected ?: return@runAction
        exclusive {
            withContext(Dispatchers.IO) { box.resolveSubmission(item.token, sent) }
        }
        selected = null
        verified = null
        model.reload()
        if (sent) scheduleSync(true)
    }
}
