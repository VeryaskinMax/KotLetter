package ru.kotletter.android

import java.io.IOException
import java.net.URL
import java.net.URLStreamHandler
import java.nio.file.Files
import java.util.concurrent.CancellationException
import javax.net.ssl.HttpsURLConnection

private const val BASE = "https://github.com/VeryaskinMax/KotLetter/releases/download"
private const val SHA = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" // abc
private const val CDN = "https://release-assets.githubusercontent.com/github-production-release-asset/1499815218/" +
    "28a10900-cd4b-401b-9506-793100e5ccb8?signature=test"

private fun release(version: String, prefix: String = "android-v", apk: Boolean = true): String {
    val tag = prefix + version
    val file = "KotLetter-$version-arm64.apk"
    val asset = """{"name":"$file","size":3,"state":"uploaded","digest":"sha256:$SHA",
        "browser_download_url":"$BASE/$tag/$file"}"""
    return """{"draft":false,"prerelease":false,"assets":[{"name":"Mac.dmg","digest":null}
        ${if (apk) ",$asset" else ""}],"tag_name":"$tag"}"""
}

private fun select(vararg items: String) =
    GitHubUpdates.select(items.joinToString(",", "[", "]").byteInputStream(), "1.3.0")

private inline fun rejects(block: () -> Unit) {
    try {
        block()
        error("Invalid update was accepted")
    } catch (_: IOException) {}
}

// This standalone JVM test uses the same HttpURLConnection paths as the app without making requests.
private class Response(url: URL, private val data: String, val redirect: String? = null) : HttpsURLConnection(url) {
    override fun getResponseCode() = if (redirect == null) 200 else 302
    override fun getInputStream() = data.byteInputStream()
    override fun getHeaderField(name: String?) = if (name == "Location") redirect else null
    override fun getContentLengthLong() = -1L
    override fun getCipherSuite() = "test"
    override fun getLocalCertificates() = null
    override fun getServerCertificates() = null
    override fun connect() = Unit
    override fun disconnect() = Unit
    override fun usingProxy() = false
}

fun main() {
    val old = release("1.2.6", "v")
    val next = release("1.3.1")
    val current = release("1.3.0", "v")
    val later = release("1.3.10")
    val ignored = arrayOf(
        release("2.0.0", "v", false), release("2.0.0", "mac-v"), release("2.0.0-beta"),
        release("2.0.0").replace("\"draft\":false", "\"draft\":true"),
        release("2.0.0").replace("\"prerelease\":false", "\"prerelease\":true"),
        release("1.03.2"), release("2.0"), release("2.0.0.0"), release("99999999999999.0.0"),
    )
    check(select(*ignored, current, old) == null)
    check(select(*ignored, later, next, release("1.3.9", "v"))?.version == "1.3.10")
    check(select(next, later, release("1.4.0", "v"))?.version == "1.4.0")
    val build = checkNotNull(select(next))
    check(build == AndroidRelease("1.3.1", "$BASE/android-v1.3.1/KotLetter-1.3.1-arm64.apk", 3, SHA))
    check(GitHubUpdates.validFor(build, "1.3.0"))
    check(!GitHubUpdates.validFor(build, "1.3.1"))
    check(!GitHubUpdates.validFor(build, "1.4.0"))
    check(!GitHubUpdates.validFor(build.copy(size = 0), "1.3.0"))
    check(!GitHubUpdates.validFor(build.copy(url = build.url + "?file=evil"), "1.3.0"))
    check(!GitHubUpdates.validFor(build.copy(sha256 = "0"), "1.3.0"))
    for ((before, after) in listOf(
        "https://" to "http://", "github.com" to "github.com.evil.test",
        "$BASE/android-v1.3.1/" to "$BASE/v1.3.1/", "uploaded" to "pending",
        "sha256:" to "sha1:", SHA to "aa", "size\":3" to "size\":0", "size\":3" to "size\":134217729",
        "size\":3" to "size\":\"3\"", "draft\":false" to "draft\":\"false\"",
        "draft\":false" to "draft\":false,\"draft\":true",
    )) rejects { select(next.replace(before, after)) }
    rejects { select(release("1.3.1", apk = false)) }
    rejects { select(next.dropLast(3)) }
    rejects { select(*Array(101) { current }) }
    check(GitHubUpdates.safeRedirect(CDN))
    for (unsafe in listOf(
        CDN.replace("https:", "http:"), CDN.replace(".com/", ".com@evil.test/"),
        CDN.replace(".com/", ".com.evil.test/"), CDN.replace(".com/", ".com:8888/"),
        CDN.replace("1499815218", "22"), CDN + "#frag", "//example.test", "%%%bad",
    )) check(!GitHubUpdates.safeRedirect(unsafe))
    println("PASS stable tags, numeric ordering, mixed platforms, persisted metadata and redirect boundaries")

    var data = "abc"
    var redirect = CDN
    URL.setURLStreamHandlerFactory { scheme ->
        if (scheme != "https") return@setURLStreamHandlerFactory null
        object : URLStreamHandler() {
            override fun openConnection(url: URL) = when (url.toString()) {
                build.url -> Response(url, "", redirect)
                CDN -> Response(url, data)
                else -> error("Unexpected destination")
            }
        }
    }
    val dir = Files.createTempDirectory("kotletter-update-test-").toFile()
    val file = dir.resolve("test.apk")
    try {
        val progress = mutableListOf<Int>()
        GitHubUpdates.download(build, file) { progress.add(it) }
        check(file.readText() == "abc" && progress.last() == 100)
        for (wrong in listOf("ab", "abcd", "xyz")) {
            data = wrong
            rejects { GitHubUpdates.download(build, file) { check(it != 100) } }
            check(!file.exists())
        }
        data = "abc"
        try {
            GitHubUpdates.download(build, file) { throw CancellationException() }
            error("Ignored cancellation")
        } catch (_: CancellationException) {}
        check(!file.exists())
        redirect = "https://evil.test"
        rejects { GitHubUpdates.download(build, file) {} }
        check(!file.exists())
    } finally {
        file.delete()
        dir.delete()
    }
    println("PASS bounded download, digest, size, cancellation, cleanup and unsafe redirect rejection")
}
