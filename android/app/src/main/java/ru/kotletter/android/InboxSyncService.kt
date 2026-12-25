package ru.kotletter.android

import android.app.*
import android.app.job.JobParameters
import android.app.job.JobService
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.PowerManager
import android.os.SystemClock
import kotlinx.coroutines.*

// Main thread only. JobScheduler and the foreground service may each
// own part of a single download, including after a process restart.
internal object InitialNotice {
    const val ID = 7402
    private const val channel = "inbox_transfer"
    private var lastProfiles = emptyMap<String, String?>()
    private var lastNotice = 0L
    private var counted = false

    fun build(context: Context, downloads: InitialDownloads = InitialDownloads(BackgroundSync.transfers.value.values)): Notification = with(context) {
        val manager = getSystemService(NotificationManager::class.java)
        if (manager.getNotificationChannel(channel) == null) {
            manager.createNotificationChannel(NotificationChannel(channel,
                localized().getString(R.string.sync_details), NotificationManager.IMPORTANCE_LOW))
        }
        notification(downloads)
    }

    private fun Context.notification(downloads: InitialDownloads): Notification {
        val active = downloads.active
        val strings = localized()
        val locale = mailLocale()
        val heading = strings.getString(R.string.sync_details)
        val counting = strings.getString(R.string.initial_counting)
        fun count(loaded: Long, total: Long) = strings.getString(R.string.sync_loaded,
            String.format(locale, "%,d", loaded), String.format(locale, "%,d", total))
        val hideProfiles = appLockEnabled()
        fun Transfer.caption() = if (hideProfiles) heading else profileTitle?.lineSequence()?.firstOrNull()?.take(128) ?: heading
        fun Transfer.status(): String {
            if (stopping) return strings.getString(R.string.sync_stopping)
            val p = countedProgress() ?: return counting
            val numbers = count(p.loaded.toLong(), p.server.toLong())
            val eta = estimateSeconds(p.server - p.loaded, p.processed, p.elapsedMs) ?: return numbers
            return numbers + " · " + strings.getString(R.string.sync_estimate, estimateText(eta, locale.language == "en"))
        }

        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP), PendingIntent.FLAG_IMMUTABLE)
        val note = Notification.Builder(this, channel)
            .setSmallIcon(R.drawable.ic_monochrome)
            .setContentIntent(open)
            .setSubText(heading)
            .setPublicVersion(Notification.Builder(this, channel)
                .setSmallIcon(R.drawable.ic_monochrome).setShowWhen(false)
                .setContentTitle(heading).build())
            .setCategory(Notification.CATEGORY_PROGRESS)
            .setOnlyAlertOnce(true).setOngoing(true).setShowWhen(false)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
        if (Build.VERSION.SDK_INT >= 31) note.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE)
        val percent = downloads.percent
        val single = active.singleOrNull()
        val title = when {
            active.isEmpty() -> heading
            single != null -> single.caption()
            else -> strings.getString(R.string.initial_profiles, active.size)
        }
        val summary = single?.status() ?: if (percent == null) counting else count(downloads.loaded, downloads.total)
        val expanded = if (hideProfiles || active.size <= 1) summary else active.joinToString("\n", prefix = "$summary\n") {
            it.caption() + " · " + it.status()
        }
        note.setContentTitle(if (percent == null) title else "$percent% · $title")
            .setContentText(summary).setStyle(Notification.BigTextStyle().bigText(expanded))
            .setProgress(100, percent ?: 0, percent == null)
        return note.build()
    }

    fun update(context: Context, force: Boolean = false) {
        val downloads = InitialDownloads(BackgroundSync.transfers.value.values)
        if (downloads.active.isEmpty()) {
            lastProfiles = emptyMap()
            counted = false
            runCatching { context.getSystemService(NotificationManager::class.java).cancel(ID) }
            return
        }
        // A membership change must update the header immediately, even if
        // the last progress tick was just posted.
        val now = SystemClock.elapsedRealtime()
        if (!force && downloads.titles == lastProfiles && counted == downloads.known && now - lastNotice < 2500) return
        runCatching {
            MailNotifications.post(context, null, ID, build(context, downloads))
            lastProfiles = downloads.titles
            lastNotice = now
            counted = downloads.known
        }
    }
}

// Only private notification content identifies downloading profiles.
// No credentials or profile names are passed through intents or scheduler extras.
class InboxSyncService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val batch = BackgroundSync.Batch()
    private var work: Job? = null
    private var wake: PowerManager.WakeLock? = null

    override fun onBind(intent: Intent?) = null

    private val noticeId = InitialNotice.ID
    private fun foreground(note: Notification) {
        if (Build.VERSION.SDK_INT >= 29) {
            startForeground(noticeId, note, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else startForeground(noticeId, note)
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (work?.isActive == true) return START_STICKY
        try {
            foreground(InitialNotice.build(this))
        } catch (_: RuntimeException) {
            BackgroundSync.launchFailed(this)
            stopSelf()
            return START_NOT_STICKY
        }
        wake = getSystemService(PowerManager::class.java)
            .newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "KotLetter:Inbox")
            .also { it.setReferenceCounted(false); it.acquire(60 * 60_000L) }
        work = scope.launch {
            try {
                batch.drain(applicationContext, initialOnly = true)
            } finally {
                release()
                stopSelf(startId)
            }
        }
        return START_STICKY
    }

    private fun release() {
        wake?.let { if (it.isHeld) it.release() }
        wake = null
        val continuing = BackgroundSync.transfers.value.values.any { it.running && it.initial }
        stopForeground(if (continuing) STOP_FOREGROUND_DETACH else STOP_FOREGROUND_REMOVE)
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        batch.interruptAll()
        work?.cancel()
        release()
        stopSelf()
    }

    override fun onDestroy() {
        batch.interruptAll()
        release()
        scope.cancel()
        super.onDestroy()
    }
}

// Periodic incremental checks use the platform's connectivity, storage and
// power constraints. An interrupted check can resume at a later job invocation.
class InboxSyncJob : JobService() {
    private var work: Job? = null
    private var batch: BackgroundSync.Batch? = null

    override fun onStartJob(params: JobParameters): Boolean {
        val ids = BackgroundSync.enabledIds(this)
        if (ids.isEmpty() || work != null) return false
        val session = BackgroundSync.Batch()
        batch = session
        work = CoroutineScope(Dispatchers.Main).launch {
            var retry = true
            try {
                retry = session.drain(applicationContext, ids)
            } finally {
                if (isActive) {
                    batch = null
                    work = null
                    jobFinished(params, retry)
                }
            }
        }
        return true
    }

    override fun onStopJob(params: JobParameters): Boolean {
        if (work == null) return false
        batch?.interruptAll()
        batch = null
        work?.cancel()
        work = null
        return true
    }
}
