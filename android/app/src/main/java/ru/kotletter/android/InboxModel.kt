package ru.kotletter.android

import android.app.Application
import android.widget.Toast
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import bridge.Bridge
import bridge.Mailbox
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject

enum class Filter(val label: Int) {
    ALL(R.string.all), UNREAD(R.string.unread), IMPORTANT(R.string.important)
}

data class Letter(
    val id: Long,
    val sender: String,
    val address: String,
    val subject: String,
    val body: String,
    val date: Long,
    val seen: Boolean,
    val important: Boolean,
    val html: String = "",
    val blockedImages: Boolean = false,
    val headersOnly: Boolean = false,
    val attachments: List<MailFile> = emptyList(),
    val pendingMove: String = "",
    val localFolder: String = "",
    val to: String = "",
    val fromSent: Boolean = false,
    val count: Int = 1,
    val members: List<Long> = listOf(id),
    val messageID: String = "",
    val parentID: String = "",
    val attachmentCount: Int = 0,
)

internal fun JSONObject.letter() = Letter(
    id = getLong("ID"),
    sender = getString("Sender").ifBlank { getString("Address") },
    address = getString("Address"),
    subject = getString("Subject"),
    body = getString("Body").ifBlank { optString("Warning") },
    date = getLong("Date"),
    seen = getBoolean("Seen"),
    important = getBoolean("Flagged"),
    html = optString("HTML"),
    blockedImages = optBoolean("ExternalImages"),
    headersOnly = optBoolean("NeedsDownload"),
    pendingMove = optString("Pending"),
    localFolder = optString("LocalFolder"),
    to = optString("To"),
    fromSent = optBoolean("FromSent"),
    count = optInt("Count", 1).coerceAtLeast(1),
    members = optJSONArray("Members")?.let { ids -> List(ids.length()) { ids.getLong(it) } }
        ?: listOf(getLong("ID")),
    messageID = optString("MessageID"),
    parentID = optString("ParentID"),
    attachmentCount = optInt("AttachmentCount"),
    attachments = if (BuildConfig.DEMO) emptyList() else mailFiles(),
)

data class Inbox(
    val folder: String,
    val letters: List<Letter>,
    val unread: Int,
    val query: String,
    val filter: Filter,
    val end: Int,
    val total: Int,
    val grouped: Boolean,
    val mailCount: Int,
    val pageSize: Int,
) {
    // A final, short SQLite page may grow during import. Read that page again
    // before advancing to the next offset so its new rows cannot be skipped.
    val nextPage: Int get() = end / pageSize + 1
    fun hasMore(committed: Int): Boolean {
        // Total counts rows (conversations). The import counter counts messages.
        return end in 1 until total || (!grouped && filter == Filter.ALL && query.isBlank() &&
            committed > mailCount && end > 0)
    }
}

private fun Mailbox.load(folder: String, query: String, filter: Filter, grouped: Boolean, pageSize: Int, page: Int = 1, window: Int = pageSize): Inbox {
    val raw = if (BuildConfig.DEMO) inbox(query, filter == Filter.UNREAD, filter == Filter.IMPORTANT)
        else sizedFolderPage(folder, query, filter == Filter.UNREAD, filter == Filter.IMPORTANT,
            page.toLong(), window.toLong(), grouped)
    val result = JSONObject(raw.decodeToString())
    val data = result.getJSONObject("page")
    val items = data.getJSONArray("items")
    val letters = List(items.length()) { items.getJSONObject(it).letter() }
    val unread = result.getJSONObject("counts").getJSONObject("unread").optInt(folder)
    val end = (page - 1) * pageSize + letters.size
    val total = data.getInt("total")
    return Inbox(folder, letters, unread, query, filter, end, total, grouped, data.optInt("mailCount", total), pageSize)
}

internal enum class Screen { STARTING, SIGN_IN, MAIL, LOCKED }

internal data class ProfileCheckNotice(val address: String, val message: Int)

// The core opens a separate SQLite WAL connection per command. Cached mail
// remains readable while the network worker is waiting for IMAP.
private val reads = Dispatchers.IO.limitedParallelism(1)

class InboxModel(app: Application) : AndroidViewModel(app) {
    internal val updates = AppUpdates(app, viewModelScope)
    internal val deviceSettings = DeviceSettings(app)
    internal val transfer = ImportLifecycle(
        viewModelScope, profileIO, BackgroundSync::beginImport, BackgroundSync::endConfiguration,
        deviceSettings::reload, BackgroundSync::credentialsChanged,
        notifications = { id, enabled ->
            if (!enabled) MailNotifications.forget(app, id)
            else if (!MailNotifications.enabled(app, id)) MailNotifications.subscribe(app, id)
        },
        updateInterval = { BackgroundSync.updateInterval(app) },
    )
    private val appContext = app
    private var comparison: Job? = null
    private var flagRefresh: Job? = null
    private var changesDuringSync = false
    private val files = app.filesDir.absolutePath
    private val store = AccountStore(app)
    internal lateinit var mailbox: Mailbox
        private set
    internal val writer = MailWriter(this, app, store)
    internal val actions = MailActions(this)
    internal val find = MailSearch(this, files, viewModelScope)
    internal var profiles by mutableStateOf<List<Account>>(emptyList())
        private set
    internal var macTransferAction by mutableStateOf<MacTransferAction?>(null)

    internal fun finishMacTransfer() {
        macTransferAction = null
        transfer.reset()
        folderHistory = emptyList()
        resetMail()
        restore()
    }
    internal var checkingProfile by mutableStateOf<String?>(null)
        private set
    internal var profileCheck by mutableStateOf<ProfileCheckNotice?>(null)
        private set
    internal fun dismissProfileCheck() { profileCheck = null }
    internal val profileBusy get() = transferring || navigationBusy
    internal val navigationBusy get() = checking || checkingProfile != null || settingsBusy
    internal val settingsBusy get() = checkingFolders ||
        editing || writer.busy || writer.current != null || mapping != null

    private var request: Job? = null

    internal var screen by mutableStateOf(Screen.STARTING)
        private set
    internal var account by mutableStateOf<Account?>(null)
        private set
    private val checking get() = mode == SyncMode.MANUAL && (transferring || requests.pageOnly(account?.id))
    private var transferring by mutableStateOf(false)
    var loadingNext by mutableStateOf(false)
        private set
    var pageFailed by mutableStateOf(false)
        private set
    internal var mode by mutableStateOf(SyncMode.MANUAL)
        private set
    var stopping by mutableStateOf(false)
        private set
    var loadingLarge by mutableStateOf(false)
        private set
    internal var initialDownload by mutableStateOf(false)
        private set
    val syncing get() = transferring
    private var requests by mutableStateOf(SyncQueue())
    internal val waitingForSync get() = !syncing && requests.waiting(account?.id)
    internal val canRefresh get() = !syncing && !waitingForSync && mode != SyncMode.PAUSED
    val committed: Int get() {
        val current = snapshot ?: return 0
        return if (current.folders.size > 1 || folder != INBOX) localFolders[folder]?.loaded ?: 0
        else progress?.loaded?.takeIf { syncing && it >= 0 } ?: localFolders[folder]?.loaded ?: current.loaded
    }
    var comparing by mutableStateOf(false)
        private set
    var comparisonFailed by mutableStateOf(false)
        private set
    internal var snapshot by mutableStateOf<InboxSnapshot?>(null)
        private set
    internal val localFolders by derivedStateOf { snapshot?.folders.orEmpty().localFolders() }
    internal var progress by mutableStateOf<SyncProgress?>(null)
        private set
    var problem by mutableStateOf<Int?>(null)
        private set

    var inbox by mutableStateOf<Inbox?>(null)
        private set
    var opened by mutableStateOf<Letter?>(null)
        private set
    internal var grouped by mutableStateOf(!BuildConfig.DEMO && app.groupConversations())
        private set
    internal var conversation by mutableStateOf<List<Letter>>(emptyList())
        private set
    internal val actionFolder get() = opened?.localFolder?.takeIf(String::isNotBlank) ?: folder
    var query by mutableStateOf("")
        private set
    var filter by mutableStateOf(Filter.ALL)
        private set
    var failed by mutableStateOf(false)
        private set
    var editing by mutableStateOf(false)
        private set

    init {
        viewModelScope.launch {
            notificationReads.collect { id ->
                if (account?.id == id && screen == Screen.MAIL) {
                    reload()
                    refreshOpenedFlags()
                    if (syncing) changesDuringSync = true
                } else find.changed(id)
            }
        }
        viewModelScope.launch { BackgroundSync.queue.collect { requests = it } }
        viewModelScope.launch {
            var previous = emptyMap<String, Transfer>()
            BackgroundSync.transfers.collect { states ->
                // Updates from one mailbox must not replay the other mailbox's
                // completion (including draft retries and flag reconciliation).
                for ((id, state) in states) {
                    if (previous[id] === state) continue
                    if (id == account?.id) applyTransfer(state)
                    else if (!state.running) find.changed(id)
                }
                previous = states
            }
        }
        restore()
    }

    private fun applyTransfer(state: Transfer) {
        transferring = state.running
        initialDownload = state.initial
        loadingLarge = state.large
        stopping = state.stopping
        progress = state.progress
        problem = state.error
        if (state.running) {
            comparison?.cancel()
            comparing = false
            state.snapshot?.let { updated ->
                val before = localFolders[folder]?.loaded ?: 0
                snapshot = updated
                if (before == 0 && committed > 0 && query.isEmpty() && !editing) reload()
            }
        } else {
            state.snapshot?.let {
                snapshot = it
                if (state.error == null && !state.stopping && folder != DRAFTS && folder !in localFolders &&
                    INBOX in localFolders && !editing) {
                    actions.clear()
                    opened = null
                    query = ""
                    folder = INBOX
                    filter = Filter.ALL
                    inbox = null
                }
            }
            reload()
            refreshOpenedFlags()
            val retry = changesDuringSync
            changesDuringSync = false
            if (!state.stopping && state.error == null && (snapshot?.pendingFlags ?: 0) > 0 &&
                mode != SyncMode.PAUSED && !editing) {
                if (retry) scheduleFlags() else problem = R.string.marks_not_confirmed
            }
        }
    }

    fun compare() {
        if (syncing || comparing || screen != Screen.MAIL || snapshot?.headers?.let { it >= 0 } == true) return
        comparing = true
        comparisonFailed = false
        comparison = viewModelScope.launch {
            val full = withContext(reads) { mailbox.snapshot(details = true) }
            if (full != null) {
                val localOnly = snapshot?.folders.orEmpty().filter { it.remote.isEmpty() }
                val hidden = snapshot?.folders.orEmpty().filter { it.hidden }.map { it.remote }.toSet()
                snapshot = full.copy(folders = full.folders.filter { it.remote.isNotEmpty() }
                    .map { if (it.remote in hidden) it.copy(hidden = true) else it } + localOnly)
            } else comparisonFailed = true
            comparing = false
        }
    }

    fun restore() {
        screen = Screen.STARTING
        problem = null
        viewModelScope.launch {
            try {
                val saved = withContext(profileIO) { if (BuildConfig.DEMO) null else store.restore() }
                if (!BuildConfig.DEMO) grouped = appContext.groupConversations()
                profiles = if (saved == null) emptyList() else withContext(profileIO) { store.profiles() }
                if (!BuildConfig.DEMO && saved == null) {
                    screen = Screen.SIGN_IN
                    return@launch
                }
                mailbox = withContext(profileIO) {
                    if (saved == null) Bridge.openDemo(files) else Bridge.openAccount(files, saved.id)
                }
                account = saved
                if (saved != null) snapshot = withContext(reads) { mailbox.snapshot() }
                screen = Screen.MAIL
                reload()
                if (saved != null) {
                    mode = BackgroundSync.mode(appContext, saved.id)
                    val running = BackgroundSync.transfers.value[saved.id]?.takeIf { it.running }
                    if (running != null) applyTransfer(running)
                    else if (mode != SyncMode.PAUSED) refresh()
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                screen = Screen.LOCKED
            }
        }
    }

    private val setup = app.getSharedPreferences("folder_setup", Application.MODE_PRIVATE)
    private var discovery: Job? = null
    // New credentials live only for the current check and confirmation. Existing
    // profiles always decrypt the stored record just for a network operation.
    private var pendingCredentials: Credentials? = null
    internal var mapping by mutableStateOf<List<FolderMapping>?>(null)
        private set
    var checkingFolders by mutableStateOf(false)
        private set
    var folder by mutableStateOf(INBOX)
        private set

    // IDLE watches INBOX. A server rule may deliver into a different folder
    // without notifying that connection. Only an explicit visit checks mail.
    internal suspend fun foldersFor(profile: Account): Map<String, LocalFolder>? = withContext(reads) {
        try {
            Bridge.existingAccount(files, profile.id).snapshot()?.folders?.localFolders()
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            null
        }
    }

    private data class FolderVisit(val profileID: String, val path: String, val filter: Filter)
    private var folderHistory by mutableStateOf<List<FolderVisit>>(emptyList())
    internal val canGoBackFolder get() = account != null && (folderHistory.isNotEmpty() || folder != INBOX)

    internal fun backFolder() {
        val current = account ?: return
        if (navigationBusy) return
        while (folderHistory.isNotEmpty()) {
            val previous = folderHistory.last()
            folderHistory = folderHistory.dropLast(1)
            val profile = profiles.firstOrNull { it.id == previous.profileID } ?: continue
            if (profile != current) {
                switchAccount(profile, previous.path, false, ::refreshOnVisit, initialFilter = previous.filter)
                return
            }
            if (previous.path == folder || previous.path != DRAFTS && previous.path !in localFolders) continue
            selectFolder(previous.path, previous.filter)
            refreshOnVisit()
            return
        }
        if (folder != INBOX) {
            selectFolder(INBOX)
            refreshOnVisit()
        }
    }

    internal fun browseFolder(profile: Account, local: String, close: () -> Unit) {
        val previous = FolderVisit(account?.id ?: return, folder, filter)
        fun openedFolder() {
            if (previous.profileID != profile.id || previous.path != local) {
                folderHistory = (folderHistory + previous).takeLast(32)
            }
            close()
            refreshOnVisit()
        }
        if (profile != account) {
            switchAccount(profile, local, false, ::openedFolder)
            return
        }
        selectFolder(local)
        if (local != folder) return
        openedFolder()
    }

    private fun refreshOnVisit() {
        val id = account?.id ?: return
        if (mode != SyncMode.ENABLED || syncing) return
        val last = BackgroundSync.checks.value[id]
        if (last == null || android.os.SystemClock.elapsedRealtime() - last.time >= 30_000L) refresh()
    }

    fun selectFolder(local: String, initialFilter: Filter = Filter.ALL) {
        if (checkingFolders || (local != DRAFTS && local !in localFolders)) return
        if (folder == local) return
        actions.clear()
        folder = local
        opened = null
        inbox = null
        query = ""
        filter = initialFilter
        reload(mailChanged = false)
    }

    internal fun connect(credentials: Credentials) {
        if (BuildConfig.DEMO || settingsBusy || screen !in listOf(Screen.SIGN_IN, Screen.MAIL)) return
        if (profiles.any { it.sameMailbox(credentials.account) }) {
            problem = R.string.profiles_duplicate
            return
        }
        discover(credentials)
    }

    internal fun reorderProfiles(ids: List<String>) {
        if (settingsBusy || ids == profiles.map { it.id }) return
        editing = true
        viewModelScope.launch {
            try {
                profiles = withContext(profileIO) { store.reorder(ids) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                Toast.makeText(appContext.localized(), R.string.profile_order_error, Toast.LENGTH_LONG).show()
            } finally {
                editing = false
            }
        }
    }

    internal fun profileUpdated(profile: Account) {
        if (profile.id == account?.id) account = profile
        profiles = profiles.map { if (it.id == profile.id) profile else it }
        dismissProfileCheck()
        problem = null
    }

    internal fun checkProfile(profile: Account) {
        if (settingsBusy || checkingProfile != null || BackgroundSync.running(profile.id) || profile !in profiles) return
        profileCheck = ProfileCheckNotice(profile.address, R.string.mac_checking)
        checkingProfile = profile.id
        problem = null
        viewModelScope.launch {
            try {
                val item = withContext(profileIO) { checkNotNull(store.load(profile.id)) }
                check(item.account == profile)
                withContext(Dispatchers.IO) {
                    Bridge.checkFolders(profile.host, profile.port.toLong(), profile.login, item.password)
                    val smtp = item.outgoing
                    if (!smtp.ready) throw IllegalStateException("missing_smtp")
                    Bridge.checkSMTPWithSecurity(smtp.host, smtp.port.toLong(), item.smtpLogin,
                        item.smtpPassword, smtp.security)
                }
                profileCheck = profileCheck?.copy(message = R.string.profiles_verified)
            } catch (e: CancellationException) {
                dismissProfileCheck()
                throw e
            } catch (e: Exception) {
                val error = if (e.message == "missing_smtp") R.string.settings_no_smtp else syncError(e)
                profileCheck = error?.let { profileCheck?.copy(message = it) }
            } finally {
                checkingProfile = null
            }
        }
    }

    private fun resetMail() {
        dismissFolderTask()
        dismissCleanup()
        conversation = emptyList()
        comparison?.cancel()
        comparing = false
        comparisonFailed = false
        request?.cancel()
        flagRefresh?.cancel()
        changesDuringSync = false
        writer.reset()
        actions.clear()
        dismissProfileCheck()
        folder = INBOX
        inbox = null
        back()
        snapshot = null
        progress = null
        query = ""
        filter = Filter.ALL
        loadingNext = false
        pageFailed = false
        failed = false
        loadingLarge = false
        stopping = false
        problem = null
    }

    internal fun activate(profile: Account, refreshMail: Boolean = true, done: () -> Unit = {}) =
        switchAccount(profile, null, refreshMail, done)

    private fun switchAccount(profile: Account, destination: String?, refreshMail: Boolean, done: () -> Unit,
                              notification: Boolean = false, initialFilter: Filter = Filter.ALL) {
        // Browsing a cached mailbox needs no network writer reservation.
        val browsing = destination != null || notification
        if (navigationBusy || (!browsing && transferring) || screen != Screen.MAIL || profile !in profiles) return
        if (profile == account) {
            done()
            return
        }
        if (!browsing && !BackgroundSync.beginConfiguration()) {
            Toast.makeText(appContext.localized(), R.string.mapping_busy, Toast.LENGTH_SHORT).show()
            return
        }
        editing = true
        viewModelScope.launch {
            try {
                val target = withContext(profileIO) {
                    if (browsing) Bridge.existingAccount(files, profile.id) else Bridge.openAccount(files, profile.id)
                }
                val local = withContext(reads) { target.snapshot() }
                if (destination != null && destination != DRAFTS &&
                    local?.folders?.none { it.local == destination } != false) {
                    problem = R.string.folders_changed
                    return@launch
                }
                val saved = withContext(profileIO) { store.activate(profile.id) }
                resetMail()
                mailbox = target
                account = saved
                snapshot = local
                mode = BackgroundSync.mode(appContext, saved.id)
                folder = destination ?: INBOX
                filter = initialFilter
                transferring = false
                // Bind the progress indicator only to this account. The service
                // owns its original profile even if the user switches repeatedly.
                val running = BackgroundSync.transfers.value[saved.id]?.takeIf { it.running }
                if (running != null) applyTransfer(running)
                reload(mailChanged = false)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                problem = R.string.storage_failure
                return@launch
            } finally {
                editing = false
                if (!browsing) BackgroundSync.endConfiguration()
            }
            done()
            if (refreshMail) refresh()
        }
    }

    internal var folderTask by mutableStateOf<FolderTask?>(null)
        private set

    internal fun showFolderCommands(profile: Account, path: String, folders: Map<String, LocalFolder>) {
        if (BuildConfig.DEMO || navigationBusy || folderTask != null || cleanup != null || profile !in profiles) return
        folderTask = FolderTask(profile, path, folders)
    }

    internal fun dismissFolderTask() {
        if (folderTask?.running != true) folderTask = null
    }

    internal fun performFolderTask(task: FolderTask, value: String) {
        if (task !== folderTask || task.finished || task.running || navigationBusy || screen != Screen.MAIL ||
            BuildConfig.DEMO || task.profile !in profiles || task.command == FolderCommand.MENU) return
        val profile = task.profile
        val id = profile.id
        // Like a multi-select flag change, marking a folder read can use the
        // local seen queue while the same profile is downloading mail.
        val command = task.command
        val configure = command != FolderCommand.READ
        if (configure && !BackgroundSync.beginConfiguration(id)) {
            task.error = R.string.out_busy
            return
        }
        task.running = true
        editing = true
        problem = null
        val changes = task.changes(value)
        viewModelScope.launch {
            var committed = false
            try {
                val saved = withContext(profileIO) { checkNotNull(store.load(id)) }
                check(saved.account == profile)
                if (task.systemAlias) {
                    // System paths are protocol keys, never rename them on IMAP.
                    val renamed = profile.copy(folderNames = profile.folderNames + (task.path to value))
                    withContext(profileIO) {
                        store.update(Credentials(renamed, saved.password, saved.outgoing, saved.smtpLogin,
                            saved.smtpPassword.takeUnless { saved.samePassword }, saved.rules))
                    }
                    profileUpdated(renamed)
                } else {
                    val target = if (account?.id == id) mailbox else withContext(profileIO) {
                        Bridge.existingAccount(files, id)
                    }
                    val paths = if (changes.isEmpty()) emptyList() else task.branch
                    withContext(Dispatchers.IO) {
                        if (command == FolderCommand.DELETE) {
                            val current = target.snapshot()?.folders?.localFolders() ?: error("storage")
                            if (current.branchPaths(task.path) != task.branch ||
                                task.branch.any { current[it]?.sources != task.folders[it]?.sources } ||
                                value !in current.deletionTargets(task.path, task.mirror)) error("stale")
                        }
                        target.editFolder(profile.host, profile.port.toLong(), profile.login, saved.password,
                            command.key, task.path, value, task.mirror, JSONArray(paths).toString().encodeToByteArray())
                    }
                    committed = true
                    if (changes.isNotEmpty()) {
                        folderHistory = folderHistory.map { visit ->
                            if (visit.profileID != id) visit else visit.copy(path = changes[visit.path] ?: visit.path)
                        }
                        val next = saved.rules.remapFolders(changes, command == FolderCommand.DELETE)
                        if (next != saved.rules) saveRules(id, saved.rules, next)
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                task.error = if (committed) R.string.folder_rules_error else when (e.message) {
                    "invalid" -> R.string.folder_invalid
                    "move_target" -> R.string.ops_target_missing
                    "move_pending" -> R.string.folder_pending
                    "flags_pending" -> R.string.ops_flags_pending
                    "stale" -> R.string.folder_changed
                    "busy" -> R.string.out_busy
                    "authentication", "tls", "timeout", "network", "storage" -> syncError(e)
                    else -> R.string.profiles_folder_error
                }
            } finally {
                try {
                    if (!task.systemAlias) {
                        // A remote operation may have committed before the connection closed.
                        if (account?.id == id) {
                            val box = mailbox
                            val updated = withContext(reads) { box.snapshot() }
                            if (account?.id == id && updated != null) {
                                snapshot = updated
                                actions.clear()
                                val next = if (committed) changes[folder] ?: folder else folder
                                if (next != folder || folder != DRAFTS && folder !in localFolders) {
                                    folder = next.takeIf { it in localFolders } ?: INBOX
                                    query = ""
                                    inbox = null
                                    filter = Filter.ALL
                                }
                                reload()
                            }
                        } else find.changed(id)
                    }
                } finally {
                    if (configure) BackgroundSync.endConfiguration()
                    editing = false
                    task.running = false
                    task.finished = true
                }
            }
            if (committed && (task.mirror || command == FolderCommand.READ) &&
                BackgroundSync.mode(appContext, id) == SyncMode.ENABLED) {
                if (command == FolderCommand.READ && BackgroundSync.running(id)) {
                    val transfer = BackgroundSync.transfers.first { it[id]?.running != true }[id]
                    if (profile !in profiles || BackgroundSync.mode(appContext, id) != SyncMode.ENABLED ||
                        transfer?.snapshot?.pendingFlags == 0) return@launch
                }
                BackgroundSync.start(appContext, id, manual = true)
            }
        }
    }

    private var mappingOwner: Account? = null

    internal fun checkFolders(profile: Account) {
        if (screen != Screen.MAIL || settingsBusy || profile !in profiles ||
            checkingProfile == profile.id || BackgroundSync.running(profile.id)) return
        discover(null, profile)
    }

    internal suspend fun unselectedFolders(profile: Account): List<String> = withContext(reads) {
        try {
            val json = JSONArray(Bridge.existingAccount(files, profile.id).unselectedFolders().decodeToString())
            List(json.length()) { json.getString(it) }
        } catch (_: Exception) { emptyList() }
    }

    internal suspend fun profileSnapshot(profile: Account): InboxSnapshot? = withContext(reads) {
        Bridge.existingAccount(files, profile.id).snapshot()
    }

    private fun discover(first: Credentials?, current: Account? = null) {
        checkingFolders = true
        problem = null
        discovery = viewModelScope.launch(start = kotlinx.coroutines.CoroutineStart.LAZY) {
            try {
                val credentials = first ?: withContext(profileIO) { checkNotNull(store.load(checkNotNull(current).id)) }
                if (first == null) check(credentials.account == current)
                val existing = if (current == null) emptyList() else checkNotNull(profileSnapshot(current)).folders
                val configured = existing.size > 1 || setup.getBoolean(credentials.account.id, false)
                val found = withContext(Dispatchers.IO) { credentials.discover(existing, configured) }
                pendingCredentials = first
                mappingOwner = current
                mapping = found
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                problem = syncError(e)
            } finally {
                if (discovery == coroutineContext[Job]) checkingFolders = false
            }
        }
        discovery?.start()
    }

    fun cancelFolderCheck() {
        if (mapping != null) return
        discovery?.cancel()
        discovery = null
        checkingFolders = false
        pendingCredentials = null
    }

    fun cancelMapping() {
        if (checkingFolders) return
        pendingCredentials = null
        mappingOwner = null
        mapping = null
        problem = null
    }

    internal fun saveFolders(choices: List<FolderMapping>) {
        val original = mapping ?: return
        if (checkingFolders || BuildConfig.DEMO) return
        val cleaned = choices.map { it.copy(local = it.local.trim()) }
        if (!cleaned.validateMapping(original)) {
            problem = R.string.mapping_invalid
            return
        }
        val first = pendingCredentials
        val profile = first?.account ?: mappingOwner ?: return
        val keepOpen = first == null && profile.id != account?.id
        if (!BackgroundSync.beginConfiguration(profile.id)) {
            problem = R.string.mapping_busy
            return
        }
        checkingFolders = true
        problem = null
        if (!keepOpen) {
            comparison?.cancel()
            comparing = false
            request?.cancel()
        }
        viewModelScope.launch {
            try {
                withContext(reads) { Unit }
                val target = withContext(profileIO) {
                    if (first != null) store.begin(profile)
                    try {
                        val box = when {
                            first != null -> Bridge.openAccount(files, profile.id)
                            keepOpen -> Bridge.existingAccount(files, profile.id)
                            else -> mailbox
                        }
                        box.configureFolders(cleaned.encodeMapping())
                        if (first != null) store.save(first)
                        setup.edit { putBoolean(profile.id, true) }
                        box
                    } catch (e: Exception) {
                        if (first != null) store.restore()
                        throw e
                    }
                }
                mappingOwner = null
                if (keepOpen) {
                    mapping = null
                    find.changed(profile.id)
                    problem = BackgroundSync.start(appContext, profile.id)
                    return@launch
                }
                if (first != null) {
                    resetMail()
                    transferring = false
                    profiles = withContext(profileIO) { store.profiles() }
                }
                actions.clear()
                mailbox = target
                snapshot = withContext(reads) { target.snapshot() }
                pendingCredentials = null
                mapping = null
                account = profile
                screen = Screen.MAIL
                if (cleaned.none { it.selected && it.local == folder }) folder = INBOX
                inbox = null
                opened = null
                query = ""
                filter = Filter.ALL
                progress = null
                reload()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                problem = when (e.message) {
                    "flags_pending" -> R.string.marks_before_mapping
                    "move_pending" -> R.string.ops_wait
                    else -> R.string.mapping_save_error
                }
                return@launch
            } finally {
                checkingFolders = false
                BackgroundSync.endConfiguration()
            }
            startTransfer(large = false, manual = false)
        }
    }

    fun refreshManually() = refresh(manual = true)

    fun refresh(manual: Boolean = false) {
        if (screen != Screen.MAIL || syncing || editing || checkingFolders || mapping != null) return
        when (mode) {
            SyncMode.PAUSED -> return
            SyncMode.ENABLED -> startTransfer(false, manual)
            SyncMode.MANUAL -> if (setup.getBoolean(account?.id, false) || (snapshot?.folders?.size ?: 0) > 1) {
                startTransfer(false, manual)
            } else BackgroundSync.checkPage(appContext, account?.id ?: return, manual)
        }
    }

    fun startFull() = startTransfer(large = false, manual = true)

    fun loadLarge() {
        if (mode == SyncMode.ENABLED && (snapshot?.headers ?: 0) > 0) startTransfer(large = true, manual = true)
    }

    private fun startTransfer(large: Boolean, manual: Boolean) {
        val id = account?.id ?: return
        if (screen != Screen.MAIL || syncing || editing) return
        val failure = BackgroundSync.start(appContext, id, large, manual)
        mode = BackgroundSync.mode(appContext, id)
        if (failure != null) problem = failure
        else if (manual && BackgroundSync.queue.value.waiting(id)) problem = null
    }

    fun pause() {
        val id = account?.id ?: return
        if (mode != SyncMode.ENABLED) return
        try {
            BackgroundSync.pause(appContext, id)
            mode = SyncMode.PAUSED
            BackgroundSync.transfers.value[id]?.takeIf { it.running }?.let(::applyTransfer)
        } catch (_: Exception) { problem = R.string.storage_failure }
    }

    internal fun cancelProfileSync(id: String) {
        if (!BackgroundSync.running(id)) return
        if (id == account?.id) return cancelSync()
        try {
            if (BackgroundSync.mode(appContext, id) == SyncMode.MANUAL) BackgroundSync.cancelPage(appContext, id)
            else BackgroundSync.pause(appContext, id)
        } catch (_: Exception) { problem = R.string.storage_failure }
    }

    fun cancelSync() {
        if (mode == SyncMode.MANUAL) cancelCheck() else pause()
    }

    private fun cancelCheck() {
        if (mode == SyncMode.MANUAL) account?.let { BackgroundSync.cancelPage(appContext, it.id) }
    }

    override fun onCleared() {
        writer.releaseParts()
        pendingCredentials = null
        cancelCheck()
    }

    internal fun signOut(profile: Account?) {
        if (settingsBusy || BuildConfig.DEMO || checkingProfile != null) return
        val id = profile?.id
        if (id == null && screen != Screen.LOCKED || profile != null && profile !in profiles) return
        if (!BackgroundSync.beginConfiguration(id)) {
            problem = R.string.mapping_busy
            return
        }
        find.finish()
        val keepOpen = id != null && id != account?.id
        if (keepOpen) editing = true else {
            screen = Screen.STARTING
            folderHistory = emptyList()
            resetMail()
            account = null
            profiles = emptyList()
            mode = SyncMode.MANUAL
        }
        viewModelScope.launch {
            try {
                withContext(reads) { Unit }
                BackgroundSync.forget(appContext, id)
                SenderLogoCache.clear(appContext).join()
                withContext(profileIO) {
                    if (id == null) store.signOut() else store.remove(id)
                    setup.edit { if (id == null) clear() else { remove(id); remove("baseline.$id") } }
                }
                if (keepOpen) {
                    profiles = profiles.filterNot { it.id == id }
                    return@launch
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                screen = Screen.LOCKED
                return@launch
            } finally {
                editing = false
                BackgroundSync.endConfiguration()
            }
            restore()
        }
    }

    fun search(text: String) {
        if (text == query) return
        actions.clear()
        query = text
        reload(debounce = text.isNotEmpty())
    }

    fun select(value: Filter) {
        actions.clear()
        filter = value
        reload()
    }

    internal fun setGrouping(enabled: Boolean) {
        if (BuildConfig.DEMO || enabled == grouped || editing) return
        appContext.setGroupConversations(enabled)
        grouped = enabled
        actions.clear()
        inbox = null
        reload(mailChanged = false)
    }

    internal val pageSize get() = appContext.messagePageSize()

    fun reload(debounce: Boolean = false, mailChanged: Boolean = true) {
        if (screen != Screen.MAIL) return
        if (mailChanged) account?.let { find.changed(it.id) }
        // A superseded lookup may finish in Go, but must not publish stale rows.
        request?.cancel()
        loadingNext = false
        pageFailed = false
        val local = folder
        val text = query
        val scope = filter
        val group = grouped && scope != Filter.UNREAD && local != DRAFTS
        val size = pageSize
        // Keep the existing scroll anchor when opening an unread row triggers a
        // refresh. Never read more than the former 200-row refresh window.
        val previous = inbox?.takeIf { it.pageSize == size && it.folder == local && it.query == text &&
            it.filter == scope && it.grouped == group }
        val window = (previous?.end ?: 0).coerceIn(size, 200)
        val alignedWindow = ((window + size - 1) / size) * size
        failed = false
        if (!BuildConfig.DEMO && account != null) {
            writer.refreshList(if (local == DRAFTS) text else "", debounce)
            if (local == DRAFTS) {
                inbox = null
                return
            }
        }
        request = viewModelScope.launch {
            if (debounce) delay(120)
            try {
                inbox = withContext(reads) { mailbox.load(local, text, scope, group, size, window = alignedWindow) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                failed = true
            }
        }
    }

    fun loadNextPage() {
        val current = inbox ?: return
        if (screen != Screen.MAIL || request?.isActive == true || !current.hasMore(committed) ||
            current.folder != folder || current.filter != filter || current.query != query) return
        loadingNext = true
        pageFailed = false
        request = viewModelScope.launch {
            try {
                val next = withContext(reads) {
                    val page = mailbox.load(current.folder, current.query, current.filter, current.grouped, current.pageSize, current.nextPage)
                    check(page.end > current.end)
                    val prefix = current.letters.take((current.nextPage - 1) * current.pageSize)
                    page.copy(letters = (prefix + page.letters).distinctBy { it.id })
                }
                if (inbox === current) inbox = next
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                pageFailed = true
            } finally {
                loadingNext = false
            }
        }
    }

    internal fun attachment(id: Long, file: MailFile): AttachmentStream =
        AttachmentStream(mailbox.openAttachment(id, file.token), file.size)

    internal fun follow(request: MailRequest): Boolean {
        val profile = profiles.singleOrNull { it.id == request.profile } ?: return false
        if (!request.current(appContext)) return false
        if (editing || writer.current != null || writer.busy || writer.configure || mapping != null ||
            checkingFolders || checkingProfile != null || (profile != account && checking)) {
            Toast.makeText(appContext.localized(), R.string.mail_alert_finish, Toast.LENGTH_LONG).show()
            return false
        }
        fun show() {
            if (account != profile || !request.current(appContext)) return
            actions.clear()
            back()
            read(request.ref.id, request)
        }
        if (account == profile) show() else switchAccount(profile, null, false, ::show, notification = true)
        return true
    }

    // A message ID is only unique within its own account. Never hand an ID
    // from a merged page to the reader or an action on another mailbox.
    internal fun prepareResult(hit: SearchHit): Boolean {
        if (!find.active || editing || writer.busy || account?.id != hit.account.id ||
            hit !in find.rows || (actions.selecting && folder != hit.folder)) return false
        selectFolder(hit.folder)
        if (folder == hit.folder) return true
        problem = R.string.letter_stale
        return false
    }

    internal fun openResult(hit: SearchHit) {
        if (!find.active || editing || writer.busy || actions.selecting || hit !in find.rows) return
        val owner = profiles.singleOrNull { it.id == hit.account.id } ?: return
        val switching = account?.id != owner.id
        val revision = find.revision
        fun show() {
            if (revision != find.revision || !prepareResult(hit)) return
            if (switching) find.rememberLocation()
            hit.letter?.let {
                if (it.pendingMove.isNotEmpty()) actions.cancel(it) else open(it)
            }
            hit.draft?.let {
                if (it.pending) writer.inspectDraft(it.key) else writer.begin("draft", key = it.key)
            }
        }
        if (!switching) show()
        else if (find.scope == SearchScope.ALL) {
            if (profileBusy) problem = R.string.mapping_busy
            else activate(owner, refreshMail = false, done = ::show)
        }
    }

    private val onlyImportant get() = if (find.active) find.scope == SearchScope.FOLDER && find.filters.important
        else filter == Filter.IMPORTANT

    fun open(letter: Letter) {
        read(letter.id, null, if (onlyImportant) letter.members.toSet() else null)
    }

    private fun Mailbox.cards(id: Long, limit: Set<Long>?): List<Letter> {
        val raw = if (limit == null) threadOutline(id)
            else threadSelection(id, JSONArray(limit.toList()).toString().encodeToByteArray())
        val outline = JSONArray(raw.decodeToString())
        return List(outline.length()) { outline.getJSONObject(it).letter() }
    }

    internal fun previewThread(letter: Letter) {
        if (editing || !grouped || opened != null || actions.selecting) return
        val limit = if (onlyImportant) letter.members.toSet() else null
        val revision = find.revision
        val searching = find.active
        change {
            Change(null, false, cards(letter.id, limit), revision, searching)
        }
    }

    internal fun openMember(letter: Letter) {
        if (letter !in conversation || actions.prompt != null || editing) return
        val ids = if (onlyImportant) conversation.flatMap { it.members }.toSet() else null
        read(letter.id, null, ids)
    }

    // Keep only navigation IDs. Going back should neither retain a chain of
    // full HTML bodies nor mark a deliberately unread message as read again.
    private data class ReaderOrigin(val id: Long, val limit: Set<Long>?)
    private val senderHistory = ArrayDeque<ReaderOrigin>()
    internal var showingSender by mutableStateOf(false)
        private set

    internal fun showSender(enabled: Boolean) {
        if (opened != null && !editing) showingSender = enabled
    }

    internal fun openSenderResult(id: Long) {
        val source = opened ?: return
        if (!showingSender || editing) return
        val limit = if (onlyImportant && senderHistory.isEmpty()) {
            conversation.flatMap { it.members }.toSet().ifEmpty { setOf(source.id) }
        } else null
        read(id, null, from = ReaderOrigin(source.id, limit))
    }

    internal fun backFromReader() {
        if (senderHistory.isEmpty()) return back()
        if (editing) return
        val source = senderHistory.removeLast()
        read(source.id, null, source.limit, restoring = true)
    }

    private fun read(id: Long, request: MailRequest?, limit: Set<Long>? = null,
                     from: ReaderOrigin? = null, restoring: Boolean = false) = change(notification = request?.command) {
        val expected = if (request != null) {
            if (!request.current(appContext)) throw IllegalStateException("stale")
            JSONObject(notificationLetter(request.ref.valid, request.ref.uid, id).decodeToString()).getString("LocalFolder")
        } else null
        val full = JSONObject(openSingle(id).decodeToString()).letter()
        check(full.id == id)
        if (expected != null && (expected.isBlank() || expected != full.localFolder)) {
            throw IllegalStateException("stale")
        }
        val cards = if (grouped) cards(id, limit) else emptyList()
        // Only the expanded message is read. A collapsed preview's aggregate
        // flag must never be applied to the other messages in the thread.
        if (!BuildConfig.DEMO && !restoring && !full.seen) {
            setSeen(full.id, true)
            Change(full.copy(seen = true), modified = true, cards = cards, from = from)
        } else Change(full, modified = BuildConfig.DEMO, cards = cards, from = from, restoring = restoring)
    }

    fun toggleStar(letter: Letter) {
        val selected = opened
        change {
            setImportant(letter.id, !letter.important)
            Change(selected?.copy(important = !letter.important), modified = true)
        }
    }

    fun toggleSeen(letter: Letter) = change {
        setSeen(letter.id, !letter.seen)
        Change(if (BuildConfig.DEMO) null else letter.copy(seen = !letter.seen), modified = true)
    }

    internal suspend fun rulesFor(id: String) = withContext(profileIO) {
        checkNotNull(store.load(id)).rules
    }

    internal suspend fun saveRules(id: String, previous: MailRules, next: MailRules) = withContext(profileIO) {
        check(!BuildConfig.DEMO)
        store.updateRules(id, previous, next)
    }

    internal suspend fun applyRules(profile: Account, rules: MailRules): Long {
        check(!BuildConfig.DEMO && rules.active)
        BackgroundSync.transfers.first { states -> states.values.none { it.running } }
        if (navigationBusy || !BackgroundSync.beginConfiguration()) error("busy")
        val count: Long
        try {
            val target = withContext(profileIO) {
                check(checkNotNull(store.load(profile.id)).rules == rules)
                Bridge.existingAccount(files, profile.id)
            }
            count = withContext(reads) { target.applyRules(rules.payload(), "", byteArrayOf()) }
            if (count > 0 && account?.id == profile.id) {
                snapshot = withContext(reads) { target.snapshot() }
                actions.clear()
                reload()
            }
        } finally {
            BackgroundSync.endConfiguration()
        }
        if (count > 0 && BackgroundSync.mode(appContext, profile.id) == SyncMode.ENABLED) {
            BackgroundSync.start(appContext, profile.id)
        }
        return count
    }

    internal suspend fun suggestedSenders(batch: Batch): List<String> {
        if (BuildConfig.DEMO || batch.kind != BatchKind.MOVE || account?.id != batch.account) return emptyList()
        val box = mailbox
        val rules = rulesFor(batch.account)
        return withContext(reads) {
            val ids = JSONArray(batch.ids.toList()).toString().encodeToByteArray()
            val addresses = JSONArray(box.ruleSenders(ids, batch.target).decodeToString())
            rules.missing(List(addresses.length()) { addresses.getString(it) }, batch.target)
        }
    }

    internal var cleanup by mutableStateOf<CleanupAction?>(null)
        private set

    internal fun prepareCleanup(task: FolderTask) {
        if (BuildConfig.DEMO || navigationBusy || cleanup != null || task !== folderTask || task.running ||
            task.command != FolderCommand.MENU || !task.canClean) return
        dismissFolderTask()
        val profile = task.profile
        val path = task.path
        val action = CleanupAction(profile, path)
        cleanup = action
        action.job = viewModelScope.launch {
            try {
                if (!action.purge) awaitFolderTransfer(action)
                if (cleanup !== action) return@launch
                if (profile !in profiles) {
                    action.error = R.string.letter_stale
                    return@launch
                }
                action.plan = withContext(Dispatchers.IO) {
                    Bridge.existingAccount(files, profile.id).prepareCleanup(path)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                action.error = if (e.message == "move_target") R.string.cleanup_trash_target else R.string.ops_failed
            }
        }
    }

    private suspend fun awaitFolderTransfer(action: CleanupAction) {
        action.waiting = true
        try {
            waitForCleanup(action.profile.id, BackgroundSync.transfers, BackgroundSync.configurationBusy)
        } finally {
            action.waiting = false
        }
    }

    internal fun dismissCleanup() {
        val action = cleanup ?: return
        if (action.running) return
        cleanup = null
        // The post-commit refresh and dispatch must outlive the dialog.
        if (!action.finished) action.job?.cancel()
    }

    internal fun confirmCleanup(action: CleanupAction) {
        val plan = action.plan ?: return
        if (action !== cleanup || action.waiting || action.running || action.finished || action.error != null ||
            BuildConfig.DEMO || action.profile !in profiles || plan.count() <= 0L) return
        val id = action.profile.id
        action.job = viewModelScope.launch {
            // A check can start while the user reviews the count. Wait again
            // without expanding the confirmed selection or deferring a purge.
            if (!action.purge) awaitFolderTransfer(action)
            if (cleanup !== action) return@launch
            if (action.profile !in profiles || screen != Screen.MAIL) {
                action.error = R.string.letter_stale
                return@launch
            }
            if (navigationBusy || !BackgroundSync.beginConfiguration(id)) {
                action.error = R.string.out_busy
                return@launch
            }
            editing = true
            action.running = true
            try {
                if (!action.purge) {
                    withContext(Dispatchers.IO) { queueConfirmedMove { plan.queueToTrash() } }
                } else {
                    val saved = withContext(profileIO) { checkNotNull(store.load(id)) }
                    check(saved.account == action.profile)
                    withContext(Dispatchers.IO) {
                        plan.purgeTrash(saved.account.host, saved.account.port.toLong(), saved.account.login, saved.password)
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                action.error = when (e.message) {
                    "stale" -> R.string.letter_stale
                    "move_target" -> R.string.cleanup_trash_target
                    "flags_pending" -> R.string.ops_flags_pending
                    "move_pending" -> R.string.ops_wait
                    "busy" -> R.string.out_busy
                    "authentication", "tls", "timeout", "network" -> syncError(e)
                    else -> R.string.ops_failed
                }
            } finally {
                BackgroundSync.endConfiguration()
                editing = false
                action.running = false
                action.finished = true
            }
            // A failed purge may already have committed some UID batches.
            if (account?.id == id) {
                val target = mailbox
                val updated = withContext(reads) { target.snapshot() }
                if (account?.id == id) {
                    if (updated != null) snapshot = updated
                    actions.clear()
                    reload()
                }
            } else find.changed(id)
            if (action.error == null && !action.purge && BackgroundSync.mode(appContext, id) == SyncMode.ENABLED) {
                action.error = BackgroundSync.start(appContext, id, manual = true)
            }
        }
    }

    internal fun perform(batch: Batch, senders: List<String> = emptyList(), history: Boolean = false) {
        if (screen != Screen.MAIL || editing || checkingFolders || writer.busy || BuildConfig.DEMO) return
        if (batch.account != account?.id || batch.folder != actionFolder || batch.ids.isEmpty() ||
            (opened != null && batch.ids.singleOrNull() != opened?.id)) {
            actions.clear()
            problem = R.string.letter_stale
            return
        }
        val flags = batch.kind == BatchKind.SEEN || batch.kind == BatchKind.IMPORTANT
        if (!flags && (syncing || !BackgroundSync.beginConfiguration())) {
            problem = R.string.out_busy
            return
        }
        val target = mailbox
        editing = true
        problem = null
        comparison?.cancel()
        comparing = false
        viewModelScope.launch {
            try {
                val confirmed = if (senders.isEmpty()) emptyList()
                    else suggestedSenders(batch).filter { it in senders }
                withContext(reads) { batch.applyTo(target) }
                if (flags) {
                    // Publish the committed edit before slower counts and grouped queries.
                    reflectFlags(batch.ids, batch.kind == BatchKind.SEEN, batch.enabled)
                    actions.clear()
                }
                val updated = withContext(reads) { target.snapshot() }
                if (updated != null) snapshot = updated
                if (opened?.id in batch.ids) back()
                if (batch.kind == BatchKind.MOVE || (batch.kind == BatchKind.SEEN && batch.enabled)) {
                    clearNotices(batch.account, batch.ids)
                }
                if (confirmed.isNotEmpty()) {
                    // Keep a successful manual move even if saving its optional rule fails.
                    var saved = false
                    try {
                        val previous = rulesFor(batch.account)
                        val next = previous.addSenders(confirmed, batch.target)
                        saveRules(batch.account, previous, next)
                        saved = true
                        if (history) {
                            val addresses = JSONArray(confirmed).toString().encodeToByteArray()
                            snapshot = withContext(reads) {
                                target.applyRules(next.payload(), batch.target, addresses)
                                target.snapshot()
                            }
                        }
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        val reason = if (saved) R.string.rules_history_failed else R.string.rules_save_failed
                        Toast.makeText(appContext.localized(), reason, Toast.LENGTH_LONG).show()
                    }
                }
                actions.clear()
                reload()
                if (batch.kind != BatchKind.CANCEL) {
                    if (syncing) changesDuringSync = true else scheduleFlags()
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                problem = when (e.message) {
                    "stale", "invalid" -> R.string.letter_stale
                    "move_target" -> R.string.ops_target_missing
                    "flags_pending" -> R.string.ops_flags_pending
                    "move_pending" -> R.string.ops_wait
                    "busy" -> R.string.out_busy
                    else -> R.string.ops_failed
                }
                actions.clear()
                reload()
            } finally {
                editing = false
                if (!flags) BackgroundSync.endConfiguration()
            }
        }
    }

    // A partial thread can have a different aggregate. Leave those rows to
    // the authoritative local reload, which also reconciles filters and totals.
    private fun reflectFlags(ids: Set<Long>, read: Boolean, value: Boolean) {
        val page = inbox ?: return
        val updated = page.letters.map { row ->
            if (row.members.isEmpty() || !row.members.all { it in ids }) row
            else if (read) row.copy(seen = value) else row.copy(important = value)
        }.filter { row ->
            when (page.filter) {
                Filter.ALL -> true
                Filter.UNREAD -> !row.seen
                Filter.IMPORTANT -> row.important
            }
        }
        inbox = page.copy(letters = updated)
    }

    fun back() {
        showingSender = false
        senderHistory.clear()
        opened = null
        conversation = emptyList()
    }

    // The same writer handles scheduled checks and interactive changes. A
    // change made late in a transfer can require one more reconciliation.
    private fun scheduleFlags() {
        if (mode == SyncMode.PAUSED) return
        flagRefresh?.cancel()
        flagRefresh = viewModelScope.launch {
            delay(350)
            if (syncing) changesDuringSync = true else refresh()
        }
    }

    internal var liveOffset = 0
    internal var liveVisible by mutableStateOf(false)

    internal fun liveIDs(): ByteArray {
        val ids = linkedSetOf<Long>()
        opened?.id?.let { ids.add(it) }
        val rows = inbox?.takeIf { it.folder == folder }?.letters.orEmpty()
        val start = liveOffset.coerceIn(0, rows.size)
        val visible = rows.subList(start, minOf(start + 30, rows.size))
        for (row in visible) ids.add(row.id)
        for (row in visible) {
            if (ids.size >= 128) break
            ids.addAll(row.members.take(128 - ids.size))
        }
        return JSONArray(ids).toString().encodeToByteArray()
    }

    internal fun liveFlagsChanged(updated: InboxSnapshot?) {
        if (updated != null) snapshot = updated
        reload()
        refreshOpenedFlags()
    }

    private fun refreshOpenedFlags() {
        val current = opened ?: return
        if (editing || BuildConfig.DEMO) return
        viewModelScope.launch {
            val updated = withContext(reads) {
                runCatching {
                    val flags = JSONObject(mailbox.messageFlags(current.id).decodeToString())
                    current.copy(seen = flags.getBoolean("Seen"), important = flags.getBoolean("Flagged"))
                }.getOrNull()
            }
            if (updated != null && opened === current && !editing) showCard(updated)
        }
    }

    private data class Change(
        val letter: Letter?, val modified: Boolean, val cards: List<Letter>? = null,
        val previewRevision: Int? = null, val searching: Boolean = false,
        val from: ReaderOrigin? = null, val restoring: Boolean = false,
    )

    private fun showCard(letter: Letter?, cards: List<Letter> = conversation) {
        opened = letter
        conversation = if (letter == null || cards.size < 2) emptyList() else cards.map {
            if (it.id == letter.id) it.copy(seen = letter.seen, important = letter.important) else it
        }
    }

    private fun clearNotices(profile: String, ids: Set<Long>) {
        if (!MailNotifications.enabled(appContext, profile)) return
        runCatching {
            for (item in MailNotifications.active(appContext, profile)) {
                if (item.id in ids) MailNotifications.dismiss(appContext, profile, item.id)
            }
        }
    }

    private fun change(notification: MailCommand? = null, update: Mailbox.() -> Change) {
        if (editing || screen != Screen.MAIL) return
        editing = true
        val previous = opened
        val selectedFolder = folder
        viewModelScope.launch {
            try {
                val action = withContext(reads) { mailbox.update() }
                if (opened === previous && selectedFolder == folder) {
                    // Take the folder from the revalidated row, never from the
                    // notification intent. Back returns to that folder.
                    if (notification != null && action.letter != null) {
                        folder = action.letter.localFolder
                        filter = Filter.ALL
                        query = ""
                        inbox = null
                        if (!action.modified) reload(mailChanged = false)
                    }
                    if (action.from != null || action.restoring) {
                        action.from?.let { senderHistory.addLast(it) }
                        showingSender = action.restoring
                    }
                    if (action.previewRevision == null) showCard(action.letter, action.cards ?: conversation)
                    else if (find.revision == action.previewRevision && find.active == action.searching) {
                        conversation = action.cards.orEmpty()
                    }
                }
                val letter = action.letter
                if (letter != null && letter.seen) {
                    account?.let { clearNotices(it.id, setOf(letter.id)) }
                    if (notification == MailCommand.REPLY && opened === letter) writer.begin("reply", letter.id)
                }
                if (action.modified) {
                    if (!BuildConfig.DEMO) {
                        if (letter != null) {
                            val ids = setOf(letter.id)
                            reflectFlags(ids, true, letter.seen)
                            reflectFlags(ids, false, letter.important)
                        }
                        comparison?.cancel()
                        comparing = false
                        withContext(reads) { mailbox.snapshot() }?.let { snapshot = it }
                        if (syncing) changesDuringSync = true else scheduleFlags()
                    }
                    reload()
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                problem = when (e.message) {
                    "stale" -> R.string.letter_stale
                    else -> if (previous == null) R.string.failure else R.string.mark_error
                }
                reload()
            } finally {
                editing = false
            }
        }
    }
}
