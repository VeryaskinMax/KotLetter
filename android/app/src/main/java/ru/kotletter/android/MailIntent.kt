package ru.kotletter.android

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import bridge.Bridge
import kotlinx.coroutines.*
import kotlinx.coroutines.flow.MutableSharedFlow

internal enum class MailCommand { OPEN, READ, REPLY }
internal data class MailRequest(
    val profile: String, val ref: MailRef, val command: MailCommand, val epoch: String,
) {
    fun current(context: Context) = epoch.isNotEmpty() && epoch == MailNotifications.epoch(context, profile)
}

// Only opaque identities go to the system. PendingIntent identity excludes
// extras, so use a distinct action for every account, message and command.
internal fun mailIntent(context: Context, profileId: String, mail: NewMail, command: MailCommand): PendingIntent {
    val read = command == MailCommand.READ
    val intent = Intent(context, if (read) ReadMailReceiver::class.java else MainActivity::class.java)
        .setAction("kotletter.mail/$profileId/${mail.valid}/${mail.uid}/${mail.id}/$command")
        .putExtra("subscription", MailNotifications.epoch(context, profileId))
    val flags = PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
    if (read) return PendingIntent.getBroadcast(context, 0, intent, flags)
    intent.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP)
    return PendingIntent.getActivity(context, 0, intent, flags)
}

// MainActivity is an exported launcher. An arbitrary externally supplied UID
// must not authorize changing a flag. Require the private subscription nonce
// from the explicit, immutable intent and check the current SQLite row again.
internal fun Intent.mailRequest(context: Context): MailRequest? {
    if (BuildConfig.DEMO || flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0) return null
    val route = action?.takeIf { it.startsWith("kotletter.mail/") && it.length < 180 } ?: return null
    val parts = route.split('/')
    if (parts.size != 6) return null
    val command = MailCommand.entries.firstOrNull { it.name == parts[5] } ?: return null
    val ref = MailRef(parts[2].toLongOrNull() ?: return null, parts[3].toLongOrNull() ?: return null,
        parts[4].toLongOrNull() ?: return null)
    val epoch = runCatching { getStringExtra("subscription") }.getOrNull() ?: return null
    return MailRequest(parts[1], ref, command, epoch).takeIf { it.current(context) }
}

internal val notificationReads = MutableSharedFlow<String>(extraBufferCapacity = 8)

class ReadMailReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val app = context.applicationContext
        if (app.appLockEnabled() || app.getSystemService(android.app.KeyguardManager::class.java).isDeviceLocked) return
        val request = intent.mailRequest(app)?.takeIf { it.command == MailCommand.READ } ?: return
        val pending = goAsync()
        CoroutineScope(Dispatchers.Main).launch {
            val profile = request.profile
            val ref = request.ref
            try {
                // Serialize with account removal. Never activate a different
                // profile or navigate away from an in-progress draft.
                withContext(profileIO) {
                    check(request.current(app) && AccountStore(app).load(profile) != null)
                    val box = Bridge.openAccount(app.filesDir.absolutePath, profile)
                    box.arrival(ref.valid, ref.uid, ref.id)
                    check(!app.appLockEnabled() && request.current(app))
                    box.setSeen(ref.id, true)
                }
                MailNotifications.dismiss(app, profile, ref.id)
                notificationReads.tryEmit(profile)
                // The durable flag queue is also picked up by the next job
                // if a sync is already running or the user paused the mailbox.
                BackgroundSync.tryStartCheck(app, profile)
            } catch (e: Exception) {
                if (e.message == "stale") MailNotifications.dismiss(app, profile, ref.id)
            } finally {
                pending.finish()
            }
        }
    }
}
