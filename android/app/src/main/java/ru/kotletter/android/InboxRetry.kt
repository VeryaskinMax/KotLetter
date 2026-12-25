package ru.kotletter.android

// Only these two bridge codes warrant rapid reconnects. Authentication, TLS
// and unclassified failures retain the ordinary check interval.
internal fun temporaryInboxFailure(code: String?) = code == "network" || code == "timeout"

// Scoped to one visible profile and one operation (sync or IMAP IDLE).
internal class InboxRetry {
    private var nextMs = 2_000L

    fun reset() { nextMs = 2_000L }

    fun afterFailure(transient: Boolean, intervalMinutes: Int): Long {
        if (!transient) {
            reset()
            return intervalMinutes * 60_000L
        }
        val delay = nextMs
        nextMs = minOf(nextMs * 2, 60_000L)
        return delay
    }
}
