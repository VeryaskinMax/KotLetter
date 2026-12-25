package ru.kotletter.android

import java.io.IOException
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.first

// Exercise the production coordinator with a controlled profile writer and fake
// system services. Stop the preview at a precise point inside the transaction.
private suspend fun CoroutineScope.transferCase(
    closeScreen: Boolean, failWrite: Boolean = false, failNotification: Boolean = false, clearOwner: Boolean = false,
) {
    val owner = CoroutineScope(coroutineContext + Job())
    val effects = mutableListOf<String>()
    var storage = "always"
    var images = storage
    val profiles = listOf(ImportedProfile("A", "a@example.org", true, true),
        ImportedProfile("B", "b@example.org", false, false))
    val deferred = listOf("later@example.org")
    val alerts = mapOf("A" to true, "B" to false)
    val lifecycle = ImportLifecycle(
        owner, Dispatchers.IO,
        reserve = { ids -> effects.add("reserve"); ids == setOf("A", "B") },
        release = { effects.add("release") },
        reload = { images = storage; effects.add("privacy") },
        credentialsChanged = { effects.add("credentials.$it") },
        notifications = { id, enabled ->
            effects.add("alerts.$id.$enabled")
            if (failNotification && id == "A") throw SecurityException()
        },
        updateInterval = { effects.add("interval") },
    )
    val entered = CompletableDeferred<Unit>()
    val proceed = CountDownLatch(1)
    val screen = launch {
        check(lifecycle.save(profiles, deferred, alerts) {
            entered.complete(Unit)
            check(proceed.await(5, TimeUnit.SECONDS))
            if (failWrite) throw IOException("write refused")
            storage = "never"
        })
        awaitCancellation()
    }
    withTimeout(5_000) { entered.await() }
    if (closeScreen) {
        screen.cancelAndJoin()
        lifecycle.interrupt()
    }
    if (clearOwner) owner.cancel()
    check(lifecycle.status.value == ImportStatus.Saving)
    check(!lifecycle.save(profiles, deferred, alerts) { error("duplicate write") })
    check(effects == listOf("reserve"))
    proceed.countDown()
    val outcome = withTimeout(5_000) { lifecycle.status.first { it != ImportStatus.Saving } }
    lifecycle.interrupt()
    check(lifecycle.status.value === outcome)
    if (failWrite) {
        check(outcome == ImportStatus.Failed)
        check(images == "always" && storage == "always")
        check(effects == listOf("reserve", "release"))
    } else {
        check(outcome is ImportStatus.Saved && outcome.warning == failNotification)
        check(outcome.profiles == profiles && outcome.deferred == deferred)
        check(images == "never" && images == storage)
        check(effects == listOf("reserve", "privacy", "credentials.A", "alerts.A.true",
            "credentials.B", "alerts.B.false", "interval", "release"))
    }
    lifecycle.reset()
    check(lifecycle.status.value == ImportStatus.Idle)
    lifecycle.interrupt(expired = true)
    check((lifecycle.status.value as ImportStatus.Interrupted).expired)
    check(!lifecycle.save(profiles, deferred, alerts) { error("expired preview") })
    lifecycle.reset()
    lifecycle.interrupt()
    check(!(lifecycle.status.value as ImportStatus.Interrupted).expired)
    screen.cancelAndJoin()
    owner.cancel()
}

fun main() = runBlocking {
    repeat(30) {
        transferCase(closeScreen = false)
        transferCase(closeScreen = true)
        transferCase(closeScreen = true, failWrite = true)
    }
    transferCase(closeScreen = true, failNotification = true)
    transferCase(closeScreen = true, clearOwner = true)
    println("ImportLifecycle passed: 30 active, 30 closed, 30 write failures, notification error and owner cancellation")
}
