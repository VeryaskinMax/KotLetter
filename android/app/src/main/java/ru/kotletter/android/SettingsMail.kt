package ru.kotletter.android

// Only authenticated TLS endpoints are eligible for a provider default.
// The login's domain is not evidence of who runs the mailbox.
internal fun defaultOutgoing(imapHost: String, imapPort: Int, login: String): Outgoing {
    val host = if (imapPort != 993) "" else when (imapHost.lowercase()) {
        "imap.beget.com" -> "smtp.beget.com"
        "imap.gmail.com" -> "smtp.gmail.com"
        "imap.yandex.ru" -> "smtp.yandex.ru"
        "imap.mail.ru" -> "smtp.mail.ru"
        else -> ""
    }
    return Outgoing(host, 465, login.takeIf(::senderAddress).orEmpty())
}

private val dnsLabel = Regex("[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?")
private val localPart = Regex("[A-Za-z0-9!#$%&'*+/=?^_{}|~.\u0060-]+")

internal fun validHost(name: String) =
    name.length in 1..253 && name.split('.').all { dnsLabel.matches(it) }

// The core supplies Draft.From to SMTP MAIL FROM as well as the From header.
// A display name, address list or additional header must never reach MAIL FROM.
internal fun senderAddress(value: String): Boolean {
    val local = value.substringBefore('@')
    val domain = value.substringAfter('@', "")
    return value.length <= 254 && local.length in 1..64 && localPart.matches(local) &&
        !local.startsWith('.') && !local.endsWith('.') && ".." !in local && validHost(domain)
}

internal data class Outgoing(
    val host: String,
    val port: Int,
    val address: String,
    val signature: String = "",
    val security: String = "TLS",
    val signatureStyles: String = "",
) {
    val ready: Boolean get() = validHost(host) && port in 1..65535 && senderAddress(address) &&
        (security == "TLS" || security == "STARTTLS") && signature.length <= 4096 && '\u0000' !in signature

    fun needsConfirmation(previous: Outgoing): Boolean =
        host != previous.host || port != previous.port || security != previous.security || address != previous.address
}

// IDs, aliases, hosts and login rules match MailProvider in the desktop client.
// Do not automatically redirect a password based on a suffix match.
internal enum class MailService(
    val id: String, val imap: String, val smtp: String, private vararg val domains: String,
) {
    YANDEX("yandex", "imap.yandex.ru", "smtp.yandex.ru", "yandex.ru", "ya.ru", "yandex.com", "yandex.kz", "yandex.by"),
    GMAIL("gmail", "imap.gmail.com", "smtp.gmail.com", "gmail.com", "googlemail.com"),
    OUTLOOK("outlook", "outlook.office365.com", "smtp-mail.outlook.com", "outlook.com", "hotmail.com", "live.com", "msn.com"),
    MAIL("mail", "imap.mail.ru", "smtp.mail.ru", "mail.ru", "inbox.ru", "list.ru", "bk.ru", "internet.ru"),
    ICLOUD("icloud", "imap.mail.me.com", "smtp.mail.me.com", "icloud.com", "me.com", "mac.com"),
    CUSTOM("custom", "", "");

    val smtpSecurity get() = if (this == OUTLOOK || this == ICLOUD) "STARTTLS" else "TLS"
    val smtpPort get() = if (smtpSecurity == "STARTTLS") 587 else 465

    fun imapLogin(address: String): String =
        if (this == ICLOUD || this == YANDEX && detect(address) == YANDEX) address.substringBefore('@') else address

    fun smtpLogin(address: String): String =
        if (this == YANDEX) imapLogin(address) else address

    // A preset must never silently replace a manually approved SMTP host,
    // encryption mode or login when the user only edits the profile name.
    fun matches(account: Account, outgoing: Outgoing, sendLogin: String): Boolean =
        this != CUSTOM && account.host == imap && account.port == 993 && account.login == imapLogin(account.address) &&
            outgoing.host == smtp && outgoing.port == smtpPort && outgoing.security == smtpSecurity &&
            sendLogin == smtpLogin(account.address)

    companion object {
        fun from(id: String): MailService = entries.firstOrNull { it.id == id } ?: CUSTOM
        fun detect(address: String): MailService {
            val parts = address.trim().lowercase().split('@')
            if (parts.size != 2 || parts[0].isBlank()) return CUSTOM
            return entries.firstOrNull { parts[1] in it.domains } ?: CUSTOM
        }
    }
}

internal data class Account(
    val id: String, val host: String, val port: Int, val login: String,
    val address: String = login, val name: String = "", val provider: String = "custom",
    val mirrorFolders: Boolean = false,
    val folderNames: Map<String, String> = emptyMap(),
) {
    val title: String get() = name.ifBlank { address.ifBlank { login } }

    // A different endpoint or different login must get its own database.
    fun sameMailbox(other: Account): Boolean =
        host.equals(other.host, ignoreCase = true) && port == other.port && login == other.login
}

// Never put passwords in an auto-generated toString() or saved activity state.
internal class Credentials(
    val account: Account,
    val password: String,
    val outgoing: Outgoing = defaultOutgoing(account.host, account.port, account.login),
    val smtpLogin: String = account.login,
    smtpPassword: String? = null,
    val rules: MailRules = MailRules(),
) {
    val samePassword: Boolean = smtpPassword == null
    val smtpPassword: String = smtpPassword ?: password

    fun withRules(value: MailRules) = Credentials(account, password, outgoing, smtpLogin,
        smtpPassword.takeUnless { samePassword }, value)

    val smtpTarget get() = SmtpTarget(outgoing, smtpLogin, samePassword)

    // A signature, display name or From alias doesn't change the SMTP recipient
    // of the credential. Changing the password source itself does.
    fun canReplace(previous: Credentials, approval: SmtpApproval?): Boolean =
        account.id == previous.account.id && account.sameMailbox(previous.account) &&
            account.address == previous.account.address &&
            (smtpTarget == previous.smtpTarget || outgoing.host.isEmpty() ||
                (outgoing.ready && approval?.matches(this) == true))
}

internal data class SmtpTarget(
    val host: String, val port: Int, val security: String, val login: String, val shared: Boolean,
) {
    constructor(out: Outgoing, login: String, shared: Boolean) :
        this(out.host.lowercase(), out.port, out.security, login, shared)
}

// The form needs only server metadata. Read credentials again from the store
// when verifying or persisting, never from a form restored after unlocking.
internal class ProfileDetails(val outgoing: Outgoing, val login: String, val shared: Boolean) {
    val target = SmtpTarget(outgoing, login, shared)
}

// Explicit allowlist. Preserve partial input (including empty ports) without
// retaining field undo histories, passwords, verification results or approvals.
internal class ProfileInput(
    val address: String, val smtpHost: String, val smtpPort: String,
    val signature: String, val signatureStyles: String,
    val name: String = "", val manual: MailService? = null, val mirror: Boolean = false,
    val imapHost: String = "", val imapPort: String = "", val imapLogin: String = "",
    val smtpLogin: String = "", val security: String = "TLS", val shared: Boolean = true,
    val outgoingLater: Boolean = false,
)

internal class InterruptedProfileForm(
    private val session: String, private val account: Account?, private val details: ProfileDetails?,
    private val input: ProfileInput,
) {
    fun restore(session: String, account: Account?, details: ProfileDetails?): ProfileInput? =
        input.takeIf {
            session == this.session && account == this.account &&
                details?.outgoing == this.details?.outgoing && details?.target == this.details?.target
        }
}

// Constructed from an empty, non-saveable field on the confirmation screen.
// Scope the approval to one specific profile, destination and typed password.
internal class SmtpApproval(
    private val profile: String,
    private val target: SmtpTarget,
    val entered: String,
) {
    init { require(entered.isNotEmpty()) }
    fun matches(item: Credentials) =
        profile == item.account.id && target == item.smtpTarget && entered == item.smtpPassword
}
