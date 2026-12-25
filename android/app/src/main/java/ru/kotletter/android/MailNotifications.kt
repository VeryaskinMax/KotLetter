package ru.kotletter.android

import android.Manifest
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.service.notification.StatusBarNotification
import androidx.core.content.edit
import java.util.UUID

// Independent of the progress notification and its low-importance channel.
// The preference contains only a random subscription ID and lock-screen choice.
internal object MailNotifications {
    internal const val CHANNEL = "inbox_arrivals"
    private const val LETTER = 7403
    private const val SUMMARY = 7404
    private const val LIMIT = 10

    private fun prefs(context: Context) = context.getSharedPreferences(CHANNEL, Context.MODE_PRIVATE)
    private fun group(profileId: String) = "$CHANNEL/$profileId"
    private fun manager(context: Context) = context.getSystemService(NotificationManager::class.java)

    fun epoch(context: Context, profileId: String): String =
        prefs(context).getString("epoch.$profileId", null).orEmpty()

    fun enabled(context: Context, profileId: String) = epoch(context, profileId).isNotEmpty()

    fun onLockScreen(context: Context, profileId: String) =
        !context.appLockEnabled() && prefs(context).getBoolean("show.$profileId", false)

    fun allowed(context: Context): Boolean {
        if (Build.VERSION.SDK_INT >= 33 &&
            context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED)
            return false
        val service = manager(context)
        return service.areNotificationsEnabled() &&
            service.getNotificationChannel(CHANNEL)?.importance != NotificationManager.IMPORTANCE_NONE
    }

    private fun createChannel(context: Context) {
        manager(context).createNotificationChannel(NotificationChannel(
            CHANNEL, context.localized().getString(R.string.mail_alert_channel), NotificationManager.IMPORTANCE_DEFAULT
        ))
    }

    @Synchronized
    fun subscribe(context: Context, profileId: String) {
        createChannel(context)
        prefs(context).edit { putString("epoch.$profileId", UUID.randomUUID().toString()) }
    }

    @Synchronized
    fun showOnLockScreen(context: Context, profileId: String, show: Boolean) {
        prefs(context).edit { putBoolean("show.$profileId", show) }
        // Visibility is captured by Android at post time. Don't leave an
        // already public message on the lock screen after a privacy change.
        clear(context, profileId)
    }

    @Synchronized
    fun forget(context: Context, profileId: String) {
        prefs(context).edit { remove("epoch.$profileId"); remove("show.$profileId") }
        clear(context, profileId)
    }

    @Synchronized
    fun forgetAll(context: Context) {
        prefs(context).edit { clear() }
        clear(context, null)
    }

    @Synchronized
    fun hidePreviews(context: Context) {
        // Changing the lock must not reset subscriptions or their delivery cursors.
        val settings = prefs(context)
        val keys = settings.all.keys.filter { it.startsWith("show.") }
        settings.edit { for (key in keys) remove(key) }
        clear(context, null)
    }

    private fun clear(context: Context, profileId: String?) {
        val service = manager(context)
        for (entry in service.activeNotifications) {
            if (entry.notification.channelId == CHANNEL &&
                (profileId == null || entry.notification.group == group(profileId))) {
                service.cancel(entry.tag, entry.id)
            }
        }
    }

    // A long SQLite ID cannot be truncated to NotificationManager's int ID.
    // Tags survive process death and contain no address, sender or subject.
    private fun letters(context: Context, profileId: String): Map<MailRef, StatusBarNotification> {
        val group = group(profileId)
        val result = linkedMapOf<MailRef, StatusBarNotification>()
        for (entry in manager(context).activeNotifications.sortedByDescending { it.postTime }) {
            if (entry.id != LETTER || entry.notification.channelId != CHANNEL || entry.notification.group != group) continue
            val parts = entry.tag?.removePrefix("$group/")?.split('/') ?: continue
            if (parts.size != 3) continue
            val ref = MailRef(parts[0].toLongOrNull() ?: continue, parts[1].toLongOrNull() ?: continue,
                parts[2].toLongOrNull() ?: continue)
            result[ref] = entry
        }
        return result
    }

    @Synchronized
    fun active(context: Context, profileId: String): List<MailRef> = letters(context, profileId).keys.toList()

    private fun note(context: Context, profileId: String) = Notification.Builder(context, CHANNEL)
        .setSmallIcon(R.drawable.ic_mail_alert)
        .setCategory(Notification.CATEGORY_EMAIL)
        .setGroup(group(profileId))
        .setOnlyAlertOnce(true)
        .setVisibility(if (onLockScreen(context, profileId)) Notification.VISIBILITY_PUBLIC else Notification.VISIBILITY_SECRET)

    private fun action(context: Context, profileId: String, mail: NewMail, command: MailCommand, title: Int) =
        Notification.Action.Builder(null, context.localized().getString(title), mailIntent(context, profileId, mail, command))
            .apply { if (Build.VERSION.SDK_INT >= 31) setAuthenticationRequired(true) }
            .build()

    // The offline demo deliberately strips this permission from the manifest.
    // Its build-time guard is in addition to the runtime permission check.
    @android.annotation.SuppressLint("NotificationPermission")
    fun post(context: Context, tag: String?, id: Int, notification: Notification) {
        if (BuildConfig.DEMO) return
        if (Build.VERSION.SDK_INT >= 33 &&
            context.checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) return
        // Permission can also be revoked between the check and the binder call.
        try { manager(context).notify(tag, id, notification) } catch (_: SecurityException) { }
    }

    private fun summary(context: Context, profileId: String, latest: Notification) {
        // Reuse the validated child intent, including when the latest child
        // was dismissed and the next remaining one belongs to a previous run.
        val summary = note(context, profileId)
            .setGroupSummary(true)
            .setGroupAlertBehavior(Notification.GROUP_ALERT_CHILDREN)
            .setContentIntent(latest.contentIntent)
            .setContentTitle(context.localized().getString(R.string.mail_alert_channel))
            .setContentText(latest.extras.getCharSequence(Notification.EXTRA_SUB_TEXT))
        post(context, group(profileId), SUMMARY, summary.build())
    }

    @Synchronized
    fun dismiss(context: Context, profileId: String, messageId: Long) {
        val rows = letters(context, profileId)
        if (rows.keys.none { it.id == messageId }) return
        val service = manager(context)
        for ((ref, entry) in rows) if (ref.id == messageId) service.cancel(entry.tag, LETTER)
        val remaining = rows.entries.firstOrNull { it.key.id != messageId }
        if (remaining == null) service.cancel(group(profileId), SUMMARY)
        else if (allowed(context)) summary(context, profileId, remaining.value.notification)
    }

    private val controls = Regex("[\\p{Cc}\\p{Zl}\\p{Zp}\\u202a-\\u202e\\u2066-\\u2069]+")

    private fun preview(text: String) = text.take(200).replace(controls, " ").trim()

    @Synchronized
    fun publish(context: Context, account: Account, mail: List<NewMail>) {
        val profileId = account.id
        if (BuildConfig.DEMO || mail.isEmpty() || !enabled(context, profileId) || !allowed(context)) return
        createChannel(context)
        val active = letters(context, profileId)
        // The bridge orders deliveries across folders by date. UIDs only
        // establish an order inside a single IMAP mailbox.
        val incoming = mail.distinctBy { it.id }.filterNot { MailRef(it.valid, it.uid, it.id) in active }
            .take(LIMIT)
        if (incoming.isEmpty()) return
        val publicPreview = onLockScreen(context, profileId)
        val privateMail = context.appLockEnabled()
        for (old in active.values.drop(LIMIT - incoming.size)) manager(context).cancel(old.tag, LETTER)
        // Post the newest last. Only that child can sound, never the summary.
        for (item in incoming.asReversed()) {
            val latest = item == incoming.first()
            val subject = preview(item.subject).ifBlank { context.localized().getString(R.string.mail_alert_no_subject) }
            // Prior lock-screen permission covers the sender, profile and
            // subject only. Never add folder names to a public notification.
            val folder = if (publicPreview) "" else preview(item.folder.folderForDisplay(context.mailLocale().language == "en")).takeLast(80)
            val child = note(context, profileId)
                .setGroupAlertBehavior(if (latest) Notification.GROUP_ALERT_CHILDREN else Notification.GROUP_ALERT_SUMMARY)
                .setContentIntent(mailIntent(context, profileId, item, MailCommand.OPEN))
            if (privateMail) {
                child.setContentTitle(context.localized().getString(R.string.app_lock_new_mail))
            } else child.setContentTitle(preview(item.sender).ifBlank { context.localized().getString(R.string.out_new) })
                .setContentText(if (folder.isEmpty()) subject else "$folder · $subject")
                .setSubText(preview(account.title))
            // Pre-31 Android cannot require device authentication for actions.
            if (!privateMail && (!publicPreview || Build.VERSION.SDK_INT >= 31)) {
                child.addAction(action(context, profileId, item, MailCommand.READ, R.string.mail_alert_read))
                    .addAction(action(context, profileId, item, MailCommand.REPLY, R.string.out_reply))
            }
            val built = child.build()
            post(context, "${group(profileId)}/${item.valid}/${item.uid}/${item.id}", LETTER, built)
            if (latest) summary(context, profileId, built)
        }
    }
}
