package ru.kotletter.android

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun PrivacyPanel() {
    if (!BuildConfig.DEMO) {
        (androidx.activity.compose.LocalActivity.current as? MainActivity)?.let {
            DevicePrivacyPanel(it.appLock)
            Divider()
        }
    }
    val settings = LocalSettings.current
    val current = settings.imagePolicy
    val shape = RoundedCornerShape(14.dp)
    Label(stringResource(R.string.privacy_images), 17, weight = FontWeight.SemiBold, lines = 2)
    Column(Modifier.fillMaxWidth().selectableGroup()) {
        for (policy in ImagePolicy.entries) {
            val selected = policy == current
            val title = when (policy) {
                ImagePolicy.ALWAYS -> R.string.privacy_always
                ImagePolicy.ASK -> R.string.privacy_ask
                ImagePolicy.NEVER -> R.string.privacy_never
            }
            Row(Modifier.fillMaxWidth().clip(shape).background(if (selected) Ink.top else Ink.paper)
                .selectable(selected, role = Role.RadioButton) { settings.chooseImagePolicy(policy) }
                .heightIn(min = 48.dp).padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Box(Modifier.size(20.dp).border(2.dp, if (selected) Ink.link else Ink.muted, CircleShape),
                    contentAlignment = Alignment.Center) {
                    if (selected) Box(Modifier.size(10.dp).background(Ink.link, CircleShape))
                }
                Label(stringResource(title), 15, color = if (selected) Ink.link else Ink.primary,
                    weight = FontWeight.Medium, lines = 4)
            }
        }
    }
    PrivacyHint(R.string.privacy_explain)
    Divider()
    val enabled = current != ImagePolicy.NEVER
    val checked = settings.downloadLogos
    Row(Modifier.fillMaxWidth().clip(shape)
        .toggleable(checked, enabled = enabled, role = Role.Checkbox, onValueChange = settings::chooseLogos)
        .heightIn(min = 48.dp).padding(horizontal = 12.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        val box = RoundedCornerShape(5.dp)
        val selected = if (enabled) Ink.blue else Ink.muted
        Box(Modifier.size(20.dp).border(2.dp, if (checked) selected else Ink.muted, box)
            .background(if (checked) selected else Ink.paper, box), contentAlignment = Alignment.Center) {
            if (checked) Label("✓", 14, color = Color.White, weight = FontWeight.Bold)
        }
        Label(stringResource(R.string.privacy_logos), 15, color = if (enabled) Ink.primary else Ink.muted,
            weight = FontWeight.Medium, lines = 4)
    }
    PrivacyHint(R.string.privacy_logos_explain)
    if (SenderLogoCache.cleanupFailed) {
        val app = LocalContext.current.applicationContext
        Label(stringResource(R.string.logo_cleanup_failed), 14, color = Ink.error, lines = Int.MAX_VALUE)
        PrimaryButton(stringResource(R.string.logo_cleanup_retry)) { SenderLogoCache.clear(app) }
    }
    Divider()
    Label(stringResource(R.string.privacy_previous), 17, weight = FontWeight.SemiBold, lines = 3)
    PrivacyHint(R.string.privacy_once)
    // No Android release stored sender-specific grants. Do not imply that
    // one-time consent has imported or created a persistent list.
    PrivacyHint(R.string.privacy_no_previous)
    Divider()
    PrivacyDetails()
}

@Composable
private fun PrivacyHint(title: Int) = Label(stringResource(title), 14, color = Ink.muted, lines = Int.MAX_VALUE)
