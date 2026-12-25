package ru.kotletter.android

import org.json.JSONObject

// Profile metadata and opaque credentials only, no platform key or network required.
// Compile with SettingsMail.kt, MailRules.kt, AccountStore.kt and the SDK jar. For execution,
// Android Studio layoutlib.jar provides an Android-compatible org.json runtime.
fun main() {
    val legacy = JSONObject("""{
        "id":"ee30db45-8029-4e5f-a795-940c60908c24","host":"imap.beget.com",
        "port":993,"login":"reader@example.test","password":"test1"
    }""")
    val v1 = ProfileBook.decode(legacy)
    check(v1.entries.size == 1 && v1.activeID == legacy.getString("id"))
    check(v1.active.outgoing == Outgoing("smtp.beget.com", 465, "reader@example.test"))
    check(v1.active.account.folderNames.isEmpty())
    check(v1.active.samePassword && v1.active.smtpPassword == "test1")
    legacy.put("outgoing", JSONObject("""{
        "host":"different.example.test","port":1465,"address":"alias@example.test","signature":"Подпись"
    }"""))
    val previous = ProfileBook.decode(legacy).active
    check(previous.outgoing == Outgoing("different.example.test", 1465, "alias@example.test", "Подпись"))
    check(previous.account.address == "reader@example.test" && previous.account.name.isEmpty())
    val second = Credentials(Account("4cfa745e-db6e-456f-9372-019742de3c6a", "imap.mail.me.com", 993,
        "user", "user@icloud.com", "Рабочая", "icloud", true, folderNames = mapOf("Входящие" to "Новое")), "test2",
        Outgoing("smtp.mail.me.com", 587, "user@icloud.com", "Текст", "STARTTLS", "\u0101".repeat(5)), "user@icloud.com", "test3")
    val updated = ProfileBook(listOf(previous, second), second.account.id)
    val encoded = updated.encode()
    val reopened = ProfileBook.decode(JSONObject(encoded.toString()))
    check(reopened.entries.map { it.account } == listOf(previous.account, second.account))
    check(reopened.active.account == second.account && reopened.active.outgoing == second.outgoing)
    check(reopened.active.password == "test2" && reopened.active.smtpPassword == "test3" && !reopened.active.samePassword)
    check(reopened.active.smtpLogin == second.smtpLogin)
    check(reopened.entries.first().outgoing == previous.outgoing)
    check(reopened.entries.first().smtpPassword == "test1" && reopened.entries.first().samePassword)
    val order = listOf(second.account.id, previous.account.id)
    val sorted = ProfileBook.decode(JSONObject(reopened.reordered(order).encode().toString()))
    check(sorted.entries.map { it.account.id } == order && sorted.activeID == reopened.activeID)
    check(sorted.reordered(order.reversed()).encode().toString() == reopened.encode().toString())
    for (invalid in listOf(order.take(1), order + "extra", listOf(order.first(), order.first()),
        listOf(order.first(), "unknown"))) {
        check(runCatching { reopened.reordered(invalid) }.isFailure)
    }
    check(runCatching { ProfileBook(listOf(previous, previous), previous.account.id) }.isFailure)
    check(runCatching { ProfileBook(listOf(second), previous.account.id) }.isFailure)
    check(runCatching { ProfileBook.decode(encoded.put("version", 3)) }.isFailure)
    check(runCatching { ProfileBook.decode(legacy.put("id", "../mail")) }.isFailure)
}
