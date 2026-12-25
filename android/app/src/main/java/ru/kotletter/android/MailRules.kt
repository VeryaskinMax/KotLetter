package ru.kotletter.android

import java.util.UUID
import org.json.JSONArray
import org.json.JSONObject

internal const val SPAM = "Спам"

internal data class MailRule(
    val id: String = UUID.randomUUID().toString(),
    val name: String = "",
    val field: String = "sender",
    val op: String = "contains",
    val value: String = "",
    val target: String = "Входящие",
    val enabled: Boolean = true,
) {
    fun valid() = name.isNotBlank() && value.isNotBlank() &&
        field in listOf("sender", "domain", "subject") && op in listOf("contains", "equals") &&
        (field != "domain" || value.trim().removePrefix("@").isNotBlank()) &&
        target.isNotBlank() && target != SPAM && target != "Черновики"

    fun exactSender(folder: String): String? =
        if (field == "sender" && op == "equals" && target == folder) value.trim().lowercase() else null
}

// Rule order is significant. Only mailcore interprets the conditions.
internal data class MailRules(
    val rules: List<MailRule> = emptyList(),
    val blocked: List<String> = emptyList(),
) {
    val active get() = rules.any { it.enabled } || blocked.isNotEmpty()

    fun put(rule: MailRule): MailRules {
        require(rule.valid())
        val i = rules.indexOfFirst { it.id == rule.id }
        return copy(rules = if (i < 0) rules + rule else rules.toMutableList().apply { set(i, rule) })
    }

    fun remapFolders(changes: Map<String, String>, deleted: Boolean) = copy(
        rules = rules.map { rule ->
            changes[rule.target]?.let { target ->
                rule.copy(target = target, enabled = !deleted && rule.enabled)
            } ?: rule
        }
    )

    fun shift(rule: MailRule, offset: Int): MailRules {
        val i = rules.indexOf(rule)
        if (i < 0 || i + offset !in rules.indices) return this
        return copy(rules = rules.toMutableList().apply { add(i + offset, removeAt(i)) })
    }

    fun missing(addresses: List<String>, target: String): List<String> {
        val known = rules.filter { it.enabled }.mapNotNull { it.exactSender(target) }.toMutableSet()
        if (target == SPAM) known.addAll(blocked)
        return addresses.map { it.trim().lowercase() }.filter { senderAddress(it) && known.add(it) }
    }

    fun addSenders(addresses: List<String>, target: String): MailRules {
        val added = missing(addresses, target)
        if (target == SPAM) return copy(blocked = (blocked + added).sorted())
        val disabled = rules.filterNot { it.enabled }.associateBy { it.exactSender(target) }
        val next = rules.toMutableList()
        for (address in added) {
            val old = disabled[address]
            if (old == null) next.add(MailRule(name = address, op = "equals", value = address, target = target))
            else next[next.indexOf(old)] = old.copy(enabled = true)
        }
        return copy(rules = next)
    }

    fun encode(): JSONObject {
        val list = JSONArray()
        for (rule in rules) list.put(JSONObject().put("id", rule.id).put("name", rule.name)
            .put("field", rule.field).put("op", rule.op).put("value", rule.value)
            .put("target", rule.target).put("enabled", rule.enabled))
        return JSONObject().put("rules", list).put("blocked", JSONArray(blocked))
    }

    fun payload() = if (active) encode().toString().encodeToByteArray() else byteArrayOf()

    companion object {
        fun decode(data: JSONObject?): MailRules {
            if (data == null) return MailRules()
            val rows = data.getJSONArray("rules")
            val addresses = data.getJSONArray("blocked")
            return MailRules(List(rows.length()) { i ->
                val r = rows.getJSONObject(i)
                MailRule(r.getString("id"), r.getString("name"), r.getString("field"),
                    r.getString("op"), r.getString("value"), r.getString("target"), r.getBoolean("enabled"))
            }, List(addresses.length()) { addresses.getString(it) })
        }
    }
}
