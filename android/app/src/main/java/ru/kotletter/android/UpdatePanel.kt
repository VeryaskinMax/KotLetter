package ru.kotletter.android

import android.content.Intent
import android.net.Uri
import android.provider.Settings
import android.text.format.Formatter
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.launch

@Composable
internal fun UpdateEntry(updates: AppUpdates, open: () -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = open)
        .heightIn(min = 48.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp)) {
        Icon(Glyph.Download, Ink.muted, 20)
        val version = updates.release?.version
        Label(if (version == null) stringResource(R.string.updates_title)
            else stringResource(R.string.update_available, version), 15,
            Modifier.weight(1f), if (version == null) Ink.muted else Ink.link, lines = 2)
        Icon(Glyph.Forward, Ink.muted, 18)
    }
}

@Composable
internal fun WelcomeUpdates(updates: AppUpdates, back: () -> Unit) {
    BackHandler(onBack = back)
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        Row(Modifier.padding(6.dp), verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = back)
            Label(stringResource(R.string.updates_title), 22, weight = FontWeight.Bold)
        }
        Divider()
        Column(Modifier.verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp)) { UpdatePanel(updates) }
    }
}

@Composable
internal fun UpdatePanel(updates: AppUpdates) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val idle = updates.step == UpdateStep.IDLE
    val target = updates.release
    fun allowed() = runCatching { context.packageManager.canRequestPackageInstalls() }.getOrDefault(false)
    var permitted by remember { mutableStateOf(allowed()) }
    fun install() {
        scope.launch {
            val intent = updates.installerIntent() ?: return@launch
            runCatching { context.startActivity(intent) }.onFailure { updates.installerFailed() }
        }
    }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        permitted = allowed()
        if (permitted) install()
    }
    Card {
        Label("KotLetter " + BuildConfig.VERSION_NAME, 21, weight = FontWeight.Bold)
        Label(stringResource(R.string.update_build, BuildConfig.VERSION_CODE), 14, color = Ink.muted)
        when (updates.step) {
            UpdateStep.CHECKING -> Hint(R.string.update_checking)
            UpdateStep.DOWNLOADING -> {
                Label(stringResource(R.string.update_progress, updates.percent), 16, color = Ink.link)
                Box(Modifier.fillMaxWidth().height(6.dp).background(Ink.wash, CircleShape)) {
                    Box(Modifier.fillMaxHeight().fillMaxWidth(updates.percent / 100f).background(Ink.blue, CircleShape))
                }
                UpdateLink(stringResource(R.string.cancel), updates::cancelDownload)
            }
            UpdateStep.VERIFYING -> Hint(R.string.update_verifying)
            UpdateStep.IDLE -> {
                updates.problem?.let { Label(stringResource(it), 15, color = Ink.error, lines = Int.MAX_VALUE) }
                if (target != null) {
                    Label(stringResource(R.string.update_available, target.version), 17, color = Ink.link,
                        weight = FontWeight.SemiBold, lines = 3)
                    if (updates.ready) {
                        Hint(if (permitted) R.string.update_install_hint else R.string.update_allow_hint)
                        PrimaryButton(stringResource(if (permitted) R.string.update_install else R.string.update_allow)) {
                            permitted = allowed()
                            if (permitted) install()
                            else runCatching {
                                permission.launch(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                                    Uri.fromParts("package", context.packageName, null)))
                            }.onFailure { updates.installerFailed() }
                        }
                    } else {
                        PrimaryButton(stringResource(R.string.update_download,
                            Formatter.formatShortFileSize(context, target.size)), updates::download)
                    }
                    UpdateLink(stringResource(R.string.update_check)) { updates.check(manual = true) }
                } else {
                    if (updates.checked && updates.problem == null) Hint(R.string.update_current)
                    PrimaryButton(stringResource(R.string.update_check)) { updates.check(manual = true) }
                }
            }
        }
    }
    ProfileCheck(R.string.update_automatic, updates.automatic, true, updates::setAutomaticChecks)
    Hint(R.string.update_auto_hint)
    if (idle && target != null) Hint(R.string.update_restart)
}

@Composable
private fun UpdateLink(title: String, action: () -> Unit) {
    Box(Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = action).heightIn(min = 48.dp),
        contentAlignment = Alignment.Center) {
        Label(title, 15, color = Ink.link, weight = FontWeight.Medium, lines = 2)
    }
}
