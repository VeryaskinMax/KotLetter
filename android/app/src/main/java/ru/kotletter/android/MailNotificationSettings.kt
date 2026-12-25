package ru.kotletter.android

import android.Manifest
import android.app.NotificationManager
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalWindowInfo
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun MailNotificationSettings(account: Account) {
    if (BuildConfig.DEMO) return
    val context = LocalContext.current
    val id = account.id
    var enabled by remember(id) { mutableStateOf(MailNotifications.enabled(context, id)) }
    var show by remember(id) { mutableStateOf(MailNotifications.onLockScreen(context, id)) }
    var allowed by remember { mutableStateOf(MailNotifications.allowed(context)) }
    var unavailable by remember { mutableStateOf(false) }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {
        allowed = MailNotifications.allowed(context)
    }
    // Recheck both app-wide permission and channel importance after visiting
    // system settings. A denied permission never turns on other profiles.
    val focused = LocalWindowInfo.current.isWindowFocused
    LaunchedEffect(focused) {
        if (focused) allowed = MailNotifications.allowed(context)
    }
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Label(stringResource(R.string.mail_alert_channel), 17, weight = FontWeight.SemiBold, lines = 2)
        Label(account.title, 15, color = Ink.muted, lines = 3)
        ProfileCheck(R.string.mail_alert_enabled, enabled, true) { checked ->
            unavailable = false
            if (checked) {
                MailNotifications.subscribe(context, id)
                allowed = MailNotifications.allowed(context)
                if (Build.VERSION.SDK_INT >= 33 &&
                    context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                    permission.launch(Manifest.permission.POST_NOTIFICATIONS)
                }
            } else {
                MailArrivals.forget(context, id)
                show = false
            }
            enabled = checked
        }
        Label(stringResource(R.string.mail_alert_folders), 14, color = Ink.muted, lines = Int.MAX_VALUE)
        if (enabled) {
            if (!allowed) {
                Label(stringResource(R.string.mail_alert_blocked), 14, color = Ink.error, lines = Int.MAX_VALUE)
                Label(stringResource(R.string.mail_alert_settings), 15,
                    Modifier.clickable(role = Role.Button) {
                        val manager = context.getSystemService(NotificationManager::class.java)
                        val intent = if (manager.areNotificationsEnabled()) {
                            Intent(Settings.ACTION_CHANNEL_NOTIFICATION_SETTINGS)
                                .putExtra(Settings.EXTRA_CHANNEL_ID, MailNotifications.CHANNEL)
                        } else Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                        unavailable = runCatching {
                            context.startActivity(intent.putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName))
                        }.isFailure
                    }.padding(vertical = 12.dp), color = Ink.link, lines = 3)
                if (unavailable) Label(stringResource(R.string.mail_alert_unavailable), 14,
                    color = Ink.muted, lines = Int.MAX_VALUE)
            }
            val locked = context.appLockEnabled()
            ProfileCheck(R.string.mail_alert_lock, show && !locked, !locked) {
                MailNotifications.showOnLockScreen(context, id, it)
                show = it
            }
            Label(stringResource(if (locked) R.string.app_lock_notifications else R.string.mail_alert_lock_hint), 14, color = Ink.muted, lines = Int.MAX_VALUE)
        }
    }
}
