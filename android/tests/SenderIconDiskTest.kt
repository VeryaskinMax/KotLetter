package ru.kotletter.android

import java.io.File
import java.nio.file.Files

fun main() {
    val root = Files.createTempDirectory("sender-icons-test").toFile()
    try {
        val domain = "letters.example.test"
        val png = byteArrayOf(1, 2, 3)
        val first = SenderIconDisk(root)
        val now = System.currentTimeMillis()
        check(first.read(domain, now).png == null)
        first.save(domain, png)
        val files = File(root, "sender-icons")
        val image = files.listFiles()!!.single()
        check(image.name.matches(Regex("[0-9a-f]{64}\\.png")))
        val store = SenderIconDisk(root)
        val stamp = image.lastModified()
        val saved = store.read(domain, stamp)
        check(saved.png!!.contentEquals(png))
        check(saved.freshUntil == stamp + 7 * 24 * 3_600_000L)
        check(store.read("different.example.test", now).png == null)
        check(store.read(domain, stamp - 1000).freshUntil == 0L)
        val expired = store.read(domain, stamp + SenderIconDisk.WEEK + 1)
        check(expired.png!!.contentEquals(png))
        store.save(domain, null)
        val miss = files.listFiles()!!.single { it.extension == "miss" }
        val fallback = store.read(domain, miss.lastModified())
        check(fallback.retryAfter == miss.lastModified() + 3_600_000L)
        check(fallback.png!!.contentEquals(png))
        store.save(domain, byteArrayOf(4))
        check(!miss.exists() && image.readBytes().contentEquals(byteArrayOf(4)))
        image.writeBytes(ByteArray(65537))
        check(store.read(domain, now).png == null)
        image.delete()
        val outside = File(root, "outside").apply { writeBytes(png) }
        Files.createSymbolicLink(image.toPath(), outside.toPath())
        check(store.read(domain, now).png == null)
        check(store.clear())
        check(!files.exists() && outside.readBytes().contentEquals(png))
        check(store.clear()) // Android may already have evicted the cache.

        // A nonempty directory makes deletion fail deterministically, even
        // when tests run as root. Do not recurse into unrelated content.
        val obstacle = File(files, "obstacle")
        check(obstacle.mkdirs())
        val child = File(obstacle, "file").apply { writeBytes(png) }
        check(!store.clear() && child.exists())
        // Simulate a leftover icon and the single persisted retry bit.
        image.writeBytes(png)
        var pending = true
        val reopened = SenderIconDisk(root) { pending }
        check(reopened.read(domain, now).png == null)
        reopened.save(domain, byteArrayOf(42))
        check(image.readBytes().contentEquals(png))
        check(child.delete())
        check(reopened.clear())
        pending = false
        check(!files.exists() && reopened.read(domain, now).png == null)
        reopened.save(domain, png)
        check(reopened.read(domain, now).png!!.contentEquals(png))

        // A link at the directory itself must never be followed.
        check(reopened.clear())
        val elsewhere = File(root, "other").apply { mkdir() }
        val kept = File(elsewhere, "kept.png").apply { writeBytes(png) }
        Files.createSymbolicLink(files.toPath(), elsewhere.toPath())
        check(reopened.clear() && kept.readBytes().contentEquals(png))
        repeat(530) { store.save("d$it.example.test", null) }
        check(files.listFiles()!!.size <= 512)
    } finally {
        root.deleteRecursively()
    }
}
