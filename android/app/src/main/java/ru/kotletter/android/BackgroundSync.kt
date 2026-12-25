package ru.kotletter.android

import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.SystemClock
import androidx.core.content.edit
import bridge.Bridge
import bridge.Mailbox
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.distinctUntilChanged

internal enum class SyncMode { MANUAL, ENABLED, PAUSED }

internal fun syncError(e: Exception): Int? = when (e.message) {
    "invalid" -> R.string.invalid_settings
    "authentication" -> R.string.auth_failure
    "tls" -> R.string.tls_failure
    "timeout" -> R.string.sync_timeout
    "restore" -> R.string.sync_large_failed
    "network" -> R.string.network_failure
    "draft_mapping" -> R.string.out_folder
    "move_sync" -> R.string.ops_unconfirmed
    "move_pending" -> R.string.ops_wait
    "draft_sync" -> R.string.out_sync_failed
    "draft_changed" -> R.string.out_conflict
    "folders" -> R.string.folder_list_error
    "sync", "busy" -> R.string.sync_failure
    "cancelled" -> null
    else -> R.string.storage_failure
}

// The activity, foreground service and scheduled job live in one process.
// Ownership and state transitions occur on the main thread. The preferences
// contain user intent and aggregate check statistics. Go owns the checkpoint.
internal object BackgroundSync {
    private const val JOB = 7401
    private const val PREFS = "inbox_sync"
    private const val ENABLED = "enabled"
    private const val PAUSED = "paused"
    private const val LARGE = "large"
    private val states = MutableStateFlow<Map<String, Transfer>>(emptyMap())
    val transfers = states.asStateFlow()
    private fun publish(state: Transfer) {
        states.value = states.value + (state.id to state)
    }
    private fun activeIds(values: Map<String, Transfer> = transfers.value) =
        values.filterValues { it.running }.keys
    fun running(id: String) = transfers.value[id]?.running == true
    val busy get() = transfers.value.values.any { it.running }
    val checks = MutableStateFlow<Map<String, InboxCheck>>(emptyMap())
    private val native = mutableMapOf<String, Mailbox>()
    private var pending = false
    private val checksScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private var checking = false
    private var importing = false

    // Persist the first download through pauses and process death. Older
    // profiles have a successful check on disk even without this marker.
    fun initial(context: Context, id: String): Boolean =
        mode(context, id) == SyncMode.ENABLED && !largeRequested(context, id) &&
            prefs(context).let { saved ->
                if (saved.contains("initial.$id")) saved.getBoolean("initial.$id", false)
                else history(context, id).succeededAt == 0L
            }

    private val configuring = MutableStateFlow(false)
    // SMTP may overlap IMAP, but a profile must not be replaced or removed
    // while its submission is in flight. Accessed only on Main.
    private val submitting = mutableSetOf<String>()

    fun beginSubmission(id: String): Boolean = !configuring.value && submitting.add(id)
    fun endSubmission(id: String) { submitting.remove(id) }

    val configurationBusy = configuring.asStateFlow()
    private val requests = MutableStateFlow(SyncQueue())
    val queue = requests.asStateFlow()
    private val batches = MutableStateFlow(0)
    @Volatile var editingKey = ""

    // Reserve the same writer as the two services across local folder
    // confirmation. Checking credentials by itself does not take this lock.
    // Registry writes are serialized on profileIO. A single-profile change
    // reserves new starts briefly but need not stop unrelated transfers.
    fun beginConfiguration(id: String? = null) = reserveConfiguration(id?.let { setOf(it) })

    fun beginImport(ids: Set<String>) = reserveConfiguration(ids)

    private fun reserveConfiguration(ids: Set<String>?): Boolean {
        if (configuring.value || !canConfigureProfiles(ids, activeIds() + submitting, pending)) return false
        configuring.value = true
        return true
    }

    fun endConfiguration() { configuring.value = false }
    private fun prefs(context: Context) = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    fun history(context: Context, id: String): SyncHistory =
        SyncHistory.decode(prefs(context).getString("history.$id", null))

    fun recordCheck(context: Context, id: String, progress: SyncProgress?, error: Int?) {
        // A cancelled run can leave the previous measurement in the bridge.
        if (error == null && progress?.let { it.running || !it.success } == true) return
        val failure = when (error) {
            null -> null
            R.string.network_failure, R.string.sync_interrupted, R.string.sync_timeout -> CheckFailure.NETWORK
            R.string.auth_failure -> CheckFailure.AUTH
            else -> CheckFailure.OTHER
        }
        val next = history(context, id).completed(System.currentTimeMillis(),
            progress?.elapsedMs, progress?.processed, failure, progress?.gmailCheck)
        prefs(context).edit { putString("history.$id", next.encode()) }
    }

    // Version 0.6 used a single UUID stored under enabled/paused/large.
    // Keep reading it until that profile's first explicit change.
    fun enabledIds(context: Context): List<String> {
        val saved = prefs(context)
        val ids = saved.all.keys.filter { it.startsWith("mode.") }
            .map { it.removePrefix("mode.") }.filter { saved.getString("mode.$it", null) == ENABLED }
        return (ids + listOfNotNull(saved.getString(ENABLED, null))).distinct()
    }
    private fun scheduler(context: Context) = context.getSystemService(JobScheduler::class.java)

    fun tryStartCheck(context: Context, id: String, backgroundFolder: Boolean = false): Boolean {
        if (mode(context, id) != SyncMode.ENABLED) return false
        if (running(id)) return false
        val large = largeRequested(context, id)
        // A hidden folder may request an ordinary incremental check only.
        // Never start a first-download service or jump ahead of a queued job.
        if (backgroundFolder && (large || initial(context, id) || configuring.value ||
            queue.value.next(activeIds(), listOf(id)) != id)) return false
        // An archive-only run won't publish a new INBOX cursor. Keep its
        // listener alive until the regular check can run.
        if (large && (configuring.value || queue.value.atCapacity(activeIds().size))) return false
        if (start(context, id) != null) return false
        return !large
    }

    private fun finished(id: String, box: Mailbox?, transientFailure: Boolean = false) {
        checks.value = checks.value + (id to InboxCheck(box, transientFailure))
    }

    fun credentialsChanged(id: String) {
        // Discard the cursor and disconnect any session using the old login.
        checks.value = checks.value - id
    }

    // KTX edit(commit = true) drops the Boolean result. Do not acknowledge
    // a pause unless the preference can survive immediate process death.
    @android.annotation.SuppressLint("UseKtx")
    private fun persist(context: Context, key: String?, id: String, large: Boolean = false) {
        val saved = prefs(context)
        val editor = saved.edit()
        for (legacy in listOf(ENABLED, PAUSED, LARGE)) {
            if (saved.getString(legacy, null) == id) editor.remove(legacy)
        }
        if (key == null) editor.remove("mode.$id").remove("history.$id").remove("initial.$id") else editor.putString("mode.$id", key)
        if (large) editor.putBoolean("large.$id", true) else editor.remove("large.$id")
        check(editor.commit())
    }

    private fun largeRequested(context: Context, id: String) =
        prefs(context).let { it.getBoolean("large.$id", false) || it.getString(LARGE, null) == id }

    fun mode(context: Context, id: String): SyncMode {
        val p = prefs(context)
        return when {
            p.getString("mode.$id", null) == ENABLED || p.getString(ENABLED, null) == id -> SyncMode.ENABLED
            p.getString("mode.$id", null) == PAUSED || p.getString(PAUSED, null) == id -> SyncMode.PAUSED
            else -> SyncMode.MANUAL
        }
    }

    fun updateInterval(context: Context) {
        if (enabledIds(context).isNotEmpty()) schedule(context)
    }

    // Changing the queue wakes both workers without cancelling any owners.
    fun updateLimit(context: Context) {
        requests.value = queue.value.copy(limit = syncProfileLimit(context))
    }

    private fun schedule(context: Context) {
        val jobs = scheduler(context)
        val interval = syncIntervalMinutes(context) * 60_000L
        if (jobs.getPendingJob(JOB)?.intervalMillis == interval) return
        val job = JobInfo.Builder(JOB, ComponentName(context, InboxSyncJob::class.java))
            .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
            .setRequiresStorageNotLow(true)
            .setPersisted(true)
            .setPeriodic(interval)
            .build()
        check(jobs.schedule(job) == JobScheduler.RESULT_SUCCESS)
    }

    // Legacy accounts can check one INBOX page without enabling scheduled
    // imports. They still share the same per-profile reservation and limit.
    fun checkPage(context: Context, id: String, manual: Boolean) {
        if (BuildConfig.DEMO || running(id) || mode(context, id) != SyncMode.MANUAL) return
        requests.value = queue.value.enqueue(id, manual, pageOnly = true)
        ensureService(context)
    }

    fun cancelPage(context: Context, id: String) {
        if (mode(context, id) != SyncMode.MANUAL) return
        requests.value = queue.value.remove(id)
        interrupt(id)
    }

    // A single service launch is enough even if several profiles become
    // eligible before onStartCommand. Slot ownership is decided on Main.
    fun start(context: Context, id: String, includeLarge: Boolean = false, manual: Boolean = false): Int? {
        if (BuildConfig.DEMO || running(id)) return null
        try {
            schedule(context)
            if (mode(context, id) == SyncMode.MANUAL) {
                prefs(context).edit { putBoolean("initial.$id", true) }
            }
            if (mode(context, id) != SyncMode.ENABLED || includeLarge) {
                persist(context, ENABLED, id, includeLarge || largeRequested(context, id))
            }
        } catch (_: Exception) {
            if (mode(context, id) == SyncMode.ENABLED && scheduler(context).getPendingJob(JOB) == null) {
                runCatching { persist(context, PAUSED, id) }
            }
            failRequest(id)
            return R.string.sync_start_failed
        }
        requests.value = queue.value.enqueue(id, manual, includeLarge)
        ensureService(context)
        return null
    }

    // A foreground service always requires a visible notification. Reserve it
    // for initial downloads. Routine checks use an application-owned coroutine
    // and the persisted JobScheduler job remains the background fallback.
    private fun ensureService(context: Context) {
        if (configuring.value) return
        val id = queue.value.next(activeIds()) ?: return
        val app = context.applicationContext
        if (!initial(app, id)) {
            if (checking) return
            checking = true
            checksScope.launch {
                try {
                    Batch().drain(app, initialOnly = false)
                } finally {
                    checking = false
                    ensureService(app)
                }
            }
            return
        }
        if (pending || importing) return
        pending = true
        try {
            app.startForegroundService(Intent(app, InboxSyncService::class.java))
        } catch (_: Exception) {
            launchFailed(app)
        }
    }

    suspend fun dispatchQueued(context: Context) {
        combine(queue, transfers, batches, configuring) { queued, states, workers, editing ->
            if (editing) null else queued.next(activeIds(states))?.let { it to workers }
        }.distinctUntilChanged().collect { next ->
            if (next != null) {
                yield()
                ensureService(context)
            }
        }
    }

    fun pause(context: Context, id: String) {
        persist(context, PAUSED, id, largeRequested(context, id))
        requests.value = queue.value.remove(id)
        checks.value = checks.value - id
        if (enabledIds(context).isEmpty()) scheduler(context).cancel(JOB)
        interrupt(id)
    }

    @android.annotation.SuppressLint("UseKtx")
    fun forget(context: Context, id: String?) {
        check(if (id == null) !busy else !running(id))
        MailArrivals.forget(context, id)
        requests.value = queue.value.remove(id)
        checks.value = if (id == null) emptyMap() else checks.value - id
        if (id == null) check(prefs(context).edit().clear().commit()) else persist(context, null, id)
        if (enabledIds(context).isEmpty()) scheduler(context).cancel(JOB)
        states.value = if (id == null) emptyMap() else states.value - id
    }

    private fun interrupt(id: String) {
        val current = transfers.value[id]?.takeIf { it.running } ?: return
        publish(current.copy(stopping = true))
        native[id]?.cancelSync()
    }

    private fun failRequest(id: String) {
        requests.value = queue.value.remove(id)
        publish(Transfer(id, running = false, error = R.string.sync_start_failed))
        finished(id, null)
    }

    fun launchFailed(context: Context) {
        if (!pending) return
        pending = false
        // A queued first download may get its slot after the activity has
        // gone into the background. Keep the request if Android denies FGS
        // startup. The periodic job can resume it if the process is stopped.
        val app = context.applicationContext
        checksScope.launch {
            try {
                Batch().drain(app, initialOnly = true)
            } finally {
                ensureService(app)
            }
        }
    }

    // The visible service and JobScheduler share one limit. Each
    // Android lifecycle can cancel only the transfers it actually started.
    class Batch {
        private val owned = mutableSetOf<String>()

        fun interruptAll() = owned.toList().forEach { interrupt(it) }

        // True asks Android to retry a scheduled job after a prolonged overlap.
        suspend fun drain(
            context: Context, scheduled: List<String>? = null, initialOnly: Boolean? = null,
        ): Boolean {
            // A scheduled job may be the first component after a cold start.
            updateLimit(context)
            if (initialOnly == true) {
                pending = false
                importing = true
            }
            batches.value++
            try {
                return coroutineScope {
                    val initial = checks.value
                    val remaining = scheduled.orEmpty().toMutableSet()
                    var deadline = SystemClock.elapsedRealtime() + 15_000
                    while (true) {
                        ensureActive()
                        // A check performed by the other service also counts.
                        remaining.removeAll { id ->
                            checks.value[id] !== initial[id] || mode(context, id) != SyncMode.ENABLED
                        }
                        val waiting = queue.value
                        val active = activeIds()
                        val editing = configuring.value
                        val next = if (editing) null else waiting.next(active, remaining)
                        val id = next?.takeIf { initialOnly == null || initial(context, it) == initialOnly }
                        if (next != null && id == null) ensureService(context)
                        if (id != null) {
                            remaining.remove(id)
                            val expected = if (waiting.pageOnly(id)) SyncMode.MANUAL else SyncMode.ENABLED
                            if (mode(context, id) != expected) {
                                requests.value = waiting.remove(id)
                                continue
                            }
                            val large = expected == SyncMode.ENABLED && largeRequested(context, id)
                            // Reserve before launching. No suspension between
                            // reading the global state and publishing ownership.
                            owned.add(id)
                            requests.value = waiting.started(id, large)
                            val archive = initial(context, id)
                            publish(Transfer(id, large, initial = archive))
                            // A scheduled job can also resume a partial first download.
                            val report: () -> Unit = { if (archive) InitialNotice.update(context) }
                            report()
                            launch(start = CoroutineStart.UNDISPATCHED) {
                                try {
                                    runTransfer(context, id, expected, large, report)
                                } finally {
                                    owned.remove(id)
                                    report()
                                }
                            }
                            continue
                        }
                        if (owned.isEmpty() && remaining.isEmpty()) break
                        // React to a second request even during a long download.
                        // Ignore progress ticks that do not release a slot.
                        val changed = combine(queue, transfers, configuring) { q, states, locked ->
                            q != waiting || locked != editing || activeIds(states) != active
                        }
                        if (owned.isNotEmpty()) {
                            changed.first { it }
                            deadline = SystemClock.elapsedRealtime() + 15_000
                        } else if (withTimeoutOrNull(deadline - SystemClock.elapsedRealtime()) {
                                changed.first { it }
                            } == null) {
                            return@coroutineScope true
                        }
                        yield()
                    }
                    false
                }
            } finally {
                if (initialOnly == true) importing = false
                batches.value--
            }
        }
    }

    private suspend fun runTransfer(
        context: Context, id: String, expected: SyncMode, large: Boolean, report: () -> Unit,
    ) {
        val app = context.applicationContext
        var error: Int? = null
        var box: Mailbox? = null
        var result: SyncProgress? = null
        var completed = false
        var inboxSynced = false
        var transientFailure = false
        try {
            val (target, credentials) = withContext(profileIO) {
                val saved = checkNotNull(AccountStore(app).load(id))
                check(saved.account.id == id)
                Bridge.openAccount(app.filesDir.absolutePath, id) to saved
            }
            native[id] = target
            box = target
            val profile = credentials.account
            // Identify this download even while IMAP is still counting messages.
            transfers.value[id]?.takeIf { it.initial }?.let {
                publish(it.copy(profileTitle = profile.title))
                report()
            }
            // Imported rules must not move the historical archive. Keep the
            // marker through restarts, interrupted downloads and failed checks.
            val setup = app.getSharedPreferences("folder_setup", Context.MODE_PRIVATE)
            val baseline = setup.getBoolean("baseline.$id", false)
            val rules = if (baseline) byteArrayOf() else credentials.rules.payload()
            if (transfers.value[id]?.stopping == true || mode(app, id) != expected) return
            coroutineScope {
                val monitor = launch {
                    var lastRead = 0L
                    var lastProcessed = 0
                    while (true) {
                        delay(750)
                        val sample = withContext(Dispatchers.IO) { target.measurement() } ?: continue
                        // Go publishes the global count continuously. Occasionally
                        // refresh the individual folders without scanning text.
                        val now = SystemClock.elapsedRealtime()
                        val folders = if (!large && sample.running && sample.processed != lastProcessed &&
                            now - lastRead >= 4000) {
                            lastRead = now
                            lastProcessed = sample.processed
                            withContext(Dispatchers.IO) { target.snapshot() }
                        } else null
                        if (transfers.value[id]?.stopping == true) {
                            // Also covers a pause immediately before the native call started.
                            target.cancelSync()
                        } else if (sample.running) {
                            transfers.value[id]?.let { publish(it.copy(progress = sample, snapshot = folders)) }
                            report()
                        }
                    }
                }
                try {
                    withContext(Dispatchers.IO) {
                        if (expected == SyncMode.MANUAL) {
                            target.syncWithRules(profile.host, profile.port.toLong(), profile.login,
                                credentials.password, rules, false)
                            inboxSynced = true
                        } else if (large) {
                            target.syncLarge(profile.host, profile.port.toLong(), profile.login, credentials.password)
                        } else {
                            // Draft APPEND has its own recovery journal. Even if it fails,
                            // fetch incoming changes and process previously accepted Sent copies.
                            var draftFailure: Exception? = null
                            try {
                                if (target.hasDraftWork()) {
                                    target.syncDrafts(profile.host, profile.port.toLong(), profile.login,
                                        credentials.password, credentials.outgoing.address)
                                }
                            } catch (e: Exception) {
                                draftFailure = e
                            }
                            if (transfers.value[id]?.stopping != true && mode(app, id) == SyncMode.ENABLED) {
                                // Notification failures must never make a successful sync look failed.
                                val arrivals = runCatching {
                                    MailArrivals(app, profile, target).takeIf { it.prepare() }
                                }.getOrNull()
                                val cleanup = cleanupPolicy(app)
                                target.syncWithCleanup(profile.host, profile.port.toLong(), profile.login,
                                    credentials.password, rules, cleanup.trash, cleanup.spam, cleanup.trashSince, cleanup.spamSince)
                                inboxSynced = true
                                if (transfers.value[id]?.initial == true) prefs(app).edit { putBoolean("initial.$id", false) }
                                if (baseline && org.json.JSONObject(target.transferCatalog().decodeToString()).getInt("initial") == 0) {
                                    setup.edit { remove("baseline.$id") }
                                }
                                if (mode(app, id) == SyncMode.ENABLED && transfers.value[id]?.stopping != true) {
                                    runCatching { arrivals?.complete() }
                                }
                                target.reconcileDrafts(editingKey)
                                draftFailure?.let { throw it }
                            }
                        }
                    }
                } finally {
                    monitor.cancel()
                }
            }
            result = withContext(Dispatchers.IO) { target.measurement() }
            completed = inboxSynced
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = syncError(e)
            result = withContext(Dispatchers.IO) { box?.measurement() }
            transientFailure = temporaryInboxFailure(e.message)
            if (transientFailure && result?.interrupted == true) error = R.string.sync_interrupted
        } finally {
            native.remove(id)
            withContext(NonCancellable) {
                val counts = withContext(Dispatchers.IO) { box?.snapshot() }
                val stopped = transfers.value[id]?.stopping == true
                // One explicit request only. A pause or process death preserves
                // the intent, a failed oversized message must not loop on every check.
                if (large && !stopped && mode(app, id) == SyncMode.ENABLED) {
                    runCatching { persist(app, ENABLED, id) }.onFailure {
                        requests.value = queue.value.remove(id)
                        error = R.string.storage_failure
                    }
                }
                if (!large && !stopped && (completed || error != null) && mode(app, id) == expected) {
                    recordCheck(app, id, result, error)
                }
                publish(Transfer(id, running = false, snapshot = counts,
                    profileTitle = transfers.value[id]?.profileTitle,
                    progress = result.takeUnless { stopped }, error = error.takeUnless { stopped }))
                if (!large && mode(app, id) == SyncMode.ENABLED) {
                    finished(id, box.takeIf { !stopped && inboxSynced },
                        !stopped && !inboxSynced && transientFailure)
                }
            }
        }
    }
}
