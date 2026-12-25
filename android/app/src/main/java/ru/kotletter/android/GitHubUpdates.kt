package ru.kotletter.android

import android.util.JsonReader
import android.util.JsonToken
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.io.InterruptedIOException
import java.net.CookieHandler
import java.net.URI
import java.security.MessageDigest
import java.util.concurrent.CancellationException
import javax.net.ssl.HttpsURLConnection

internal data class AndroidRelease(val version: String, val url: String, val size: Long, val sha256: String)
internal class InvalidUpdate : IOException()

internal object GitHubUpdates {
    private const val REPOSITORY = "VeryaskinMax/KotLetter"
    private const val FEED = "https://api.github.com/repos/$REPOSITORY/releases?per_page=100"
    private const val BASE = "https://github.com/$REPOSITORY/releases/download"
    private const val MAX_APK = 128L * 1024 * 1024
    private const val MAX_FEED = 8L * 1024 * 1024
    private val digest = Regex("[0-9a-f]{64}")
    private val stable = Regex("(0|[1-9][0-9]{0,8})(\\.(0|[1-9][0-9]{0,8})){2}")

    private fun newer(candidate: String, current: String): Boolean {
        if (!stable.matches(candidate) || !stable.matches(current)) return false
        val a = candidate.split('.')
        val b = current.split('.')
        for (i in a.indices) {
            val order = a[i].toInt().compareTo(b[i].toInt())
            if (order != 0) return order > 0
        }
        return false
    }

    private fun asset(version: String) = "KotLetter-$version-arm64.apk"

    private fun valid(release: AndroidRelease) = with(release) {
        stable.matches(version) && size in 1..MAX_APK && digest.matches(sha256) &&
            (url == "$BASE/v$version/${asset(version)}" || url == "$BASE/android-v$version/${asset(version)}")
    }

    internal fun validFor(release: AndroidRelease, installed: String) =
        valid(release) && newer(release.version, installed)

    // The latest desktop release need not contain an Android build.
    fun latest(installed: String): AndroidRelease? =
        fetch(FEED, MAX_FEED, apk = false) { select(it, installed) }

    private data class Asset(
        var name: String = "", var state: String = "", var url: String = "",
        var size: Long = 0, var hash: String = "",
    )

    private inline fun JsonReader.fields(read: (String) -> Unit) {
        val keys = mutableSetOf<String>()
        beginObject()
        while (hasNext()) {
            val key = nextName()
            if (!keys.add(key)) throw InvalidUpdate()
            read(key)
        }
        endObject()
    }

    private fun JsonReader.assetInfo() = Asset().also { item ->
        fields { key ->
            when {
                key == "name" -> item.name = nextString()
                key == "state" -> item.state = nextString()
                key == "browser_download_url" -> item.url = nextString()
                key == "size" && peek() == JsonToken.NUMBER -> item.size = nextString().toLongOrNull() ?: 0
                key == "digest" && peek() == JsonToken.STRING -> item.hash = nextString()
                else -> skipValue()
            }
        }
    }

    private fun JsonReader.candidate(current: String): AndroidRelease? {
        var tag = ""
        var draft: Boolean? = null
        var prerelease: Boolean? = null
        var assets: List<Asset>? = null
        fields {
            when (it) {
                "tag_name" -> tag = nextString()
                "draft" -> draft = nextBoolean()
                "prerelease" -> prerelease = nextBoolean()
                "assets" -> {
                    beginArray()
                    assets = buildList {
                        while (hasNext()) {
                            if (size >= 1000) throw InvalidUpdate()
                            add(assetInfo())
                        }
                    }
                    endArray()
                }
                else -> skipValue()
            }
        }
        if (tag.isBlank() || draft == null || prerelease == null || assets == null) throw InvalidUpdate()
        if (draft == true || prerelease == true) return null
        val version = when {
            tag.startsWith("android-v") -> tag.removePrefix("android-v")
            tag.startsWith("v") -> tag.removePrefix("v")
            else -> return null
        }
        if (!newer(version, current)) return null
        val matches = assets.orEmpty().filter { it.name == asset(version) }
        if (matches.isEmpty() && tag.startsWith("v")) return null
        val apk = matches.singleOrNull() ?: throw InvalidUpdate()
        if (apk.state != "uploaded" || !apk.hash.startsWith("sha256:") ||
            apk.url != "$BASE/$tag/${apk.name}") throw InvalidUpdate()
        return AndroidRelease(version, apk.url, apk.size, apk.hash.removePrefix("sha256:"))
            .also { if (!valid(it)) throw InvalidUpdate() }
    }

    internal fun select(input: InputStream, installed: String): AndroidRelease? {
        if (!stable.matches(installed)) throw InvalidUpdate()
        try {
            return JsonReader(input.reader(Charsets.UTF_8)).use { reader ->
                reader.beginArray()
                var best: AndroidRelease? = null
                var count = 0
                while (reader.hasNext()) {
                    if (++count > 100) throw InvalidUpdate()
                    best = reader.candidate(best?.version ?: installed) ?: best
                }
                reader.endArray()
                if (reader.peek() != JsonToken.END_DOCUMENT) throw InvalidUpdate()
                best
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: RuntimeException) {
            throw InvalidUpdate()
        }
    }

    fun download(release: AndroidRelease, file: File, progress: (Int) -> Unit) {
        if (!valid(release)) throw InvalidUpdate()
        var complete = false
        try {
            fetch(release.url, release.size, apk = true) { input ->
                val hash = MessageDigest.getInstance("SHA-256")
                val buffer = ByteArray(64 * 1024)
                var written = 0L
                var last = 0
                file.outputStream().use { output ->
                    while (true) {
                        val count = input.read(buffer)
                        if (count < 0) break
                        output.write(buffer, 0, count)
                        hash.update(buffer, 0, count)
                        written += count
                        val percent = (written * 100 / release.size).toInt()
                        if (percent > last && percent < 100) {
                            progress(percent)
                            last = percent
                        }
                    }
                    if (written != release.size ||
                        hash.digest().joinToString("") { "%02x".format(it) } != release.sha256) throw InvalidUpdate()
                }
            }
            progress(100)
            complete = true
        } finally {
            if (!complete) file.delete()
        }
    }

    // Follow only GitHub's single signed release-asset redirect. Never persist the temporary URL.
    internal fun safeRedirect(value: String): Boolean = runCatching {
        val uri = URI(value)
        uri.scheme == "https" && uri.rawAuthority == "release-assets.githubusercontent.com" &&
            uri.rawFragment == null && uri.rawPath.matches(Regex("/github-production-release-asset/1499815218/[0-9a-f-]{36}"))
    }.getOrDefault(false)

    private fun <T> fetch(url: String, limit: Long, apk: Boolean, read: (InputStream) -> T): T {
        val start = System.nanoTime()
        val timeout = if (apk) 300_000L else 35_000L
        fun checkTime() {
            if (Thread.currentThread().isInterrupted || (System.nanoTime() - start) / 1_000_000 > timeout)
                throw InterruptedIOException()
        }
        var target = url
        while (true) {
            checkTime()
            // URLConnection uses a process-wide cookie handler. Never inherit a cookie jar.
            if (CookieHandler.getDefault() != null) throw IOException()
            val connection = URI(target).toURL().openConnection() as HttpsURLConnection
            try {
                connection.instanceFollowRedirects = false
                connection.useCaches = false
                connection.connectTimeout = 12_000
                connection.readTimeout = 20_000
                connection.setRequestProperty("Accept-Encoding", "identity")
                connection.setRequestProperty("Accept", if (apk) "application/octet-stream" else "application/vnd.github+json")
                connection.setRequestProperty("User-Agent", "KotLetter-Android")
                when (connection.responseCode) {
                    200 -> Unit
                    301, 302, 303, 307, 308 -> {
                        val next = connection.getHeaderField("Location") ?: throw InvalidUpdate()
                        if (!apk || target != url || !safeRedirect(next)) throw InvalidUpdate()
                        target = next
                        continue
                    }
                    else -> throw IOException()
                }
                val length = connection.contentLengthLong
                if (length > limit || (apk && length >= 0 && length != limit)) throw InvalidUpdate()
                return connection.inputStream.use { stream ->
                    val bounded = object : InputStream() {
                        var remaining = limit
                        override fun read(): Int {
                            checkTime()
                            val value = stream.read()
                            if (value != -1 && --remaining < 0) throw InvalidUpdate()
                            return value
                        }
                        override fun read(b: ByteArray, off: Int, len: Int): Int {
                            checkTime()
                            val count = stream.read(b, off, len)
                            if (count > 0) {
                                remaining -= count
                                if (remaining < 0) throw InvalidUpdate()
                            }
                            return count
                        }
                    }
                    read(bounded)
                }
            } finally {
                connection.disconnect()
            }
        }
    }
}
