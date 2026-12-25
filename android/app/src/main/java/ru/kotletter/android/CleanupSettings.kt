package ru.kotletter.android

import android.content.Context
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.core.content.edit

internal data class CleanupPolicy(val trash: Long, val spam: Long, val trashSince: Long, val spamSince: Long)

private fun storage(context: Context) = context.getSharedPreferences("cleanup", Context.MODE_PRIVATE)

internal fun cleanupPolicy(context: Context) = with(storage(context).all) {
    CleanupPolicy(this["trash"] as? Long ?: 0L, this["spam"] as? Long ?: 0L,
        this["trashSince"] as? Long ?: 0L, this["spamSince"] as? Long ?: 0L)
}

@Composable
internal fun CleanupSettings() {
    val context = LocalContext.current
    var policy by remember { mutableStateOf(cleanupPolicy(context)) }
    var editing by rememberSaveable { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { editing = true }.heightIn(min = 56.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Label(stringResource(R.string.cleanup_title), 17, weight = FontWeight.SemiBold)
            Label(if (policy.spam == 0L && policy.trash == 0L) stringResource(R.string.cleanup_off)
                else stringResource(R.string.cleanup_summary, policy.spam, policy.trash), 14, color = Ink.muted)
        }
        Icon(Glyph.Forward, Ink.muted, 18)
    }
    if (!editing) return
    WriteDialog(R.string.cleanup_title, { editing = false }) {
        val spam = rememberTextFieldState(policy.spam.toString())
        val trash = rememberTextFieldState(policy.trash.toString())
        AccountField(R.string.cleanup_spam, "0", spam, KeyboardType.Number, true)
        AccountField(R.string.cleanup_trash, "0", trash, KeyboardType.Number, true)
        Hint(R.string.cleanup_help)
        val s = spam.text.toString().toLongOrNull()?.takeIf { it in 0L..3650L }
        val t = trash.text.toString().toLongOrNull()?.takeIf { it in 0L..3650L }
        if (s == null || t == null) {
            Label(stringResource(R.string.cleanup_range), 14, color = Ink.error, lines = 3)
        } else PrimaryButton(stringResource(R.string.settings_parallel_apply)) {
            val now = System.currentTimeMillis()
            storage(context).edit {
                putLong("spam", s)
                putLong("trash", t)
                if (s != policy.spam) putLong("spamSince", now)
                if (t != policy.trash) putLong("trashSince", now)
            }
            policy = cleanupPolicy(context)
            editing = false
        }
    }
}
