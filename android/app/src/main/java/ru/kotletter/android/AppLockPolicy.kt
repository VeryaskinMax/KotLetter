package ru.kotletter.android

// Process-local only. Never restore an authorization from a Bundle, settings or an Intent.
internal class AppLockPolicy {
    private var authorized = false
    private var awaySince: Long? = null

    fun authenticated() {
        authorized = true
        awaySince = null
    }

    fun leave(now: Long) {
        if (awaySince == null) awaySince = now
    }

    fun enter(now: Long, delaySeconds: Int): Boolean {
        val left = awaySince
        awaySince = null
        if (left != null && (now < left || now - left >= delaySeconds * 1000L)) authorized = false
        return authorized
    }

    fun reset() {
        authorized = false
        awaySince = null
    }

    companion object {
        val delays = listOf(0, 30, 60, 300)
        fun validDelay(value: Int) = value.takeIf { it in delays } ?: 0
        fun hideScreenshots(restricted: Boolean, locked: Boolean, enabled: Boolean, sdk: Int) =
            restricted || locked || (enabled && sdk < 33)
    }
}
