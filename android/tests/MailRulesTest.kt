package ru.kotletter.android

import org.json.JSONObject

fun main() {
    val old = MailRules.decode(null)
    check(!old.active && old.payload().isEmpty())
    val address = "buyer@example.test"
    val first = MailRule(name = "Покупки", field = "subject", value = "Заказ", target = "Архив")
    val second = MailRule(name = "Семья", field = "domain", value = "@example.test")
    val rules = old.put(first).put(second)
    check(rules.shift(second, -1).rules == listOf(second, first))
    check(rules.shift(first, -1) == rules)
    check(rules.put(first.copy(enabled = false)).rules[0].id == first.id)
    val changed = rules.remapFolders(mapOf("Архив" to "Входящие/Работа"), deleted = false)
    check(changed.rules == listOf(first.copy(target = "Входящие/Работа"), second))
    val removed = changed.remapFolders(mapOf("Входящие/Работа" to "Корзина"), deleted = true)
    check(removed.rules == listOf(first.copy(target = "Корзина", enabled = false), second))
    val again = removed.remapFolders(mapOf("Корзина" to "Входящие"), deleted = false)
    check(!again.rules.first().enabled)
    val exact = rules.addSenders(listOf(address.uppercase(), address), "Архив")
    check(exact.rules.size == 3 && exact.rules.last().op == "equals")
    check(exact.missing(listOf(address), "Архив").isEmpty())
    val off = exact.put(exact.rules.last().copy(enabled = false))
    check(off.addSenders(listOf(address), "Архив") == exact)
    val spam = exact.addSenders(listOf(address.uppercase(), address), SPAM)
    check(spam.blocked == listOf(address) && spam.rules == exact.rules)
    check(spam.missing(listOf(address), SPAM).isEmpty())
    check(MailRules.decode(JSONObject(spam.payload().decodeToString())) == spam)
    check(!second.copy(value = "@").valid())
    check(!second.copy(target = SPAM).valid() && !second.copy(target = "Черновики").valid())
    check(!first.copy(name = "  ").valid() && !first.copy(value = "  ").valid())
    val a = Credentials(Account("11111111-1111-1111-1111-111111111111", "imap.test", 993, "a"), "pass")
    val b = Credentials(a.account.copy(id = "22222222-2222-2222-2222-222222222222", login = "b"), "test")
    val book = ProfileBook(listOf(a.withRules(spam), b), b.account.id)
    val reopened = ProfileBook.decode(JSONObject(book.encode().toString()))
    check(reopened.entries.first().rules == spam && reopened.active.rules == old)
    check(reopened.entries.first().samePassword && reopened.entries.first().password == "pass")
}
