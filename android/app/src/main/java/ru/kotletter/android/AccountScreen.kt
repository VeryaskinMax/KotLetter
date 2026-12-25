package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicSecureTextField
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.*
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

@Composable
internal fun AccountField(
    title: Int,
    hint: String,
    value: TextFieldState,
    type: KeyboardType,
    enabled: Boolean,
    modifier: Modifier = Modifier,
    togglePassword: Boolean = false,
) {
    val label = stringResource(title)
    val interactions = remember { MutableInteractionSource() }
    val focused by interactions.collectIsFocusedAsState()
    val shape = RoundedCornerShape(15.dp)
    val style = TextStyle(fontSize = 16.sp, color = Ink.primary)
    val cursor = SolidColor(Ink.link)
    val decoration = TextFieldDecorator { inner ->
        Box(Modifier.fillMaxWidth().padding(15.dp), contentAlignment = Alignment.CenterStart) {
            if (value.text.isEmpty()) Label(hint, 15, color = Ink.muted)
            inner()
        }
    }
    val field = Modifier.fillMaxWidth()
        .background(Ink.paper, shape)
        .border(if (focused) 2.dp else 1.dp, if (focused) Ink.link else Ink.line, shape)
        .semantics { contentDescription = label }
    Column(modifier, verticalArrangement = Arrangement.spacedBy(7.dp)) {
        var visible by remember(value, enabled, value.text.isEmpty()) { mutableStateOf(false) }
        Row(verticalAlignment = Alignment.CenterVertically) {
            Label(label, 14, Modifier.weight(1f), weight = FontWeight.Medium, lines = 2)
            if (togglePassword && type == KeyboardType.Password && enabled && value.text.isNotEmpty()) {
                Label(stringResource(if (visible) R.string.profile_form_hide else R.string.profile_form_show), 14,
                    Modifier.clickable(role = Role.Button) { visible = !visible }.padding(vertical = 6.dp),
                    color = Ink.link)
            }
        }
        if (type == KeyboardType.Password) {
            if (visible && enabled) ProtectSensitiveContent()
            BasicSecureTextField(
                state = value, modifier = field, enabled = enabled, textStyle = style,
                interactionSource = interactions, cursorBrush = cursor, decorator = decoration,
                textObfuscationMode = if (visible && enabled) TextObfuscationMode.Visible else TextObfuscationMode.Hidden,
                keyboardOptions = KeyboardOptions(keyboardType = type, autoCorrectEnabled = false, imeAction = ImeAction.Done),
            )
        } else {
            BasicTextField(
                state = value, modifier = field, enabled = enabled, textStyle = style,
                lineLimits = TextFieldLineLimits.SingleLine,
                interactionSource = interactions, cursorBrush = cursor, decorator = decoration,
                keyboardOptions = KeyboardOptions(keyboardType = type, autoCorrectEnabled = false, imeAction = ImeAction.Next),
            )
        }
    }
}

@Composable
private fun PrimaryButton(title: Int, action: () -> Unit) = PrimaryButton(stringResource(title), action)

@Composable
internal fun PrimaryButton(title: String, action: () -> Unit) = PrimaryButton(title, true, action)

@Composable
internal fun PrimaryButton(title: String, enabled: Boolean, action: () -> Unit) {
    Box(
        Modifier.fillMaxWidth().background(if (enabled) Ink.blue else Ink.wash, RoundedCornerShape(16.dp))
            .clickable(enabled = enabled, role = Role.Button, onClick = action).padding(16.dp),
        contentAlignment = Alignment.Center,
    ) {
        Label(title, 16, color = if (enabled) Color.White else Ink.muted, weight = FontWeight.SemiBold, lines = 2)
    }
}

@Composable
internal fun SignIn(model: InboxModel) {
    var showUpdates by rememberSaveable { mutableStateOf(false) }
    if (showUpdates && model.updates.supported) {
        WelcomeUpdates(model.updates) { showUpdates = false }
        return
    }
    var fullProfile by rememberSaveable { mutableStateOf(false) }
    if (model.mapping != null) {
        FolderMappingScreen(model)
        return
    }
    if (fullProfile) {
        ProfileEditor(model, null) { fullProfile = false }
        return
    }
    val busy = model.checkingFolders
    BackHandler(enabled = busy) { model.cancelFolderCheck() }
    Column(
        Modifier.fillMaxSize().background(Brush.verticalGradient(listOf(Ink.top, Ink.paper)))
            .statusBarsPadding().verticalScroll(rememberScrollState()).padding(horizontal = 24.dp, vertical = 30.dp),
        verticalArrangement = Arrangement.spacedBy(18.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(11.dp)) {
            Image(painterResource(R.drawable.kotletter), null, Modifier.size(38.dp))
            Label(stringResource(R.string.app_name), 24, Modifier.weight(1f), weight = FontWeight.Bold, spacing = -0.7f)
            LanguageSwitch()
        }
        if (busy) {
            Label(stringResource(R.string.connecting), 16, color = Ink.link, lines = 2)
            PrimaryButton(R.string.cancel, model::cancelFolderCheck)
        } else {
            model.problem?.let { Label(stringResource(it), 15, color = Ink.error, lines = Int.MAX_VALUE) }
            PrimaryButton(R.string.profiles_add) { fullProfile = true }
            TransferEntry { model.macTransferAction = it }
            if (model.updates.supported) UpdateEntry(model.updates) { showUpdates = true }
        }
    }
}

@Composable
internal fun AccountSettings(model: InboxModel, close: () -> Unit) {
    var selected by remember { mutableStateOf<Account?>(null) }
    val account = selected ?: model.account
    var confirming by remember { mutableStateOf(false) }
    BackHandler(enabled = confirming || account != null) {
        when {
            model.checkingFolders -> model.cancelFolderCheck()
            confirming -> confirming = false
            else -> close()
        }
    }
    if (account != null && !confirming) {
        SettingsHome(model, close) { selected = it; confirming = true }
        return
    }
    Column(
        Modifier.fillMaxSize().statusBarsPadding().verticalScroll(rememberScrollState()).padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(20.dp),
    ) {
        if (account != null) Action(Glyph.Back, R.string.back) { confirming = false }
        if (confirming) {
            val transfers by BackgroundSync.transfers.collectAsState()
            val running = transfers[account?.id]?.running == true
            val other = account != null && account.id != model.account?.id
            var snapshot by remember(account) { mutableStateOf<InboxSnapshot?>(null) }
            var failed by remember(account) { mutableStateOf(false) }
            LaunchedEffect(account, running) {
                if (other) {
                    snapshot = null
                    failed = false
                    if (!running) {
                        snapshot = runCatching { model.profileSnapshot(checkNotNull(account)) }.getOrNull()
                        failed = snapshot == null
                    }
                }
            }
            val counts = if (other) snapshot else model.snapshot
            val waiting = if (account != null && model.profiles.size == 1) rememberWaitingProfiles() else emptyList()
            Label(stringResource(R.string.disconnect), 25, weight = FontWeight.Bold, lines = 2)
            if (account != null) {
                Label(account.title, 17, weight = FontWeight.SemiBold, lines = 3)
                if (account.address != account.title) Label(account.address, 15, color = Ink.muted, lines = 3)
                Label(stringResource(R.string.sign_out_info), 16, lines = Int.MAX_VALUE)
                if (!waiting.isNullOrEmpty()) {
                    Label(stringResource(R.string.mac_sign_out_warning), 16, color = Ink.error, lines = Int.MAX_VALUE)
                }
            } else {
                Label(stringResource(R.string.profile_form_reset_all), 16, color = Ink.error, lines = Int.MAX_VALUE)
            }
            if ((counts?.pendingMoves ?: 0) > 0) {
                Label(stringResource(R.string.profile_form_pending), 15, color = Ink.error, lines = Int.MAX_VALUE)
            }
            Label(stringResource(R.string.settings_local_drafts), 16, color = Ink.error, lines = Int.MAX_VALUE)
            if ((counts?.pendingFlags ?: 0) > 0) {
                Label(stringResource(R.string.marks_sign_out), 15, color = Ink.error, lines = Int.MAX_VALUE)
            }
            PrimaryButton(R.string.cancel) { confirming = false }
            when {
                running -> Hint(R.string.syncing)
                failed -> Hint(R.string.storage_failure)
                other && counts == null -> Hint(R.string.loading)
                waiting != null -> SignOutButton(R.string.sign_out, model.checkingProfile == null) {
                    close()
                    model.signOut(account)
                }
            }
        } else {
            Label(stringResource(R.string.locked), 25, weight = FontWeight.Bold, lines = 2)
            Label(stringResource(R.string.locked_help), 16, lines = Int.MAX_VALUE)
            PrimaryButton(R.string.retry, model::restore)
            if (!BuildConfig.DEMO) SignOutButton(R.string.disconnect) { confirming = true }
        }
    }
}

@Composable
internal fun SignOutButton(title: Int, enabled: Boolean = true, action: () -> Unit) {
    Label(
        stringResource(title), 16,
        Modifier.clickable(enabled = enabled, role = Role.Button, onClick = action).padding(vertical = 14.dp),
        color = if (enabled) Ink.error else Ink.muted, weight = FontWeight.SemiBold, lines = 2,
    )
}
