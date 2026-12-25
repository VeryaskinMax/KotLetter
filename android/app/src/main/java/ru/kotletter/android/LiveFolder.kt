package ru.kotletter.android

import android.content.Context
import android.os.SystemClock
import androidx.compose.runtime.snapshotFlow
import bridge.LiveFolder
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.*

// Cancellation must interrupt the native connection, including during login.
private suspend fun <T> LiveFolder.callIO(action: () -> T): T = withContext(Dispatchers.IO) {
    suspendCancellableCoroutine { continuation ->
        continuation.invokeOnCancellation { cancel() }
        continuation.resumeWith(runCatching { action() })
    }
}

internal suspend fun Context.followVisibleMail(model: InboxModel, window: FolderWatchWindow) {
    val store = AccountStore(this)
    val refreshAfter = mutableMapOf<String, Long>()
    snapshotFlow {
        model.account?.id?.takeIf {
            model.screen == Screen.MAIL && model.liveVisible && model.mode == SyncMode.ENABLED &&
                !model.syncing && !model.checkingFolders && model.mapping == null
        }
    }.combine(BackgroundSync.checks) { id, checks ->
        id?.let { checks[it]?.box?.let { box -> id to box } }
    }.distinctUntilChanged().collectLatest { active ->
        val (id, box) = active ?: return@collectLatest
        // Let quick profile switches and the completion of a transfer settle.
        delay(450)
        if (!window.allowed()) return@collectLatest
        val view = box.newLiveFolder()
        try {
            val saved = withContext(profileIO) { store.load(id) } ?: return@collectLatest
            if (!window.allowed()) return@collectLatest
            val profile = saved.account
            view.callIO { view.connect(profile.host, profile.port.toLong(), profile.login, saved.password) }
            coroutineScope {
                val visits = launch {
                    snapshotFlow { model.folder }.drop(1).collect { view.wake() }
                }
                try {
                    while (isActive) {
                        view.callIO { view.awaitTick() }
                        if (!window.allowed()) break
                        if (model.editing || model.syncing || model.account?.id != id) {
                            delay(500)
                            continue
                        }
                        val local = model.folder
                        val ids = model.liveIDs()
                        val result = view.callIO { view.check(local, ids) }
                        if (model.syncing || model.account?.id != id || model.editing || model.folder != local) continue
                        when (result.toInt()) {
                            1 -> {
                                val snapshot = withContext(Dispatchers.IO) { box.snapshot() }
                                if (!model.syncing && model.account?.id == id) model.liveFlagsChanged(snapshot)
                            }
                            2 -> {
                                val now = SystemClock.elapsedRealtime()
                                // A server with incomplete FETCH results must never cause a tight sync loop.
                                if (window.allowed() && now >= (refreshAfter[id] ?: 0L) &&
                                    BackgroundSync.tryStartCheck(this@followVisibleMail, id, window.background)) {
                                    refreshAfter[id] = now + 15_000
                                    break
                                }
                            }
                        }
                    }
                } finally { visits.cancel() }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // A provider may limit simultaneous connections. The established
            // delivery listener and ordinary scheduled checks stay in service.
        } finally {
            view.cancel()
        }
    }
}
