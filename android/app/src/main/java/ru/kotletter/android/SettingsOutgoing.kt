package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.activity.compose.LocalActivity
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import bridge.Bridge
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal class ProfileFormMemory : ViewModel() {
    var interrupted: InterruptedProfileForm? = null
}

// The activity's saved state gets an opaque form ID only. The allowlisted
// draft survives a lock in RAM, never process death or a fresh visit.
@Composable
internal fun <T> rememberProfileInput(
    account: Account?, details: ProfileDetails?,
    create: (ProfileInput?) -> T, snapshot: (T) -> ProfileInput,
    baseline: () -> ProfileDetails? = { details },
): T {
    val activity = LocalActivity.current as MainActivity
    val memory = remember(activity) { ViewModelProvider(activity)[ProfileFormMemory::class.java] }
    val session = rememberSaveable { UUID.randomUUID().toString() }
    val fields = remember(session, account, details) {
        create(memory.interrupted?.restore(session, account, details))
    }
    DisposableEffect(activity, fields) {
        memory.interrupted = null
        onDispose {
            if (activity.appLock.locked || activity.isChangingConfigurations) {
                memory.interrupted = InterruptedProfileForm(session, account, baseline(), snapshot(fields))
            }
        }
    }
    return fields
}

@Composable
internal fun ConfirmSmtp(
    account: Account, previous: SmtpTarget, target: SmtpTarget, confirm: (SmtpApproval) -> Unit,
) {
    val shared = stringResource(R.string.profile_form_incoming_login)
    val separate = stringResource(R.string.profile_form_smtp_password)
    fun summary(server: SmtpTarget): String =
        "${server.host} · ${server.port} · ${server.security}\n${server.login} · ${if (server.shared) shared else separate}"
    Label(stringResource(R.string.smtp_before), 15, color = Ink.muted)
    Label(if (previous.host.isBlank()) stringResource(R.string.smtp_unset) else summary(previous),
        15, lines = Int.MAX_VALUE)
    Label(stringResource(R.string.smtp_after), 15, color = Ink.muted)
    Label(summary(target), 17, weight = FontWeight.SemiBold, lines = Int.MAX_VALUE)
    val entry = remember(account.id, previous, target) { TextFieldState() }
    Label(stringResource(if (target.shared) R.string.smtp_reenter_shared else R.string.smtp_reenter_separate),
        15, lines = Int.MAX_VALUE)
    AccountField(if (target.shared) R.string.profile_form_incoming_login else R.string.profile_form_smtp_password,
        "", entry, KeyboardType.Password, true)
    PrimaryButton(stringResource(R.string.settings_confirm), entry.text.isNotEmpty()) {
        val typed = entry.text.toString()
        if (typed.isEmpty()) return@PrimaryButton
        entry.clearText()
        confirm(SmtpApproval(account.id, target, typed))
    }
}

@Composable
internal fun OutgoingProfile(account: Account, content: @Composable (Outgoing) -> Unit) {
    WithProfileDetails(account) { content(it.outgoing) }
}

@Composable
internal fun WithProfileDetails(account: Account, content: @Composable (ProfileDetails) -> Unit) {
    val app = LocalContext.current.applicationContext
    var profile by remember(account) { mutableStateOf<ProfileDetails?>(null) }
    var failed by remember(account) { mutableStateOf(false) }
    LaunchedEffect(account) {
        profile = withContext(profileIO) {
            runCatching {
                AccountStore(app).load(account.id)?.takeIf { it.account == account }?.let {
                    ProfileDetails(it.outgoing, it.smtpLogin, it.samePassword)
                }
            }.getOrNull()
        }
        failed = profile == null
    }
    if (failed) Label(stringResource(R.string.storage_failure), 15, color = Ink.error, lines = Int.MAX_VALUE)
    profile?.let { content(it) }
}

@Composable
internal fun OutgoingSettings(account: Account, close: () -> Unit) {
    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        BackHandler(onBack = close)
        Row(Modifier.padding(horizontal = 6.dp, vertical = 4.dp), verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = close)
            Label(stringResource(R.string.settings_outgoing), 20, weight = FontWeight.Bold, lines = 2)
        }
        WithProfileDetails(account) { current -> key(account) { OutgoingForm(account, current) } }
    }
}

private class OutgoingFields(initial: Outgoing, input: ProfileInput?) {
    val address = TextFieldState(input?.address ?: initial.address)
    val host = TextFieldState(input?.smtpHost ?: initial.host)
    val port = TextFieldState(input?.smtpPort ?: initial.port.toString())
    val signature = if (input == null) SignatureEditor(initial)
        else SignatureEditor(SignatureText(input.signature, input.signatureStyles), false)

    fun snapshot() = ProfileInput(
        address.text.toString(), host.text.toString(), port.text.toString(),
        signature.value.text, signature.value.encoded,
    )
}

@Composable
private fun OutgoingForm(account: Account, details: ProfileDetails) {
    val initial = details.outgoing
    val login = details.login
    val shared = details.shared
    val app = LocalContext.current.applicationContext
    val focus = LocalFocusManager.current
    val scope = rememberCoroutineScope()
    var stored by remember { mutableStateOf(initial) }
    val fields = rememberProfileInput(
        account, details, { OutgoingFields(initial, it) }, OutgoingFields::snapshot,
        baseline = { ProfileDetails(stored, login, shared) },
    )
    val address = fields.address
    val host = fields.host
    val port = fields.port
    val signature = fields.signature
    var consent by remember { mutableStateOf<Outgoing?>(null) }
    var checking by remember { mutableStateOf(false) }
    var problem by remember { mutableIntStateOf(0) }
    var verified by remember { mutableStateOf<Outgoing?>(null) }
    val candidate = Outgoing(
        host.text.toString().trim().lowercase(), port.text.toString().toIntOrNull() ?: 0,
        address.text.toString().trim(), signature.value.text, initial.security, signature.value.encoded,
    )
    fun verify(chosen: Outgoing, approval: SmtpApproval? = null) {
        if (checking || !chosen.ready) return
        checking = true
        consent = null
        verified = null
        problem = 0
        scope.launch {
            try {
                val store = AccountStore(app)
                val credentials = withContext(profileIO) { checkNotNull(store.load(account.id)) }
                check(credentials.account == account && credentials.outgoing == stored &&
                    credentials.samePassword == shared && credentials.smtpLogin == login)
                if (shared && approval != null && approval.entered != credentials.password) {
                    problem = R.string.smtp_shared_mismatch
                    return@launch
                }
                val next = Credentials(account, credentials.password, chosen, login,
                    if (shared) null else approval?.entered ?: credentials.smtpPassword)
                check(next.canReplace(credentials, approval))
                withContext(Dispatchers.IO) {
                    Bridge.checkSMTPWithSecurity(chosen.host, chosen.port.toLong(),
                        login, approval?.entered ?: next.smtpPassword, chosen.security)
                }
                withContext(profileIO) { store.updateOutgoing(credentials, next, approval) }
                stored = chosen
                verified = chosen
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                problem = when (e.message) {
                    "invalid" -> R.string.settings_invalid_smtp
                    "authentication" -> R.string.auth_failure
                    "tls" -> R.string.tls_failure
                    "timeout" -> R.string.sync_timeout
                    "network" -> R.string.network_failure
                    "storage", null -> R.string.storage_failure
                    else -> R.string.settings_failed_smtp
                }
            } finally {
                checking = false
            }
        }
    }
    val requested = consent
    if (requested != null) {
        BackHandler { consent = null }
        Column(Modifier.verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp)) {
            Label(stringResource(R.string.settings_trust), 20, weight = FontWeight.Bold, lines = 3)
            if (requested.address != stored.address) {
                Label(stringResource(R.string.settings_from_warning, requested.address), 16, lines = Int.MAX_VALUE)
            }
            val previous = SmtpTarget(stored, login, shared)
            val target = SmtpTarget(requested, login, shared)
            if (target != previous) {
                ConfirmSmtp(account, previous, target) { verify(requested, it) }
            } else {
                Label(stringResource(R.string.profile_form_endpoint, requested.host, requested.port,
                    requested.security, login), 15, lines = Int.MAX_VALUE)
                Label(stringResource(R.string.profile_form_consent), 16, lines = Int.MAX_VALUE)
                PrimaryButton(stringResource(R.string.settings_confirm)) { verify(requested) }
            }
            PrimaryButton(stringResource(R.string.cancel)) { consent = null }
        }
        return
    }
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(15.dp)) {
        AccountField(R.string.settings_sender, stringResource(R.string.login_hint), address, KeyboardType.Email, !checking)
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            AccountField(R.string.settings_smtp_host, "smtp.example.com", host, KeyboardType.Uri, !checking, Modifier.weight(1f))
            AccountField(R.string.settings_smtp_port, "465", port, KeyboardType.Number, !checking, Modifier.width(112.dp))
        }
        Label(if (shared && initial.security == "TLS") stringResource(R.string.settings_credentials, login)
            else stringResource(R.string.profile_form_smtp_hint, login, initial.security),
            14, color = Ink.muted, lines = Int.MAX_VALUE)
        val caption = stringResource(R.string.settings_signature)
        Column(verticalArrangement = Arrangement.spacedBy(7.dp)) {
            Label(caption, 14, weight = FontWeight.Medium)
            Label(stringResource(R.string.profile_form_sign_hint), 13, color = Ink.muted, lines = 3)
            SignatureInput(signature, !checking, caption)
        }
        if (checking) {
            Label(stringResource(R.string.settings_checking), 15, color = Ink.link, lines = 3)
        } else {
            if (problem != 0) Label(stringResource(problem), 15, color = Ink.error, lines = Int.MAX_VALUE)
            if (candidate == verified) {
                Label(stringResource(R.string.settings_saved), 15, color = Ink.link, lines = 3)
            }
            PrimaryButton(stringResource(R.string.settings_check_save)) {
                focus.clearFocus()
                verified = null
                problem = 0
                when {
                    !candidate.ready -> problem = R.string.settings_invalid_smtp
                    candidate.needsConfirmation(stored) -> consent = candidate
                    else -> verify(candidate)
                }
            }
        }
    }
}
