package ru.kotletter.android

import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.first

// The caller and both publishers run on Main. Recheck after every suspension:
// another transfer may have started while profile settings were being saved.
// Never hold a writer reservation during this wait or the user's confirmation.
internal suspend fun waitForCleanup(
    id: String, transfers: StateFlow<Map<String, Transfer>>, configuring: StateFlow<Boolean>,
) {
    while (transfers.value[id]?.running == true || configuring.value) {
        transfers.first { it[id]?.running != true }
        configuring.first { !it }
    }
    currentCoroutineContext().ensureActive()
}

// A live flag check can still briefly own the native edit lock as the UI
// switches to editing. Only "busy" precedes the local MOVE transaction.
// Never retry other errors, refresh the selection or replay a server purge.
internal suspend fun queueConfirmedSpam(queue: () -> Unit) {
    for (attempt in 0..2) {
        try {
            queue()
            return
        } catch (e: Exception) {
            if (e is CancellationException || e.message != "busy" || attempt == 2) throw e
            delay(50L)
        }
    }
}
