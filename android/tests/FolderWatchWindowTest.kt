package ru.kotletter.android

import kotlinx.coroutines.*

fun main() = runBlocking {
    val owner = CoroutineScope(coroutineContext + Job())
    var clock = 500L
    var starts = 0
    var active = 0
    val observe: suspend () -> Unit = {
        starts++
        check(++active == 1)
        try {
            awaitCancellation()
        } finally {
            active--
        }
    }
    val window = FolderWatchWindow(owner, { clock })
    check(!window.allowed())
    window.show(observe)
    yield()
    check(window.allowed() && !window.background && active == 1)
    window.hide(true)
    clock += 60_000L
    window.hide(true) // A second stop must not move the deadline.
    clock += 59_999L
    check(window.allowed() && window.background && active == 1)
    window.show(observe)
    yield()
    check(starts == 1 && active == 1)

    // The process was frozen. The deadline is enforced before the delayed
    // timer gets a chance to run and the next start replaces a stale reader.
    window.hide(true)
    clock += 120_000L
    check(!window.allowed())
    window.show(observe)
    withTimeout(1_000) { while (starts != 2) yield() }
    check(active == 1 && window.allowed())
    window.hide(false)
    withTimeout(1_000) { while (active != 0) yield() }
    check(!window.allowed())

    // Run the real timeout callback using a short interval. Returning before
    // expiry must disarm that callback without creating another observer.
    val short = FolderWatchWindow(owner, { clock }, graceMillis = 60)
    short.show(observe)
    yield()
    short.hide(true)
    yield()
    short.show(observe)
    delay(120)
    check(active == 1 && starts == 3)
    short.hide(true)
    withTimeout(1_000) { while (active != 0) delay(5) }
    short.show(observe)
    yield()
    check(active == 1 && starts == 4)
    short.hide(true)
    owner.coroutineContext.job.cancelAndJoin()
    check(active == 0)
    println("PASS: brief switch, pause, frozen clock, timeout, return and owner destruction")
}
