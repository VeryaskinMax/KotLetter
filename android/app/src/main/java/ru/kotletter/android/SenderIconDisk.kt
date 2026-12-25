package ru.kotletter.android

import java.io.File
import java.nio.file.Files
import java.nio.file.LinkOption.NOFOLLOW_LINKS
import java.nio.file.StandardCopyOption.ATOMIC_MOVE
import java.nio.file.StandardCopyOption.REPLACE_EXISTING
import java.security.MessageDigest

// All calls run on the cache's serial I/O dispatcher. A missing or evicted
// directory is normal on Android. Never put a domain or address in a path.
internal class SenderIconDisk(cacheDir: File, private val cleanupPending: () -> Boolean = { false }) {
    private val directory = File(cacheDir, "sender-icons")
    private var writes = 0

    private fun key(domain: String) = MessageDigest.getInstance("SHA-256")
        .digest(domain.toByteArray()).joinToString("") { "%02x".format(it) }

    data class Entry(val png: ByteArray?, val freshUntil: Long, val retryAfter: Long)

    fun read(domain: String, now: Long): Entry {
        if (cleanupPending()) return Entry(null, 0, 0)
        val name = key(domain)
        val file = File(directory, "$name.png")
        fun expires(f: File, ttl: Long): Long {
            val updated = f.lastModified()
            return if (updated in 1..now) updated + ttl else 0L
        }
        if (!Files.isDirectory(directory.toPath(), NOFOLLOW_LINKS)) return Entry(null, 0, 0)
        val png = if (Files.isRegularFile(file.toPath(), NOFOLLOW_LINKS) && file.length() in 1..MAX_BYTES)
            file.readBytes() else null
        val miss = File(directory, "$name.miss")
        return Entry(png, expires(file, WEEK),
            if (Files.isRegularFile(miss.toPath(), NOFOLLOW_LINKS)) expires(miss, HOUR) else 0L)
    }

    fun save(domain: String, png: ByteArray?) {
        if (cleanupPending()) return
        if (png != null && png.size.toLong() !in 1..MAX_BYTES) return
        if (!directory.mkdir() && !Files.isDirectory(directory.toPath(), NOFOLLOW_LINKS)) return
        val name = key(domain)
        val miss = File(directory, "$name.miss")
        val target = if (png == null) miss else File(directory, "$name.png")
        val temp = File.createTempFile("icon-", ".tmp", directory)
        try {
            temp.writeBytes(png ?: byteArrayOf())
            Files.move(temp.toPath(), target.toPath(), ATOMIC_MOVE, REPLACE_EXISTING)
            if (png != null) miss.delete()
        } finally {
            temp.delete()
        }
        // Include negative entries and abandoned temporary files in the limit.
        if (writes++ % 32 == 0) {
            directory.listFiles()?.sortedByDescending { it.lastModified() }?.drop(480)?.forEach { it.delete() }
        }
    }

    // An absent cache is already clean. A failed list or delete must not make
    // old icons eligible for display again. Never walk through a symbolic link.
    fun clear(): Boolean {
        val path = directory.toPath()
        if (Files.isDirectory(path, NOFOLLOW_LINKS)) directory.listFiles()?.forEach { it.delete() }
        directory.delete()
        return Files.notExists(path, NOFOLLOW_LINKS)
    }

    companion object {
        const val HOUR = 3_600_000L
        const val WEEK = 7 * 24 * HOUR
        private const val MAX_BYTES = 64L * 1024
    }
}
