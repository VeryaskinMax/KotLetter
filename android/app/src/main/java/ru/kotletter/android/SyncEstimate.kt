package ru.kotletter.android

import kotlin.math.ceil

// Skipped UIDs count towards the server total, but have no local message.
internal fun allMessagesAccountedFor(server: Int, loaded: Int, skipped: Int): Boolean =
    loaded >= 0 && skipped >= 0 && server >= loaded && server - loaded == skipped

internal fun estimateSeconds(remaining: Int, processed: Int, elapsedMs: Long): Long? {
    if (remaining == 0) return 0L
    if (remaining < 0 || processed < 5 || elapsedMs <= 0L) return null
    // Use only the active run's sample. A positive remainder needs at least one second on screen.
    return ceil(elapsedMs.toDouble() * remaining / processed / 1_000).toLong()
}

// Estimates can round down to minutes after an hour. Measured times keep
// the seconds so the displayed duration still advances every second.
internal fun durationText(seconds: Long, english: Boolean, showSecondsWithHours: Boolean): String {
    val minutes = seconds / 60
    fun twoDigits(value: Long) = (value % 60).toString().padStart(2, '0')
    val h = if (english) "h" else "ч"
    val m = if (english) "min" else "мин"
    val s = if (english) "s" else "с"
    if (minutes == 0L) return "$seconds $s"
    if (minutes < 60) return "$minutes $m ${twoDigits(seconds)} $s"
    val hoursAndMinutes = "${minutes / 60} $h ${twoDigits(minutes)} $m"
    return if (showSecondsWithHours) {
        "$hoursAndMinutes ${twoDigits(seconds)} $s"
    } else {
        hoursAndMinutes
    }
}

internal fun estimateText(seconds: Long, english: Boolean = false) =
    durationText(seconds, english, showSecondsWithHours = false)

internal fun elapsedText(ms: Long, english: Boolean) =
    durationText(ms / 1_000, english, showSecondsWithHours = true)
