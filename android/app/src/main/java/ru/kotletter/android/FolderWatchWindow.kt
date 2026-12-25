package ru.kotletter.android

import kotlinx.coroutines.*

// Owned by one Activity on Main. Briefly keep the same IMAP connection
// during an app switch. No service, wake lock or periodic alarm is needed.
internal class FolderWatchWindow(
    private val scope: CoroutineScope,
    private val elapsed: () -> Long,
    private val graceMillis: Long = 120_000L,
) {
    private var watcher: Job? = null
    private var timeout: Job? = null
    private var until = 0L
    val background get() = until != Long.MAX_VALUE

    // Android may suspend the process and delay the timeout. Check elapsed
    // real time (including sleep) before issuing further network requests.
    fun allowed() = elapsed() < until

    fun show(follow: suspend () -> Unit) {
        timeout?.cancel()
        timeout = null
        val previous = watcher
        val reuse = allowed() && previous?.isActive == true
        until = Long.MAX_VALUE
        if (!reuse) watcher = scope.launch {
            previous?.cancelAndJoin()
            follow()
        }
    }

    fun hide(keepFolder: Boolean) {
        if (!keepFolder) {
            timeout?.cancel()
            until = 0L
            watcher?.cancel()
        } else if (!background) {
            until = elapsed() + graceMillis
            timeout = scope.launch {
                delay(graceMillis)
                watcher?.cancel()
            }
        }
    }
}
