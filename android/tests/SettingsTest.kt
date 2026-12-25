package ru.kotletter.android

fun main() {
    val email = "user+test@domain.example"
    val known = defaultOutgoing("IMAP.BEGET.COM", 993, email)
    check(known.host == "smtp.beget.com" && known.port == 465 && known.ready)
    check(known.address == email)
    check(!known.copy(signature = "Подпись\nВторая строка").needsConfirmation(known))
    check(known.copy(host = "127.0.0.1", port = 1465).needsConfirmation(known))
    check(known.copy(port = 1465).needsConfirmation(known))
    check(known.copy(address = "new@domain.example").needsConfirmation(known))
    check(!defaultOutgoing("mail.test", 993, "user@beget.com").ready)
    check(!defaultOutgoing("imap.beget.com", 1993, email).ready)
    check(!defaultOutgoing("imap.beget.com.fake.example", 993, email).ready)
    check(!defaultOutgoing("imap.beget.com", 993, "short-login").ready)
    check(defaultOutgoing("127.0.0.1", 1993, email).copy(host = "127.0.0.1", port = 1465).ready)
    for (host in listOf("", "bad..test", "host/abc", "a@domain", "test:465", "test\n", "x\u202Eexample", "а.test")) {
        check(!known.copy(host = host).ready)
    }
    for (address in listOf("broken", "x@y@z", "$email\r\nBcc: b@c", "Name <$email>", "..x@test", "a@x,b@y")) {
        check(!known.copy(address = address).ready)
    }
    check(!known.copy(signature = "x".repeat(4097)).ready)
    check(!known.copy(port = 0).ready && !known.copy(port = 65536).ready)

    check(!known.copy(security = "NONE").ready)
    check(known.copy(security = "STARTTLS").needsConfirmation(known))
    val presets = mapOf(
        "anna@yandex.ru" to MailService.YANDEX,
        "anna@gmail.com" to MailService.GMAIL,
        "anna@live.com" to MailService.OUTLOOK,
        "anna@bk.ru" to MailService.MAIL,
        "anna@icloud.com" to MailService.ICLOUD,
    )
    for ((address, service) in presets) {
        check(MailService.detect(address.uppercase()) == service)
        check(MailService.from(service.id) == service)
        val tlsUpgrade = service in listOf(MailService.OUTLOOK, MailService.ICLOUD)
        check(service.smtpPort == if (tlsUpgrade) 587 else 465)
        check(service.smtpSecurity == if (tlsUpgrade) "STARTTLS" else "TLS")
        check(service.imapLogin(address) == if (service in listOf(MailService.YANDEX, MailService.ICLOUD)) "anna" else address)
        check(service.smtpLogin(address) == if (service == MailService.YANDEX) "anna" else address)
    }
    val gmail = Account("gmail", "imap.gmail.com", 993, "anna@gmail.com")
    val outgoing = Outgoing("smtp.gmail.com", 465, gmail.address)
    check(MailService.GMAIL.matches(gmail, outgoing, gmail.login))
    check(!MailService.GMAIL.matches(gmail, outgoing.copy(host = "relay.example.net"), gmail.login))
    check(!MailService.GMAIL.matches(gmail, outgoing.copy(port = 1465), gmail.login))
    check(!MailService.GMAIL.matches(gmail, outgoing.copy(security = "STARTTLS"), gmail.login))
    check(!MailService.GMAIL.matches(gmail, outgoing, "other"))
    check(MailService.YANDEX.imapLogin(email) == email)
    check(MailService.YANDEX.smtpLogin(email) == email)
    check(MailService.MAIL.imap == "imap.mail.ru" && MailService.MAIL.smtp == "smtp.mail.ru")
    check(MailService.GMAIL.imap == "imap.gmail.com" && MailService.GMAIL.smtp == "smtp.gmail.com")
    check(MailService.ICLOUD.imap == "imap.mail.me.com" && MailService.ICLOUD.smtp == "smtp.mail.me.com")
    check(MailService.YANDEX.imap == "imap.yandex.ru" && MailService.YANDEX.smtp == "smtp.yandex.ru")
    check(MailService.OUTLOOK.imap == "outlook.office365.com" && MailService.OUTLOOK.smtp == "smtp-mail.outlook.com")
    for (address in listOf("user@gmail.com.example.net", "user@fakegmail.com", "@gmail.com", "x@y@gmail.com")) {
        check(MailService.detect(address) == MailService.CUSTOM)
    }
    val first = Account("test", "imap.example", 993, email)
    check(!first.mirrorFolders && first.title == email)
    check(first.copy(name = "Работа").title == "Работа")
    check(first.sameMailbox(first.copy(host = "IMAP.EXAMPLE", mirrorFolders = true)))
    check(!first.sameMailbox(first.copy(login = "other@example.test")))
    check(!first.sameMailbox(first.copy(port = 143)))
    check(!first.sameMailbox(first.copy(host = "other.example")))
    val shared = Credentials(first, "synthetic")
    check(shared.samePassword && shared.smtpPassword == "synthetic" && shared.smtpLogin == email)
    val split = Credentials(first, "synthetic", known, "other", "different")
    check(!split.samePassword && split.smtpPassword == "different" && split.smtpLogin == "other")
    check("synthetic" !in shared.toString() && "different" !in split.toString())

    val original = Credentials(first, "synthetic", known)
    check(original.canReplace(original, null))
    check(Credentials(first, "synthetic", known.copy(signature = "Updated")).canReplace(original, null))
    check(Credentials(first, "synthetic", known.copy(address = "alias@domain.example")).canReplace(original, null))
    for (previous in listOf(original, split)) {
        for (change in listOf(
            known.copy(host = "smtp2.example"), known.copy(port = 1465),
            known.copy(security = "STARTTLS"), known,
        )) {
            val login = if (change == known) "another-login" else previous.smtpLogin
            val next = Credentials(first, previous.password, change, login,
                previous.smtpPassword.takeUnless { previous.samePassword })
            check(!next.canReplace(previous, null))
            fun approval(typed: String) = SmtpApproval(first.id, next.smtpTarget, typed)
            check(runCatching { approval("") }.isFailure)
            check(!next.canReplace(previous, approval("wrong")))
            check(!next.canReplace(previous, SmtpApproval("another-profile", next.smtpTarget, next.smtpPassword)))
            check(!next.canReplace(previous, SmtpApproval(first.id, previous.smtpTarget, next.smtpPassword)))
            check(next.canReplace(previous, approval(next.smtpPassword)))
            check(next.smtpPassword !in approval(next.smtpPassword).toString())
        }
    }
    val nowShared = Credentials(first, "synthetic", known, "other")
    check(!nowShared.canReplace(split, null))
    check(!split.canReplace(nowShared, null))
    check(nowShared.canReplace(split, SmtpApproval(first.id, nowShared.smtpTarget, "synthetic")))
    check(!original.canReplace(shared, null)) // adding SMTP to an IMAP-only profile

    // Switch to a password manager before finishing a port number. The input
    // is bound to one visit, even for first sign-in without an account ID.
    val input = ProfileInput(
        address = email, name = "Личный", manual = MailService.CUSTOM, mirror = true,
        signature = "AB", signatureStyles = "\u0101\u0100",
        imapHost = first.host, imapPort = "", imapLogin = "login",
        smtpHost = "relay.example", smtpPort = "58", smtpLogin = "sender", security = "STARTTLS", shared = false,
    )
    val addition = InterruptedProfileForm("add", null, null, input)
    val restored = checkNotNull(addition.restore("add", null, null))
    check(restored.imapPort.isEmpty() && restored.smtpPort == "58" && !restored.shared)
    check(restored.name == "Личный" && restored.signatureStyles == "\u0101\u0100" && restored.mirror)
    check(addition.restore("new", null, null) == null)
    check(addition.restore("add", first, null) == null)
    val details = ProfileDetails(known, email, true)
    val edit = InterruptedProfileForm("edit", first, details, input)
    check(edit.restore("edit", first.copy(), ProfileDetails(known.copy(), email, true)) === input)
    check(edit.restore("other", first, details) == null)
    check(edit.restore("edit", first.copy(id = "other"), details) == null)
    check(edit.restore("edit", first.copy(host = "new.example"), details) == null)
    check(edit.restore("edit", first, null) == null)
    check(edit.restore("edit", first, ProfileDetails(known.copy(port = 587), email, true)) == null)
    check(edit.restore("edit", first, ProfileDetails(known, "other", true)) == null)
    check(edit.restore("edit", first, ProfileDetails(known, email, false)) == null)
    check(!java.io.Serializable::class.java.isAssignableFrom(ProfileInput::class.java))
    check(ProfileInput::class.java.declaredFields.map { it.name }.toSet() == setOf(
        "address", "smtpHost", "smtpPort", "signature", "signatureStyles", "name", "manual", "mirror",
        "imapHost", "imapPort", "imapLogin", "smtpLogin", "security", "shared", "outgoingLater",
    ))
}
