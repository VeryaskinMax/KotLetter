package ru.kotletter.android

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.os.SystemClock
import androidx.compose.runtime.snapshotFlow
import bridge.Mailbox
import kotlinx.coroutines.*
import kotlinx.coroutines.channels.awaitClose
import kotlinx.coroutines.flow.*

// Completed runs are keyed by profile, not by whichever service most recently
// owned the writer. Only a successful sync can supply a cursor for IDLE.
internal data class InboxCheck(
    val box: Mailbox?, val transientFailure: Boolean = false, val time: Long = SystemClock.elapsedRealtime(),
)

private fun Context.networks() = callbackFlow<Network?> {
    val manager = getSystemService(ConnectivityManager::class.java)
    val change = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) { trySend(network) }
        override fun onLost(network: Network) { trySend(manager.activeNetwork) }
    }
    manager.registerDefaultNetworkCallback(change)
    trySend(manager.activeNetwork)
    awaitClose { manager.unregisterNetworkCallback(change) }
}.distinctUntilChanged()

// Only this one connection may outlive STARTED, with a bounded grace period.
internal suspend fun Context.watchFolder(model: InboxModel, window: FolderWatchWindow) {
    networks().collectLatest { network ->
        if (network != null && window.allowed()) followVisibleMail(model, window)
    }
}

// Called only during STARTED. Leaving the app closes every INBOX listener.
// A transfer already owned by JobScheduler or the foreground service continues.
internal suspend fun Context.watchMail(model: InboxModel) = coroutineScope {
    if (BuildConfig.DEMO) return@coroutineScope
    val app = applicationContext
    launch { BackgroundSync.dispatchQueued(app) }
    app.networks().collectLatest { network ->
        if (network == null) return@collectLatest
        coroutineScope {
            snapshotFlow {
                if (model.screen != Screen.MAIL) emptyList()
                else model.profiles.sortedBy { it.id != model.account?.id }.map { it.id }
                    .filter { id ->
                        if (id == model.account?.id) model.mode == SyncMode.ENABLED
                        else BackgroundSync.mode(app, id) == SyncMode.ENABLED
                    }
            }.distinctUntilChanged { a, b -> a.toSet() == b.toSet() }.collectLatest { profiles ->
                coroutineScope {
                    for (id in profiles) launch { app.listen(id) }
                }
            }
        }
    }
}

private suspend fun Context.listen(id: String) {
    val store = AccountStore(this)
    val start = SystemClock.elapsedRealtime()
    val syncRetry = InboxRetry()
    val idleRetry = InboxRetry()
    BackgroundSync.checks.map { it[id] }.distinctUntilChanged().collectLatest { check ->
        if (BackgroundSync.mode(this, id) != SyncMode.ENABLED) return@collectLatest
        // A run finishing while the activity is restored also satisfies the
        // return-to-app check. Reopening after a stop never reuses an old IDLE.
        if (check != null && check.time >= start - 1500L) {
            val box = check.box
            if (box == null) {
                delay(syncRetry.afterFailure(check.transientFailure, syncIntervalMinutes(this)))
            } else {
                syncRetry.reset()
                val began = SystemClock.elapsedRealtime()
                try {
                    // One IDLE connection per profile watches INBOX. Reconcile
                    // other deliveries without opening a socket for each folder.
                    val interval = if (MailNotifications.enabled(this@listen, id)) 60_000L else 300_000L
                    val changed = withTimeoutOrNull(interval) {
                        val saved = withContext(profileIO) { store.load(id) } ?: return@withTimeoutOrNull false
                        box.waitForDelivery(saved)
                    }
                    idleRetry.reset()
                    // Without IDLE, fall back to normal foreground polling.
                    if (changed == false) delay(60_000L)
                    if (changed == true) delay(500)
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    if (SystemClock.elapsedRealtime() - began > 60_000) idleRetry.reset()
                    delay(idleRetry.afterFailure(temporaryInboxFailure(e.message), syncIntervalMinutes(this)))
                }
            }
        }
        // All triggers use the same reservation. A check already in flight
        // will publish its own completion, including after a paused import.
        while (currentCoroutineContext().isActive && BackgroundSync.mode(this, id) == SyncMode.ENABLED) {
            if (BackgroundSync.checks.value[id] != check) return@collectLatest
            if (BackgroundSync.tryStartCheck(this, id)) {
                return@collectLatest
            }
            delay(500)
        }
    }
}

private suspend fun Mailbox.waitForDelivery(saved: Credentials): Boolean = withContext(Dispatchers.IO) {
    val watch = newWatch()
    // The JNI call blocks on a socket. Cancelling the coroutine alone cannot
    // wake Go; the hook also handles cancellation before the login begins.
    suspendCancellableCoroutine { continuation ->
        continuation.invokeOnCancellation { watch.cancel() }
        val account = saved.account
        continuation.resumeWith(runCatching {
            watch.awaitChange(account.host, account.port.toLong(), account.login, saved.password)
        })
    }
}
