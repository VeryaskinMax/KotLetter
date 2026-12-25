package ru.kotletter.android

import org.json.JSONObject

private val payload = """
{"version":1,"settings":{"language":"ru","images":"ask","intervalSeconds":60,"scale":113},
 "profiles":[{"ref":"p1","name":"Дом","address":"user@example.test","provider":"custom",
 "imap":{"host":"imap.example.test","port":993,"security":"TLS","login":"user"},
 "smtp":{"host":"smtp.example.test","port":587,"security":"STARTTLS","login":"out"},
 "folders":[{"remote":"INBOX","delimiter":"/","local":"Входящие","selected":true},
 {"remote":"A","delimiter":"/","local":"Почта/Счета","selected":true},
 {"remote":"B","delimiter":"/","local":"Почта/Счета","selected":true}],
 "rules":[{"name":"Разбор","field":"subject","op":"contains","value":"Счёт","target":"Почта/Счета","enabled":true}],
 "blocked":[]}]}
""".trimIndent()

fun main() {
    fun decode(input: String) = MacTransfer.decode(input.encodeToByteArray())
    val transfer = decode(payload)
    check(transfer.settings!!.minutes == 15 && transfer.settings.percent == 115)
    check(transfer.settings.images == ImagePolicy.ASK)
    val images = listOf(ImagePolicy.NEVER, ImagePolicy.ASK, ImagePolicy.ALWAYS)
    // A personal choice on the phone must survive a more permissive import.
    for ((current, mode) in images.withIndex()) for (logos in listOf(false, true)) {
        val local = ImportPrivacy(mode, logos)
        for ((incoming, next) in images.withIndex()) for (online in listOf(false, true)) {
            val target = ImportPrivacy(next, online)
            val unchanged = target.applyTo(local)
            check(unchanged.images == images[minOf(current, incoming)])
            check(unchanged.onlineLogos == (local.onlineLogos && target.onlineLogos))
            val allowPictures = target.applyTo(local, allowImages = true)
            check(allowPictures.images == next)
            check(allowPictures.onlineLogos == (local.onlineLogos && target.onlineLogos))
            val allowIcons = target.applyTo(local, allowLogos = true)
            check(allowIcons.images == unchanged.images)
            check(allowIcons.onlineLogos == (unchanged.images != ImagePolicy.NEVER && target.onlineLogos))
            val explicitlyAllowed = target.applyTo(local, true, true)
            check(explicitlyAllowed.images == next && explicitlyAllowed.onlineLogos == target.onlineLogos)
        }
    }
    // A dormant preference hidden by NEVER also needs consent when imported settings omit logos.
    val hiddenIcons = ImportPrivacy(ImagePolicy.NEVER, true)
    val proposed = hiddenIcons.incoming(transfer.settings)
    check(proposed.requestsLogos(hiddenIcons))
    check(!proposed.applyTo(hiddenIcons, allowImages = true).onlineLogos)
    // More restrictive policy set after preview must survive committing the import.
    val settings = decode(payload.replace("\"ask\"", "\"always\",\"logos\":true")).settings!!
    val originalPolicy = ImportPrivacy(ImagePolicy.ALWAYS, true)
    val strict = ImportPrivacy(ImagePolicy.NEVER, false)
    val consent = ImportConsent()
    check(consent.resolve(originalPolicy, settings) == originalPolicy)
    check(consent.resolve(strict, settings) == strict)
    check(ImportConsent(images = true).resolve(strict, settings) == ImportPrivacy(ImagePolicy.ALWAYS, false))
    check(ImportConsent(true, true).resolve(strict, settings) == originalPolicy)
    val p = transfer.profiles.single()
    // A later scan can reuse p1, or even a sender address on another host.
    val second = decode(payload.replace("imap.example.test", "alt.example.test")).profiles.single()
    val waiting = listOf(p, second)
    val snapshot = waiting.map(::WaitingMailbox)
    check(remainingProfiles(waiting, snapshot, setOf(0)).single() === second)
    check(remainingProfiles(waiting, snapshot, setOf(0, 1)).isEmpty())
    check(runCatching { remainingProfiles(waiting, snapshot, emptySet()) }.isFailure)
    check(runCatching { remainingProfiles(waiting, snapshot, setOf(2)) }.isFailure)
    check(runCatching { remainingProfiles(waiting.reversed(), snapshot, setOf(1)) }.isFailure)
    check(transfer.passwordRefs.isEmpty())
    fun offered(refs: String) = decode(payload.replace("\"version\":1", "\"version\":1,\"passwordRefs\":$refs"))
    check(offered("[\"p1\"]").passwordRefs == setOf("p1"))
    for (refs in listOf("[]", "[\"p2\"]", "[\"p1\",\"p1\"]", "[true]", "null")) {
        check(runCatching { offered(refs) }.isFailure)
    }
    fun frame(vararg values: String): ByteArray {
        val out = java.io.ByteArrayOutputStream()
        val stream = java.io.DataOutputStream(out)
        values.forEach { val bytes = it.encodeToByteArray(); stream.writeShort(bytes.size); stream.write(bytes) }
        return out.toByteArray()
    }
    val packet = frame("p1", "пароль", "пароль")
    val same = decodePasswords(packet, listOf(p)).single()
    check(same.imap == "пароль" && same.smtp == null && packet.all { it == 0.toByte() })
    val separate = p.deferred(true, true, false, null)
    val pair = decodePasswords(frame("p1", "abc", "def"), listOf(separate)).single()
    check(pair.imap == "abc" && pair.smtp == "def")
    check(!separate.waitingRecord().toString().contains("abc"))
    for (bad in listOf(frame("p2", "x", "x"), frame("p1", "a", "b"), frame("p1", "x"),
        frame("p1", "", ""), frame("p1", "a", "a", "tail"), byteArrayOf(127, 0))) {
        check(runCatching { decodePasswords(bad, listOf(p)) }.isFailure)
        check(bad.all { it == 0.toByte() })
    }
    check(p.supported && p.account.login == "user" && p.smtpLogin == "out")
    check(p.outgoing.security == "STARTTLS" && p.outgoing.port == 587)
    val original = checkNotNull(p.folders)
    val choices = p.choices(original + FolderMapping("new", "new", "/", true, true))
    check(!choices.last().selected && choices.count { it.local == "Почта/Счета" } == 2)
    check(runCatching { p.choices(original.dropLast(1)) }.isFailure)
    val rules = p.mergedRules(MailRules())
    check(!rules.resolvedBy(choices))
    check(rules.resolvedBy(choices.dropLast(2)))
    check(decode(payload).profiles.single().mergedRules(rules) == rules)
    val saved = Credentials(p.account, "mock", p.outgoing, p.smtpLogin)
    val savedForLater = p.deferred(false, false, false, true)
    val later = MacProfile.fromWaitingRecord(JSONObject(savedForLater.waitingRecord().toString()))
    check(later.notifyOnLogin == true && !later.shared && later.folders == null && later.rules == null && later.blocked == null)
    check(p.raw.has("folders") && p.raw.has("rules") && p.shared && p.notifyOnLogin == null)
    check(MacProfile.fromWaitingRecord(p.waitingRecord()).notifyOnLogin == null)
    check(runCatching { decode(payload.replace("\"ref\"", "\"notify\":true,\"ref\"")) }.isFailure)
    check(p.compatible(saved))
    for ((before, after) in listOf("smtp.example" to "smtp2.example", "587" to "465", "STARTTLS" to "TLS",
            "imap.example" to "imap2.example", "993" to "143", "\"out\"" to "\"other\"", "user@" to "alias@")) {
        check(!decode(payload.replace(before, after)).profiles.single().compatible(saved))
    }
    val both = JSONObject(payload)
    val list = both.getJSONArray("profiles")
    list.put(list.getJSONObject(0))
    check(runCatching { decode(both.toString()) }.isFailure)
    for (bad in listOf(payload.replace("\"version\":1", "\"version\":2"),
            payload.replace("\"version\":1", "\"version\":1,\"version\":1"),
            payload.replace("\"version\":1", "\"password\":\"secret\",\"version\":1"),
            payload.replace("Почта/Счета", "../Счета"), payload.replace("contains", "unsupported"),
            payload.replace("INBOX", "missing"), payload.replace("true", "\"true\""),
            payload.replace("993", "65536"), payload + "{}", "[".repeat(10000), "x".repeat(2097153))) {
        check(runCatching { decode(bad) }.isFailure)
    }
    check(!decode(payload.replace("\"ref\"", "\"auth\":\"oauth\",\"ref\"")).profiles.single().supported)
    check(decode("""{"version":1,"settings":{"theme":"dark"},"profiles":[]}""").settings!!.theme == "DARK")
}
