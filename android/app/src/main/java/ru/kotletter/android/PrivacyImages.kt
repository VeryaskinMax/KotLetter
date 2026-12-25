package ru.kotletter.android

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.util.LruCache
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.testTagsAsResourceId
import androidx.compose.ui.unit.dp
import androidx.core.content.edit
import bridge.Bridge
import java.io.ByteArrayOutputStream
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext

private fun boundsOf(data: ByteArray): BitmapFactory.Options {
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(data, 0, data.size, options)
    return options
}

internal fun displayableImage(data: ByteArray): Boolean {
    val bounds = boundsOf(data)
    return bounds.outWidth in 1..8192 && bounds.outHeight in 1..8192 &&
        bounds.outWidth.toLong() * bounds.outHeight <= 16_000_000
}

// Shared by activities. The disk dispatcher serializes writes and opt-out
// cleanup, while unrelated domains can still be downloaded in parallel.
internal object SenderLogoCache {
    private class Entry(val bitmap: Bitmap?, val until: Long)
    private val recent = LruCache<String, Entry>(128)
    private val locks = Array(3) { Mutex() }
    private val diskIO = Dispatchers.IO.limitedParallelism(1)
    private val cleanup = CoroutineScope(SupervisorJob() + diskIO)
    // The retry marker belongs to this device. It contains no sender, profile,
    // file name or error text and is independent of the imported logo setting.
    private const val PENDING = "sender_icon_cleanup_pending"
    private fun privacy(context: Context) = context.getSharedPreferences("device_privacy", Context.MODE_PRIVATE)
    private fun pending(context: Context) = privacy(context).getBoolean(PENDING, false)
    private var disk: SenderIconDisk? = null
    private fun store(context: Context) = disk ?: SenderIconDisk(context.cacheDir) {
        pending(context)
    }.also { disk = it }
    var generation by mutableIntStateOf(0)
        private set
    var cleanupFailed by mutableStateOf(false)
        private set
    @Volatile private var clearing: Job? = null
    private var requests: bridge.LogoSession? = null

    @Synchronized private fun session(context: Context, start: Int): bridge.LogoSession? {
        if (start != generation || pending(context)) return null
        val prefs = context.getSharedPreferences("android_settings", Context.MODE_PRIVATE)
        val policy = ImagePolicy.fromSetting(prefs.getString("mail_images", null))
        if (!policy.allowLogos(prefs.getBoolean("sender_logos", false))) return null
        return requests ?: Bridge.newLogoSession().also { requests = it }
    }

    @Synchronized fun resume(context: Context) {
        if (pending(context) && clearing?.isActive != true) clear(context)
    }

    @Synchronized fun clear(context: Context): Job {
        val start = ++generation
        val prefs = privacy(context)
        prefs.edit { putBoolean(PENDING, true) }
        requests?.close()
        requests = null
        recent.evictAll()
        cleanupFailed = false
        return cleanup.launch {
            val done = runCatching { store(context).clear() }.getOrDefault(false)
            withContext(Dispatchers.Main.immediate) {
                // An earlier clear must not unlock a newer opt-out.
                synchronized(this@SenderLogoCache) {
                    if (start == generation) {
                        if (done) prefs.edit { remove(PENDING) }
                        cleanupFailed = !done
                    }
                }
            }
        }.also { clearing = it }
    }

    private fun online(context: Context): Boolean {
        val manager = context.getSystemService(ConnectivityManager::class.java)
        return manager.getNetworkCapabilities(manager.activeNetwork)
            ?.hasCapability(NetworkCapabilities.NET_CAPABILITY_VALIDATED) == true
    }

    suspend fun load(context: Context, domain: String, show: (Bitmap) -> Unit) {
        val start = generation
        val lock = locks[(domain.hashCode() and Int.MAX_VALUE) % locks.size]
        lock.withLock {
            clearing?.join()
            if (start != generation || pending(context)) return
            val now = System.currentTimeMillis()
            val hit = recent.get(domain)
            if (hit != null && now < hit.until) {
                hit.bitmap?.let(show)
                return
            }
            val saved = withContext(diskIO) {
                runCatching { store(context).read(domain, now) }.getOrNull()
            }
            val icon = saved?.png?.let { withContext(Dispatchers.Default) { decode(it, cached = true) } }
            if (start != generation) return
            icon?.let(show) // Even an expired icon is useful while offline or refreshing.
            val until = maxOf(if (icon != null) saved.freshUntil else 0L, saved?.retryAfter ?: 0L)
            if (now < until) {
                recent.put(domain, Entry(icon, until))
                return
            }
            if (!online(context)) return
            val image = withContext(Dispatchers.IO) {
                session(context, start)?.fetch(domain)?.let { decode(it, cached = false) }
            }
            if (generation != start) return
            // Going offline is not evidence that this domain has no icon.
            if (image == null && !online(context)) return
            val ttl = if (image != null) SenderIconDisk.WEEK else SenderIconDisk.HOUR
            recent.put(domain, Entry(image ?: icon, System.currentTimeMillis() + ttl))
            image?.let(show)
            // Scrolling the sender off screen must not cancel a pending save
            // after the memory entry has already been published.
            withContext(diskIO + NonCancellable) {
                if (generation != start) return@withContext
                runCatching {
                    val png = image?.let {
                        val output = ByteArrayOutputStream()
                        if (!it.compress(Bitmap.CompressFormat.PNG, 100, output)) return@runCatching
                        output.toByteArray()
                    }
                    store(context).save(domain, png)
                }
            }
        }
    }

    private fun decode(bytes: ByteArray, cached: Boolean): Bitmap? {
        if (bytes.isEmpty() || bytes.size > 512 * 1024) return null
        val options = boundsOf(bytes)
        val dimension = maxOf(options.outHeight, options.outWidth)
        if (options.outWidth <= 0 || options.outHeight <= 0 || dimension > 4096) return null
        if (cached && (options.outMimeType != "image/png" || dimension > 96)) return null
        options.inJustDecodeBounds = false
        options.inSampleSize = 1
        while (dimension > 96 * options.inSampleSize) options.inSampleSize *= 2
        return BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
    }
}

@Composable
internal fun SenderLogo(address: String) {
    val settings = LocalSettings.current
    if (BuildConfig.DEMO || !settings.imagePolicy.allowLogos(settings.downloadLogos) || SenderLogoCache.cleanupFailed) return
    val domain = address.substringAfterLast('@', "").trim().lowercase()
    if (domain.isEmpty()) return
    val app = LocalContext.current.applicationContext
    key(domain, SenderLogoCache.generation) {
        val logo by produceState<Bitmap?>(null, app, domain) {
            SenderLogoCache.load(app, domain) { value = it }
        }
        logo?.let {
            Image(it.asImageBitmap(), contentDescription = null,
                modifier = Modifier.semantics { testTagsAsResourceId = true }.testTag("sender_logo")
                    .size(46.dp).clip(CircleShape).background(Color.White).padding(7.dp))
        }
    }
}
