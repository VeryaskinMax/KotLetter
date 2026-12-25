package ru.kotletter.android

internal enum class ImagePolicy {
    ALWAYS, ASK, NEVER;

    fun allowImages(requested: Boolean): Boolean = this == ALWAYS || (this == ASK && requested)
    fun allowLogos(optIn: Boolean): Boolean = optIn && this != NEVER

    companion object {
        fun fromSetting(saved: String?) = entries.firstOrNull { it.name == saved } ?: ASK
    }
}
