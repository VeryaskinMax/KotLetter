package ru.kotletter.android

fun main() {
    val sync = InboxRetry()
    val idle = InboxRetry()
    val other = InboxRetry()
    check(temporaryInboxFailure("network"))
    check(temporaryInboxFailure("timeout"))
    val sequence = List(9) { sync.afterFailure(true, 60) }
    check(sequence == listOf(2_000L, 4_000L, 8_000L, 16_000L, 32_000L, 60_000L, 60_000L, 60_000L, 60_000L))
    check(idle.afterFailure(true, 15) == 2_000L)
    check(other.afterFailure(true, 30) == 2_000L)
    sync.reset()
    check(sync.afterFailure(true, 15) == 2_000L)
    check(idle.afterFailure(true, 15) == 4_000L)
    for (code in listOf("authentication", "tls", "invalid", "cancelled", "storage", "busy", "sync", null)) {
        check(!temporaryInboxFailure(code))
        for (minutes in listOf(15, 30, 60)) {
            check(sync.afterFailure(temporaryInboxFailure(code), minutes) == minutes * 60_000L)
            check(sync.afterFailure(true, minutes) == 2_000L)
        }
    }
}
