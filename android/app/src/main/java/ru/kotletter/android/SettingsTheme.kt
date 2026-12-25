package ru.kotletter.android

import android.content.Context
import android.content.res.Configuration
import android.view.ContextThemeWrapper
import android.view.Window
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.*
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.unit.Density
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.edit
import androidx.core.view.WindowCompat
import java.util.Locale

private const val PREFS = "android_settings"
private const val INTERVAL = "check_minutes"
private const val SYNC_LIMIT = "sync_profile_limit"
private const val GROUPED = "group_conversations"
private const val LANGUAGE = "language"
private const val THEME = "theme"
private const val PAGE_SIZE = "page_size"
private const val OTHER_SIZE = "sender_page_size"

internal val pageSizes = listOf(20, 25, 50, 100, 200)
internal fun Context.messagePageSize(): Int =
    getSharedPreferences(PREFS, Context.MODE_PRIVATE).getInt(PAGE_SIZE, 20).takeIf { it in pageSizes } ?: 20

internal enum class AppLanguage(val locale: Locale, val title: Int) {
    ENGLISH(Locale.US, R.string.language_english),
    RUSSIAN(Locale.forLanguageTag("ru-RU"), R.string.language_russian),
}

internal enum class AppTheme(val title: Int) {
    SYSTEM(R.string.theme_system), LIGHT(R.string.theme_light), DARK(R.string.theme_dark),
}

private fun Context.savedLanguage(): AppLanguage {
    val language = getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(LANGUAGE, null)
    return AppLanguage.entries.find { it.locale.language == language } ?: AppLanguage.ENGLISH
}

internal fun Context.mailLocale(): Locale = savedLanguage().locale

// Jobs and notifications outlive the UI, so read the current preference when
// building each message. The process locale and all other apps are untouched.
internal fun Context.localized(): Context {
    val locale = mailLocale()
    if (resources.configuration.locales[0] == locale) return this
    return createConfigurationContext(Configuration().apply { setLocale(locale) })
}

internal fun Context.groupConversations() =
    getSharedPreferences(PREFS, Context.MODE_PRIVATE).getBoolean(GROUPED, true)

internal fun Context.setGroupConversations(enabled: Boolean) {
    getSharedPreferences(PREFS, Context.MODE_PRIVATE).edit { putBoolean(GROUPED, enabled) }
}

internal val intervals = listOf(15, 30, 60)
internal val scales = listOf(90, 100, 115)

internal fun syncIntervalMinutes(context: Context): Int =
    context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getInt(INTERVAL, 15)
        .takeIf { it in intervals } ?: 15

internal fun syncProfileLimit(context: Context): Int =
    context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getInt(SYNC_LIMIT, SyncQueue.DEFAULT_LIMIT)
        .takeIf { it >= 0 } ?: SyncQueue.DEFAULT_LIMIT

internal enum class Accent(val title: Int, val solid: Color, val link: Color, val darkLink: Color) {
    BLUE(R.string.settings_blue, Color(0xFF315FE8), Color(0xFF2D59D9), Color(0xFF98B7FF)),
    ORANGE(R.string.settings_orange, Color(0xFFC24D0A), Color(0xFFAC450C), Color(0xFFFFB17C)),
    GREEN(R.string.settings_green, Color(0xFF137654), Color(0xFF106B4D), Color(0xFF7BD9B4)),
}

// Only device-wide preferences belong here. Sender, signature and trusted
// endpoints stay inside the encrypted profile, even when the app is offline.
internal class DeviceSettings(context: Context) {
    private val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    var language by mutableStateOf(context.savedLanguage())
        private set
    var theme by mutableStateOf(AppTheme.entries.find { it.name == prefs.getString(THEME, null) } ?: AppTheme.SYSTEM)
        private set
    var accent by mutableStateOf(Accent.entries.find { it.name == prefs.getString("accent", null) } ?: Accent.BLUE)
        private set
    var scalePercent by mutableIntStateOf(prefs.getInt("scale", 100).takeIf { it in scales } ?: 100)
        private set
    var preferText by mutableStateOf(prefs.getBoolean("prefer_text", false))
        private set
    var imagePolicy by mutableStateOf(ImagePolicy.fromSetting(prefs.getString("mail_images", null)))
        private set
    var downloadLogos by mutableStateOf(prefs.getBoolean("sender_logos", false))
        private set
    private val app = context.applicationContext
    init {
        if (!imagePolicy.allowLogos(downloadLogos)) SenderLogoCache.clear(app)
        else SenderLogoCache.resume(app)
    }
    var interval by mutableIntStateOf(syncIntervalMinutes(context))
        private set
    var pageSize by mutableIntStateOf(app.messagePageSize())
        private set
    var senderPageSize by mutableIntStateOf(prefs.getInt(OTHER_SIZE, 20).takeIf { it in 1..200 } ?: 20)
        private set
    var profileLimit by mutableIntStateOf(syncProfileLimit(context))
        private set

    fun reload() {
        // Read the policy before any unrelated preference. A malformed setting
        // must not leave the old, more permissive policy in memory.
        try {
            imagePolicy = ImagePolicy.fromSetting(prefs.getString("mail_images", null))
            downloadLogos = prefs.getBoolean("sender_logos", false)
        } catch (_: ClassCastException) {
            imagePolicy = ImagePolicy.NEVER
            downloadLogos = false
        }
        if (!imagePolicy.allowLogos(downloadLogos)) SenderLogoCache.clear(app)
        language = app.savedLanguage()
        theme = AppTheme.entries.find { it.name == prefs.getString(THEME, null) } ?: AppTheme.SYSTEM
        accent = Accent.entries.find { it.name == prefs.getString("accent", null) } ?: Accent.BLUE
        scalePercent = prefs.getInt("scale", 100).takeIf { it in scales } ?: 100
        interval = syncIntervalMinutes(app)
        profileLimit = syncProfileLimit(app)
    }

    fun chooseLanguage(value: AppLanguage) {
        prefs.edit { putString(LANGUAGE, value.locale.language) }
        language = value
    }

    fun chooseTheme(value: AppTheme) {
        prefs.edit { putString(THEME, value.name) }
        theme = value
    }

    fun chooseAccent(value: Accent) {
        prefs.edit { putString("accent", value.name) }
        accent = value
    }

    fun chooseScale(value: Int) {
        require(value in scales)
        prefs.edit { putInt("scale", value) }
        scalePercent = value
    }

    fun preferPlainText(value: Boolean) {
        prefs.edit { putBoolean("prefer_text", value) }
        preferText = value
    }

    fun chooseImagePolicy(value: ImagePolicy) {
        prefs.edit { putString("mail_images", value.name) }
        imagePolicy = value
        if (value == ImagePolicy.NEVER) SenderLogoCache.clear(app)
    }

    fun chooseLogos(enabled: Boolean) {
        prefs.edit { putBoolean("sender_logos", enabled) }
        downloadLogos = enabled
        if (!enabled) SenderLogoCache.clear(app)
    }

    fun setCheckInterval(value: Int) {
        require(value in intervals)
        prefs.edit { putInt(INTERVAL, value) }
        interval = value
    }

    fun choosePageSize(value: Int) {
        require(value in pageSizes)
        prefs.edit { putInt(PAGE_SIZE, value) }
        pageSize = value
    }

    fun chooseSenderPageSize(value: Int) {
        require(value in 1..200)
        prefs.edit { putInt(OTHER_SIZE, value) }
        senderPageSize = value
    }

    fun chooseProfileLimit(value: Int) {
        require(value >= 0)
        prefs.edit { putInt(SYNC_LIMIT, value) }
        profileLimit = value
        BackgroundSync.updateLimit(app)
    }
}

internal val LocalSettings = staticCompositionLocalOf<DeviceSettings> { error("SettingsTheme required") }

@Composable
internal fun SettingsTheme(window: Window, settings: DeviceSettings, content: @Composable () -> Unit) {
    val base = LocalContext.current
    val dark = when (settings.theme) {
        AppTheme.SYSTEM -> isSystemInDarkTheme()
        AppTheme.LIGHT -> false
        AppTheme.DARK -> true
    }
    val locale = settings.language.locale
    // Wrap the activity, preserving access to its window for platform dialogs.
    // No recreation: unsaved Compose fields and the current screen stay intact.
    val context = remember(base, LocalConfiguration.current, locale, dark) {
        val style = if (dark) R.style.AppThemeDark else R.style.AppTheme
        ContextThemeWrapper(base, style).apply {
            applyOverrideConfiguration(Configuration().apply {
                setLocale(locale)
                uiMode = if (dark) Configuration.UI_MODE_NIGHT_YES else Configuration.UI_MODE_NIGHT_NO
            })
        }
    }
    SideEffect {
        WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = !dark
            isAppearanceLightNavigationBars = !dark
        }
    }
    val system = LocalDensity.current
    val adjusted = if (settings.scalePercent == 100) system
        else Density(system.density, system.fontScale * settings.scalePercent / 100f)
    CompositionLocalProvider(
        LocalSettings provides settings,
        LocalContext provides context,
        LocalConfiguration provides context.resources.configuration,
        LocalResources provides context.resources,
        LocalDensity provides adjusted,
        content = content,
    )
}

// Each Compose dialog creates its own Android view. Reapply the parent
// theme and locale instead of picking them up from the host device again.
@Composable
internal fun MailDialog(
    onDismissRequest: () -> Unit,
    properties: DialogProperties = DialogProperties(),
    content: @Composable () -> Unit,
) {
    val context = LocalContext.current
    val configuration = LocalConfiguration.current
    val resources = LocalResources.current
    val density = LocalDensity.current
    val privacy = (androidx.activity.compose.LocalActivity.current as? MainActivity)?.appLock
    Dialog(onDismissRequest, properties) {
        val dialog = (androidx.compose.ui.platform.LocalView.current.parent as? androidx.compose.ui.window.DialogWindowProvider)?.window
        if (privacy != null && dialog != null) DisposableEffect(privacy, dialog) {
            onDispose(privacy.track(dialog))
        }
        CompositionLocalProvider(
            LocalContext provides context,
            LocalConfiguration provides configuration,
            LocalResources provides resources,
            LocalDensity provides density,
            content = content,
        )
    }
}
