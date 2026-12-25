package ru.kotletter.android

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun UnlockScreen(lock: AppLock) {
    SideEffect { lock.reveal() }
    Column(
        Modifier.fillMaxSize().statusBarsPadding().verticalScroll(rememberScrollState()).padding(28.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(18.dp, Alignment.CenterVertically),
    ) {
        Icon(Glyph.Lock, Ink.link, 44)
        Label(stringResource(R.string.app_lock_title), 24, weight = FontWeight.Bold, lines = 2)
        if (lock.problem != 0) Hint(lock.problem)
        PrimaryButton(stringResource(R.string.app_lock_open), !lock.busy, lock::unlock)
    }
}

@Composable
internal fun DevicePrivacyPanel(lock: AppLock) {
    Label(stringResource(R.string.app_lock_access), 17, weight = FontWeight.SemiBold, lines = 2)
    ProfileCheck(R.string.app_lock_setting, lock.enabled, !lock.busy, lock::toggle)
    Hint(if (android.os.Build.VERSION.SDK_INT >= 30) R.string.app_lock_help else R.string.app_lock_help_legacy)
    if (lock.problem != 0) Label(stringResource(lock.problem), 14, color = Ink.error, lines = Int.MAX_VALUE)
    if (lock.enabled) {
        Hint(R.string.app_lock_notifications)
        Label(stringResource(R.string.app_lock_delay), 15, weight = FontWeight.Medium, lines = 3)
        Column(Modifier.fillMaxWidth().selectableGroup()) {
            val labels = listOf(R.string.app_lock_now, R.string.app_lock_thirty, R.string.app_lock_minute, R.string.app_lock_five)
            AppLockPolicy.delays.forEachIndexed { index, seconds ->
                val selected = seconds == lock.delaySeconds
                Row(Modifier.fillMaxWidth()
                    .background(if (selected) Ink.top else Ink.paper, RoundedCornerShape(12.dp))
                    .selectable(selected, enabled = !lock.busy, role = Role.RadioButton) { lock.setDelay(seconds) }
                    .heightIn(min = 46.dp).padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Label(stringResource(labels[index]), 15, Modifier.weight(1f),
                        if (selected) Ink.link else Ink.primary, lines = 2)
                    if (selected) Label("✓", 17, color = Ink.link)
                }
            }
        }
    }
    ProfileCheck(R.string.app_lock_screenshots, lock.blockScreenshots || lock.secureForRecents,
        !lock.busy && !lock.secureForRecents, lock::restrictScreenshots)
    Hint(if (lock.secureForRecents) R.string.app_lock_recents else R.string.app_lock_screenshot_hint)
}
