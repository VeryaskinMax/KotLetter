package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import bridge.Bridge
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private class ProfileFields(val original: Account?, val details: ProfileDetails?, input: ProfileInput?) {
    val id = original?.id ?: UUID.randomUUID().toString()
    val address = TextFieldState(input?.address ?: original?.address.orEmpty())
    val name = TextFieldState(input?.name ?: original?.name.orEmpty())
    val signature = if (input == null) SignatureEditor(details?.outgoing)
        else SignatureEditor(SignatureText(input.signature, input.signatureStyles), false)
    val imapHost = TextFieldState(input?.imapHost ?: original?.host.orEmpty())
    val imapPort = TextFieldState(input?.imapPort ?: (original?.port ?: 993).toString())
    val imapLogin = TextFieldState(input?.imapLogin ?: original?.login.orEmpty())
    val password = TextFieldState()
    val smtpHost = TextFieldState(input?.smtpHost ?: details?.outgoing?.host.orEmpty())
    val smtpPort = TextFieldState(input?.smtpPort ?: (details?.outgoing?.port ?: 465).toString())
    val smtpLogin = TextFieldState(input?.smtpLogin ?: details?.login.orEmpty())
    val smtpPassword = TextFieldState()
    var manual by mutableStateOf(input?.manual ?: original?.let { account ->
        MailService.from(account.provider).takeIf {
            details != null && it.matches(account, details.outgoing, details.login)
        } ?: MailService.CUSTOM
    })
    var outgoingLater by mutableStateOf(input?.outgoingLater ?: (details != null && !details.outgoing.ready))
    var mirror by mutableStateOf(input?.mirror ?: (original?.mirrorFolders == true))
    var shared by mutableStateOf(input?.shared ?: details?.shared ?: true)
    var security by mutableStateOf(input?.security ?: details?.outgoing?.security ?: "TLS")

    fun snapshot() = ProfileInput(
        address = address.text.toString(), name = name.text.toString(), manual = manual, mirror = mirror,
        signature = signature.value.text, signatureStyles = signature.value.encoded,
        imapHost = imapHost.text.toString(), imapPort = imapPort.text.toString(), imapLogin = imapLogin.text.toString(),
        smtpHost = smtpHost.text.toString(), smtpPort = smtpPort.text.toString(), smtpLogin = smtpLogin.text.toString(),
        security = security, shared = shared, outgoingLater = outgoingLater,
    )

    val email get() = address.text.toString().trim()
    val service get() = manual ?: MailService.detect(email)
    val custom get() = service == MailService.CUSTOM

    fun values(): Account {
        val host = if (custom) imapHost.text.toString().trim().lowercase() else service.imap
        val port = if (custom) imapPort.text.toString().toIntOrNull() ?: 0 else 993
        val login = if (custom) imapLogin.text.toString().trim().ifBlank { email } else service.imapLogin(email)
        return Account(id, host, port, login, email, name.text.toString().trim(), service.id, mirror,
            original?.folderNames.orEmpty())
    }

    fun outgoing(): Outgoing {
        val host = when {
            outgoingLater -> ""
            custom -> smtpHost.text.toString().trim().lowercase()
            else -> service.smtp
        }
        val port = when {
            outgoingLater -> 465
            custom -> smtpPort.text.toString().toIntOrNull() ?: 0
            else -> service.smtpPort
        }
        val sender = details?.outgoing?.address?.takeIf { it.isNotBlank() } ?: email
        val content = signature.value
        return Outgoing(host, port, sender, content.text, if (custom) security else service.smtpSecurity, content.encoded)
    }

    val sendLogin get() = if (custom) smtpLogin.text.toString().trim().ifBlank { email } else service.smtpLogin(email)

    fun validation(a: Account, out: Outgoing): Int? = when {
        original == null && !senderAddress(a.address) -> R.string.profile_form_invalid_address
        a.name.length > 128 || a.name.any { it.isISOControl() } -> R.string.profile_form_invalid_title
        !validHost(a.host) || a.port !in 1..65535 || a.login.isBlank() ||
            (original == null && password.text.isEmpty()) -> R.string.invalid_settings
        original != null && !original.sameMailbox(a) -> R.string.profile_form_same_server
        !outgoingLater && (!out.ready || sendLogin.isBlank()) -> R.string.settings_invalid_smtp
        out.signature.length > 4096 -> R.string.profile_form_sign_hint
        !outgoingLater && !shared && smtpPassword.text.isEmpty() && original == null ->
            R.string.profile_form_fresh_password
        else -> null
    }

    fun clearPasswords() {
        password.clearText()
        smtpPassword.clearText()
    }
}

@Composable
internal fun ProfileEditor(model: InboxModel, account: Account?, close: () -> Unit) {
    if (account == null) {
        val fields = rememberProfileInput(null, null, { ProfileFields(null, null, it) }, ProfileFields::snapshot)
        ProfileForm(model, fields, close)
    } else {
        WithProfileDetails(account) { details ->
            key(account) {
                val fields = rememberProfileInput(
                    account, details, { ProfileFields(account, details, it) }, ProfileFields::snapshot,
                )
                ProfileForm(model, fields, close)
            }
        }
    }
}

@Composable
private fun ProfileForm(model: InboxModel, fields: ProfileFields, close: () -> Unit) {
    val original = fields.original
    val details = fields.details
    val app = LocalContext.current.applicationContext
    val focus = LocalFocusManager.current
    val scope = rememberCoroutineScope()
    var checking by remember { mutableStateOf(false) }
    var consent by remember { mutableStateOf<Boolean?>(null) }
    var result by remember { mutableStateOf<Int?>(null) }
    var failedStage by remember { mutableStateOf("") }
    var attempted by remember { mutableStateOf(false) }
    val transfers by BackgroundSync.transfers.collectAsState()
    val syncing = transfers[original?.id]?.running == true
    val busy = checking || model.checkingFolders
    val candidate = fields.values()
    val outgoing = fields.outgoing()
    val smtpLogin = fields.sendLogin
    val service = fields.service
    val imapPassword = fields.password.text
    val smtpPassword = fields.smtpPassword.text
    val target = SmtpTarget(outgoing, smtpLogin, fields.shared)
    val reenter = details != null && outgoing.ready && target != details.target
    val changedSMTP = details == null || outgoing.needsConfirmation(details.outgoing) || target != details.target
    val custom = fields.custom

    LaunchedEffect(service) {
        fields.clearPasswords()
        if (!custom && original == null) {
            fields.outgoingLater = false
            fields.shared = true
        }
    }
    LaunchedEffect(candidate, outgoing, smtpLogin, fields.shared, imapPassword, smtpPassword) {
        result = null
        failedStage = ""
        attempted = false
    }
    fun back() {
        when {
            consent != null -> consent = null
            checking -> Unit
            model.checkingFolders -> model.cancelFolderCheck()
            else -> {
                fields.clearPasswords()
                close()
            }
        }
    }
    BackHandler { back() }
    fun submit(save: Boolean, confirmed: Boolean = false, approval: SmtpApproval? = null) {
        focus.clearFocus()
        if (checking || model.checkingFolders || BuildConfig.DEMO || service == MailService.OUTLOOK) return
        failedStage = ""
        attempted = false
        result = null
        val invalid = fields.validation(candidate, outgoing)
        if (invalid != null) {
            result = invalid
            return
        }
        if (model.settingsBusy || original != null && BackgroundSync.running(original.id)) {
            result = R.string.mapping_busy
            return
        }
        if (original == null && model.profiles.any { it.sameMailbox(candidate) }) {
            result = R.string.profile_form_duplicate
            return
        }
        if (!confirmed && changedSMTP && outgoing.ready && (custom || original != null)) {
            consent = save
            return
        }
        if (reenter && approval == null) return
        consent = null
        val shared = fields.shared || !outgoing.ready
        checking = true
        scope.launch {
            var stage = ""
            try {
                val store = AccountStore(app)
                val saved = if (original == null) null else withContext(profileIO) {
                    checkNotNull(store.load(original.id)).also {
                        check(details != null && it.account == original &&
                            it.outgoing == details.outgoing && it.smtpTarget == details.target)
                    }
                }
                val incoming = if (shared && approval != null) approval.entered
                    else imapPassword.toString().ifEmpty { checkNotNull(saved).password }
                val separate = if (shared) null else approval?.entered ?:
                    smtpPassword.toString().ifEmpty { checkNotNull(saved).smtpPassword }
                val credentials = Credentials(candidate, incoming, outgoing, smtpLogin, separate)
                if (saved != null) check(credentials.canReplace(saved, approval))
                val checkConnection = !save || changedSMTP || imapPassword.isNotEmpty() || smtpPassword.isNotEmpty()
                if (original != null && checkConnection) {
                    stage = "IMAP"
                    withContext(Dispatchers.IO) {
                        Bridge.checkFolders(candidate.host, candidate.port.toLong(), candidate.login, incoming)
                    }
                }
                if (checkConnection && outgoing.ready) {
                    stage = "SMTP"
                    withContext(Dispatchers.IO) {
                        Bridge.checkSMTPWithSecurity(outgoing.host, outgoing.port.toLong(), smtpLogin,
                            credentials.smtpPassword, outgoing.security)
                    }
                }
                stage = ""
                when {
                    original == null -> {
                        if (model.settingsBusy) {
                            result = R.string.mapping_busy
                        } else {
                            attempted = true
                            model.connect(credentials)
                        }
                    }
                    save -> {
                        if (!BackgroundSync.beginConfiguration(original.id)) {
                            result = R.string.mapping_busy
                            return@launch
                        }
                        try {
                            withContext(NonCancellable) {
                                withContext(profileIO) { store.update(credentials, approval) }
                                model.profileUpdated(candidate)
                                if (imapPassword.isNotEmpty() || shared && approval != null) {
                                    BackgroundSync.credentialsChanged(candidate.id)
                                }
                            }
                        } finally {
                            BackgroundSync.endConfiguration()
                        }
                        fields.clearPasswords()
                        close()
                    }
                    else -> {
                        result = R.string.profile_form_success
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val reason = when (e.message) {
                    "tls" -> R.string.profile_form_tls_failure
                    else -> syncError(e) ?: R.string.storage_failure
                }
                failedStage = stage
                result = reason
            } finally {
                checking = false
            }
        }
    }

    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 6.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = ::back)
            Label(stringResource(if (original == null) R.string.profiles_add else R.string.profiles_edit),
                20, Modifier.weight(1f), weight = FontWeight.Bold, lines = 2)
        }
        Divider()
        if (consent != null) {
            Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp)) {
                Label(stringResource(R.string.settings_trust), 19, weight = FontWeight.Bold, lines = 2)
                if (reenter) {
                    Label(stringResource(R.string.profile_form_endpoint, candidate.host, candidate.port,
                        "TLS", candidate.login), 15, lines = Int.MAX_VALUE)
                    ConfirmSmtp(candidate, details.target, target) { submit(consent == true, true, it) }
                } else {
                    ServerSummary(candidate, outgoing, smtpLogin)
                    Label(stringResource(R.string.profile_form_consent), 15, lines = Int.MAX_VALUE)
                    PrimaryButton(stringResource(R.string.settings_confirm)) { submit(consent == true, true) }
                }
                PrimaryButton(stringResource(R.string.cancel)) { consent = null }
            }
            return@Column
        }
        Column(Modifier.fillMaxWidth().weight(1f).verticalScroll(rememberScrollState())
            .padding(horizontal = 18.dp, vertical = 16.dp), verticalArrangement = Arrangement.spacedBy(15.dp)) {
            if (original != null) {
                Row(Modifier.fillMaxWidth().clickable(enabled = !busy && !syncing, role = Role.Button) {
                    if (candidate != original || outgoing != details?.outgoing || changedSMTP ||
                        imapPassword.isNotEmpty() || smtpPassword.isNotEmpty()) {
                        result = R.string.profile_form_save_first
                        failedStage = ""
                    } else {
                        attempted = true
                        model.checkFolders(original)
                    }
                }.heightIn(min = 44.dp), verticalAlignment = Alignment.CenterVertically) {
                    Icon(Glyph.Folder, Ink.link, 20)
                    Label(stringResource(R.string.profile_form_folder), 15, Modifier.weight(1f).padding(start = 10.dp),
                        color = Ink.link, lines = 2)
                    Icon(Glyph.Forward, Ink.link, 17)
                }
            }
            AccountField(R.string.profile_form_email, stringResource(R.string.login_hint), fields.address,
                KeyboardType.Email, !busy && original == null)
            ProviderPicker(fields.manual ?: service.takeUnless { it == MailService.CUSTOM && !senderAddress(fields.email) },
                !busy && original == null) { fields.manual = it }
            if (original != null) Label(stringResource(R.string.profile_form_same_server), 14,
                color = Ink.muted, lines = Int.MAX_VALUE)
            if (custom) {
                CustomServers(fields, !busy, reenter)
            } else {
                ServerSummary(candidate, outgoing, smtpLogin)
                if (service == MailService.OUTLOOK) {
                    Label(stringResource(R.string.profile_form_oauth), 15, color = Ink.error, lines = Int.MAX_VALUE)
                } else {
                    PasswordField(R.string.profile_form_app_password, fields.password, !busy, original != null)
                    Label(stringResource(R.string.profile_form_credentials), 14, color = Ink.muted, lines = 4)
                }
            }
            AccountField(R.string.profile_form_name, stringResource(R.string.profile_form_placeholder),
                fields.name, KeyboardType.Text, !busy)
            ProfileCheck(R.string.profile_form_mirror, fields.mirror, !busy) { fields.mirror = it }
            Label(stringResource(R.string.profile_form_mirror_hint), 14, color = Ink.muted, lines = Int.MAX_VALUE)
            Divider()
            SignatureField(fields.signature, !busy)
            if (original == null) {
                CleanupNotice()
                Label(stringResource(R.string.privacy), 13, color = Ink.muted, lines = Int.MAX_VALUE)
            }
        }
        Divider()
        Column(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)) {
            if (syncing && !busy) {
                Label(stringResource(R.string.syncing), 15, color = Ink.link, lines = 2)
            } else if (busy) {
                Label(stringResource(R.string.profile_form_checking), 15, color = Ink.link, lines = 2)
                if (model.checkingFolders) PrimaryButton(stringResource(R.string.cancel), model::cancelFolderCheck)
            } else {
                val message = result ?: if (attempted) model.problem else null
                if (message != null) {
                    val text = stringResource(message)
                    val color = if (message == R.string.profile_form_success) Ink.link else Ink.problem(message)
                    Label(if (failedStage.isBlank()) text else stringResource(R.string.profile_form_error, failedStage, text),
                        14, color = color, lines = Int.MAX_VALUE)
                }
                if (service != MailService.OUTLOOK) {
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        if (original != null) {
                            Box(Modifier.weight(1f)) {
                                PrimaryButton(stringResource(R.string.profile_form_save)) { submit(true) }
                            }
                        }
                        Box(Modifier.weight(1f)) {
                            PrimaryButton(stringResource(R.string.connect)) { submit(false) }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun Panel(title: Int, content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.fillMaxWidth().background(Ink.top, RoundedCornerShape(16.dp)).padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Label(stringResource(title), 16, weight = FontWeight.SemiBold, lines = 2)
        content()
    }
}

@Composable
private fun ServerSummary(account: Account, outgoing: Outgoing, smtpLogin: String) {
    Panel(R.string.profile_form_imap) {
        Label(stringResource(R.string.profile_form_endpoint, account.host, account.port, "TLS", account.login),
            15, lines = Int.MAX_VALUE)
    }
    if (outgoing.ready) Panel(R.string.profile_form_smtp) {
        Label(stringResource(R.string.profile_form_endpoint, outgoing.host, outgoing.port, outgoing.security, smtpLogin),
            15, lines = Int.MAX_VALUE)
    }
}

@Composable
private fun PasswordField(label: Int, state: TextFieldState, enabled: Boolean, reuse: Boolean) {
    AccountField(label, if (reuse) "••••••••" else stringResource(R.string.password_hint),
        state, KeyboardType.Password, enabled, togglePassword = true)
    if (reuse) Label(stringResource(R.string.profile_form_reuse_password), 13, color = Ink.muted, lines = 3)
}

@Composable
private fun CustomServers(fields: ProfileFields, enabled: Boolean, reenter: Boolean) {
    val existing = fields.original != null
    val defaultLogin = fields.email.ifBlank { stringResource(R.string.login_hint) }
    Panel(R.string.profile_form_imap) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            AccountField(R.string.account_host, stringResource(R.string.server_hint), fields.imapHost,
                KeyboardType.Uri, enabled && !existing, Modifier.weight(1f))
            AccountField(R.string.account_port, "993", fields.imapPort,
                KeyboardType.Number, enabled && !existing, Modifier.width(104.dp))
        }
        Label(stringResource(R.string.tls_only), 14, color = Ink.muted, lines = 2)
        AccountField(R.string.account_login, defaultLogin, fields.imapLogin, KeyboardType.Email, enabled && !existing)
        if (!reenter || !fields.shared) {
            PasswordField(R.string.profile_form_incoming_login, fields.password, enabled, existing)
        }
    }
    if (fields.details?.outgoing?.ready != true) {
        ProfileCheck(R.string.profile_form_later, fields.outgoingLater, enabled) { fields.outgoingLater = it }
    }
    if (!fields.outgoingLater) Panel(R.string.profile_form_smtp) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            AccountField(R.string.settings_smtp_host, "smtp.example.com", fields.smtpHost,
                KeyboardType.Uri, enabled, Modifier.weight(1f))
            AccountField(R.string.settings_smtp_port, "465", fields.smtpPort, KeyboardType.Number, enabled, Modifier.width(106.dp))
        }
        SmtpSecurity(fields.security, enabled) { method ->
            if (fields.smtpPort.text.toString() in setOf("465", "587")) {
                fields.smtpPort.setTextAndPlaceCursorAtEnd(if (method == "TLS") "465" else "587")
            }
            fields.security = method
        }
        AccountField(R.string.profile_form_smtp_login, defaultLogin, fields.smtpLogin, KeyboardType.Email, enabled)
        ProfileCheck(R.string.profile_form_shared, fields.shared, enabled) {
            fields.shared = it
            fields.smtpPassword.clearText()
        }
        if (reenter) {
            Label(stringResource(R.string.smtp_next_step), 14, color = Ink.link, lines = Int.MAX_VALUE)
        } else if (!fields.shared) {
            PasswordField(R.string.profile_form_smtp_password, fields.smtpPassword, enabled, fields.details?.shared == false)
        }
    }
}

@Composable
internal fun CleanupNotice() {
    val context = LocalContext.current
    val policy = remember(context) { cleanupPolicy(context) }
    if (policy.spam <= 0 && policy.trash <= 0) return
    val warning = listOfNotNull(
        stringResource(R.string.cleanup_new_profiles),
        if (policy.spam > 0) stringResource(R.string.cleanup_new_spam, policy.spam) else null,
        if (policy.trash > 0) stringResource(R.string.cleanup_new_trash, policy.trash) else null,
    )
    Label(warning.joinToString(" "), 15, color = Ink.link, lines = Int.MAX_VALUE)
}
