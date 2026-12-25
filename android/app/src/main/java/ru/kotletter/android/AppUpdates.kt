package ru.kotletter.android

import android.content.Context
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.edit
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.runInterruptible
import kotlinx.coroutines.withContext
import java.io.File

internal enum class UpdateStep { IDLE, CHECKING, DOWNLOADING, VERIFYING }

internal class AppUpdates(private val app: Context, private val scope: CoroutineScope) {
    private val prefs = app.getSharedPreferences("app_updates", Context.MODE_PRIVATE)
    private val base = File(app.cacheDir, "updates")
    private val apk = File(base, "verified/KotLetter.apk")
    private val partial = File(base, "incoming.apk")
    val supported = UpdatePackage.supported(app)
    var automatic by mutableStateOf(supported && prefs.getBoolean("automatic", true))
        private set
    var release by mutableStateOf(if (supported) cached() else null)
        private set
    var ready by mutableStateOf(release != null && apk.isFile)
        private set
    var step by mutableStateOf(UpdateStep.IDLE)
        private set
    var percent by mutableStateOf(0)
        private set
    var problem by mutableStateOf<Int?>(null)
        private set
    var checked by mutableStateOf(false)
        private set
    private var background = false
    private var job: Job? = null

    init {
        partial.delete()
        if (!ready) apk.delete()
    }

    private fun cached(): AndroidRelease? {
        val candidate = AndroidRelease(
            prefs.getString("version", null) ?: return null,
            prefs.getString("url", null) ?: return null,
            prefs.getLong("size", 0),
            prefs.getString("digest", null) ?: return null,
        )
        return candidate.takeIf { GitHubUpdates.validFor(it, BuildConfig.VERSION_NAME) }
    }

    fun setAutomaticChecks(enabled: Boolean) {
        automatic = supported && enabled
        prefs.edit { putBoolean("automatic", automatic) }
        if (!automatic && background) job?.cancel()
    }

    fun check(manual: Boolean) {
        if (!supported || step != UpdateStep.IDLE) return
        val now = System.currentTimeMillis()
        if (!manual && (!automatic || now - prefs.getLong("attempt", 0) in 0L until 86_400_000L)) return
        prefs.edit { putLong("attempt", now) }
        background = !manual
        checked = false
        step = UpdateStep.CHECKING
        problem = null
        job = scope.launch {
            try {
                val next = runInterruptible(Dispatchers.IO) { GitHubUpdates.latest(BuildConfig.VERSION_NAME) }
                if (next != release) {
                    apk.delete()
                    ready = false
                }
                release = next
                checked = true
                prefs.edit {
                    putString("version", next?.version)
                    putString("url", next?.url)
                    putLong("size", next?.size ?: 0L)
                    putString("digest", next?.sha256)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (manual) problem = R.string.update_check_error
            } finally {
                background = false
                step = UpdateStep.IDLE
            }
        }
    }

    fun download() {
        val target = release ?: return
        if (step != UpdateStep.IDLE || ready) return
        percent = 0
        problem = null
        step = UpdateStep.DOWNLOADING
        job = scope.launch {
            try {
                runInterruptible(Dispatchers.IO) {
                    apk.parentFile!!.mkdirs()
                    GitHubUpdates.download(target, partial) { percent = it.coerceIn(0, 100) }
                }
                step = UpdateStep.VERIFYING
                withContext(Dispatchers.IO) {
                    UpdatePackage.verify(app, partial, target)
                    if (!partial.renameTo(apk)) throw java.io.IOException()
                }
                ready = true
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                problem = if (e is InvalidUpdate) R.string.update_invalid else R.string.update_download_error
            } finally {
                partial.delete()
                step = UpdateStep.IDLE
            }
        }
    }

    fun cancelDownload() {
        if (step == UpdateStep.DOWNLOADING) job?.cancel()
    }

    fun installerFailed() { problem = R.string.update_installer_error }

    suspend fun installerIntent(): android.content.Intent? {
        val target = release ?: return null
        if (!ready || step != UpdateStep.IDLE) return null
        problem = null
        step = UpdateStep.VERIFYING
        return try {
            withContext(Dispatchers.IO) { UpdatePackage.verify(app, apk, target) }
            UpdatePackage.installer(app, apk)
        } catch (e: CancellationException) {
            throw e
        } catch (e: android.content.ActivityNotFoundException) {
            installerFailed()
            null
        } catch (e: Exception) {
            ready = false
            apk.delete()
            problem = R.string.update_invalid
            null
        } finally {
            step = UpdateStep.IDLE
        }
    }
}
