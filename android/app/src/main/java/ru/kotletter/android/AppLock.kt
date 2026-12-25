package ru.kotletter.android

import android.app.Activity
import android.app.KeyguardManager
import android.content.Context
import android.hardware.biometrics.BiometricManager
import android.hardware.biometrics.BiometricPrompt
import android.os.Build
import android.os.CancellationSignal
import android.os.SystemClock
import android.view.View
import android.view.Window
import android.view.WindowManager
import androidx.activity.result.contract.ActivityResultContracts
import androidx.annotation.RequiresApi
import androidx.compose.runtime.*
import androidx.core.content.edit

private const val STORE = "device_privacy"
private const val ENABLED = "enabled"
private const val SCREENSHOTS = "block_screenshots"
private const val DELAY = "delay_seconds"

internal fun Context.appLockEnabled() =
    !BuildConfig.DEMO && getSharedPreferences(STORE, Context.MODE_PRIVATE).getBoolean(ENABLED, false)

internal class AppLock(private val activity: MainActivity) {
    private val prefs = activity.getSharedPreferences(STORE, Context.MODE_PRIVATE)
    private val session = AppLockPolicy()
    private val keyguard = activity.getSystemService(KeyguardManager::class.java)
    private val dialogs = mutableSetOf<Window>()
    private val root get() = activity.findViewById<View>(android.R.id.content)
    private var started = false
    private var sensitive = 0

    var enabled by mutableStateOf(activity.appLockEnabled())
        private set
    var locked by mutableStateOf(enabled)
        private set
    var delaySeconds by mutableIntStateOf(AppLockPolicy.validDelay(prefs.getInt(DELAY, 0)))
        private set
    var blockScreenshots by mutableStateOf(prefs.getBoolean(SCREENSHOTS, false))
        private set
    var problem by mutableIntStateOf(0)
        private set
    val secureForRecents get() = enabled && Build.VERSION.SDK_INT < 33

    // Never persist a pending operation. A callback from a replaced activity cannot
    // authorize a new one. The legacy credential screen itself stops this activity.
    private enum class Request { OPEN, ENABLE, DISABLE }
    private var pending by mutableStateOf<Request?>(null)
    val busy get() = pending != null
    private var signal: CancellationSignal? = null
    private val credential = activity.registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        if (signal == null && pending != null) finish(it.resultCode == Activity.RESULT_OK)
    }

    fun start() {
        started = true
        val current = activity.appLockEnabled()
        if (enabled != current) session.reset()
        enabled = current
        delaySeconds = AppLockPolicy.validDelay(prefs.getInt(DELAY, 0))
        blockScreenshots = prefs.getBoolean(SCREENSHOTS, false)
        locked = enabled && !session.enter(SystemClock.elapsedRealtime(), delaySeconds)
        secureWindows()
        if (!locked) reveal()
    }

    fun stop() {
        started = false
        cancelBiometrics()
        cover()
    }

    // Quick task switches can pause and resume without ever reaching onStop.
    // Do not invalidate a system credential prompt just because it took focus.
    fun cover() {
        if (!enabled) return
        session.leave(SystemClock.elapsedRealtime())
        // The previous frame must not flash on return before Compose runs. A
        // Compose Dialog is an independent Android window, as is DatePicker.
        if (!locked) root.alpha = 0f
        for (window in dialogs) window.decorView.alpha = 0f
    }

    fun destroy() {
        cancelBiometrics()
        pending = null
        dialogs.clear()
    }

    private fun cancelBiometrics() {
        val running = signal ?: return
        signal = null
        pending = null
        running.cancel()
    }

    fun reveal() {
        root.alpha = 1f
        if (!locked) for (window in dialogs) window.decorView.alpha = 1f
    }

    fun track(dialog: Window): () -> Unit {
        dialogs.add(dialog)
        if (enabled && (!started || locked)) dialog.decorView.alpha = 0f
        if (secure) dialog.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
        return { dialogs.remove(dialog) }
    }

    fun protectScreen(): () -> Unit {
        sensitive++
        secureWindows()
        return { sensitive--; secureWindows() }
    }

    private val secure get() = sensitive > 0 ||
        AppLockPolicy.hideScreenshots(blockScreenshots, locked, enabled, Build.VERSION.SDK_INT)

    fun secureWindows() {
        val flag = WindowManager.LayoutParams.FLAG_SECURE
        val flags = if (secure) flag else 0
        activity.window.setFlags(flags, flag)
        for (window in dialogs) window.setFlags(flags, flag)
    }

    fun setDelay(seconds: Int) {
        if (!enabled || locked || busy || seconds !in AppLockPolicy.delays) return
        prefs.edit { putInt(DELAY, seconds) }
        delaySeconds = seconds
    }

    fun restrictScreenshots(value: Boolean) {
        if (locked || busy || secureForRecents) return
        prefs.edit { putBoolean(SCREENSHOTS, value) }
        blockScreenshots = value
        secureWindows()
    }

    fun unlock() {
        if (locked) authenticate(Request.OPEN, R.string.app_lock_open)
    }

    fun toggle(value: Boolean) {
        if (!locked && value != enabled) {
            if (value) authenticate(Request.ENABLE, R.string.app_lock_enable)
            else authenticate(Request.DISABLE, R.string.app_lock_disable)
        }
    }

    @Suppress("DEPRECATION")
    private fun authenticate(action: Request, title: Int) {
        if (busy || !started || activity.isFinishing) return
        problem = 0
        if (!keyguard.isDeviceSecure) {
            problem = R.string.app_lock_setup
            return
        }
        pending = action
        val text = activity.localized().getString(title)
        try {
            if (Build.VERSION.SDK_INT >= 30) biometrics(text)
            else credential.launch(checkNotNull(keyguard.createConfirmDeviceCredentialIntent(text, "KotLetter")))
        } catch (_: Exception) {
            pending = null
            cancelBiometrics()
            problem = R.string.app_lock_unavailable
        }
    }

    @RequiresApi(30)
    private fun biometrics(title: String) {
        val prompt = BiometricPrompt.Builder(activity)
            .setTitle(title)
            .setAllowedAuthenticators(BiometricManager.Authenticators.BIOMETRIC_STRONG or
                BiometricManager.Authenticators.DEVICE_CREDENTIAL)
            .build()
        val ticket = CancellationSignal()
        signal = ticket
        prompt.authenticate(ticket, activity.mainExecutor, object : BiometricPrompt.AuthenticationCallback() {
            override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) {
                if (signal === ticket) finish(true)
            }

            override fun onAuthenticationError(errorCode: Int, errString: CharSequence) {
                if (signal === ticket) finish(false)
            }
        })
    }

    private fun finish(success: Boolean) {
        val request = pending ?: return
        signal = null
        pending = null
        if (!success || !started || activity.isFinishing || !keyguard.isDeviceSecure || keyguard.isDeviceLocked) {
            problem = R.string.app_lock_cancelled
            return
        }
        if (request != Request.OPEN) {
            enabled = request == Request.ENABLE
            prefs.edit { putBoolean(ENABLED, enabled) }
            MailNotifications.hidePreviews(activity)
            InitialNotice.update(activity, force = true)
        }
        session.authenticated()
        locked = false
        problem = 0
        secureWindows()
        reveal()
    }
}
