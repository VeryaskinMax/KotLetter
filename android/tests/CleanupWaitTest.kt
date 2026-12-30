package ru.kotletter.android

import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableStateFlow

fun main() = runBlocking {
    val gmail = Transfer("gmail")
    val yandex = Transfer("yandex")
    val busy = mapOf(gmail.id to gmail, yandex.id to yandex)
    val transfers = MutableStateFlow(busy)
    val configuring = MutableStateFlow(false)
    suspend fun awaitYandex() = waitForCleanup(yandex.id, transfers, configuring)

    withTimeout(3_000) {
        // Opening the dialog waits for Yandex, including cancellation in progress.
        val count = async(start = CoroutineStart.UNDISPATCHED) { awaitYandex() }
        transfers.value = busy + (yandex.id to yandex.copy(stopping = true))
        yield()
        check(!count.isCompleted)
        transfers.value = busy + (yandex.id to yandex.copy(running = false))
        count.await()
        check(transfers.value.getValue(gmail.id).running)

        // New sync between preparation and confirmation, while settings are saved.
        configuring.value = true
        var queued = 0
        val confirm = launch(start = CoroutineStart.UNDISPATCHED) {
            awaitYandex()
            queueConfirmedMove { queued++ }
        }
        transfers.value = busy
        configuring.value = false
        yield()
        check(queued == 0)
        transfers.value = busy - yandex.id
        confirm.join()
        check(queued == 1)

        transfers.value = busy
        val cancel = launch(start = CoroutineStart.UNDISPATCHED) {
            awaitYandex()
            queueConfirmedMove { queued++ }
        }
        cancel.cancelAndJoin()
        transfers.value = emptyMap()
        yield()
        check(queued == 1)

        var attempts = 0
        queueConfirmedMove { if (++attempts < 2) error("busy") }
        check(attempts == 2)
        for (reason in listOf("busy", "stale", "flags_pending", "move_pending", "move_target", "storage")) {
            attempts = 0
            val error = runCatching { queueConfirmedMove { attempts++; error(reason) } }.exceptionOrNull()
            check(error?.message == reason && attempts == if (reason == "busy") 3 else 1)
        }
    }
    println("PASS: selected profile, confirmation race, cancellation, bounded native lock retry")
}
