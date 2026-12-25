package ru.kotletter.android

import org.json.JSONObject

// Only allowlisted codes cross into history. Never persist native diagnostics,
// resource IDs or account details in these preferences.
internal enum class CheckFailure { NETWORK, AUTH, OTHER }

internal enum class GmailCheck {
    UNCHANGED, MISSING, INVALID, PENDING, INCOMPLETE, UNAVAILABLE, MISMATCH, SERVER, REVISION, LOCAL;

    companion object {
        fun parse(code: String): GmailCheck? = entries.find { it.name.equals(code, ignoreCase = true) }
    }
}

internal data class FullGmailCheck(val at: Long, val duration: Long, val reason: GmailCheck)

internal data class SyncHistory(
    val succeededAt: Long = 0,
    val elapsedMs: Long? = null,
    val received: Int? = null,
    val failedAt: Long = 0,
    val failure: CheckFailure? = null,
    val lastFull: FullGmailCheck? = null,
) {
    fun completed(at: Long, duration: Long?, count: Int?, error: CheckFailure?, gmail: GmailCheck? = null): SyncHistory {
        if (error != null) return copy(failedAt = at, failure = error)
        val ms = duration?.takeIf { it >= 0 }
        // A later automatic quick check must not erase the explanation of a slow pass.
        val full = when {
            gmail == null -> null
            gmail == GmailCheck.UNCHANGED || ms == null -> lastFull
            else -> FullGmailCheck(at, ms, gmail)
        }
        return SyncHistory(at, ms, count?.takeIf { it >= 0 }, lastFull = full)
    }

    fun encode(): String = JSONObject()
        .put("ok", succeededAt).put("ms", elapsedMs).put("count", received)
        .put("fullAt", lastFull?.at).put("fullMs", lastFull?.duration).put("fullReason", lastFull?.reason?.name)
        .put("failed", failedAt).put("reason", failure?.name).toString()

    companion object {
        fun decode(value: String?): SyncHistory {
            if (value == null) return SyncHistory()
            return try {
                val data = JSONObject(value)
                val full = GmailCheck.parse(data.optString("fullReason"))?.let {
                    FullGmailCheck(data.optLong("fullAt"), data.optLong("fullMs", -1), it)
                }?.takeIf { it.at in 1..data.optLong("ok") && it.duration >= 0 && it.reason != GmailCheck.UNCHANGED }
                SyncHistory(
                    data.optLong("ok").coerceAtLeast(0),
                    data.optLong("ms", -1).takeIf { it >= 0 },
                    data.optInt("count", -1).takeIf { it >= 0 },
                    data.optLong("failed").coerceAtLeast(0),
                    CheckFailure.entries.find { it.name == data.optString("reason") },
                    full,
                )
            } catch (_: Exception) { SyncHistory() }
        }
    }
}
