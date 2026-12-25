package ru.kotletter.android

import org.json.JSONArray
import org.json.JSONObject

internal const val DRAFTS = "Черновики"
internal const val MAX_FILES_BYTES = 20L * 1024 * 1024

internal data class DraftFile(val token: String, val name: String, val size: Long) {
    constructor(o: JSONObject) : this(o.getString("Token"), o.getString("Name"), o.getLong("Size"))
    fun encode() = JSONObject().put("Token", token).put("Name", name).put("Size", size)
}

internal data class Draft(
    val key: String, val from: String, val to: String, val cc: String,
    val subject: String, val body: String, val html: String, val parent: String,
    val refs: List<String>, val files: List<DraftFile>,
) {
    fun encode(revision: String): ByteArray = JSONObject()
        .put("Key", key).put("Revision", revision).put("From", from).put("To", to)
        .put("CC", cc).put("Subject", subject).put("Body", body).put("HTML", html)
        .put("Parent", parent).put("Refs", JSONArray(refs)).put("Files", JSONArray(files.map { it.encode() }))
        .toString().encodeToByteArray()

    companion object {
        fun decode(raw: ByteArray): Pair<Draft, String> {
            val o = JSONObject(raw.decodeToString())
            val refs = o.optJSONArray("Refs") ?: JSONArray()
            val files = o.optJSONArray("Files") ?: JSONArray()
            return Draft(o.getString("Key"), o.getString("From"), o.optString("To"), o.optString("CC"),
                o.optString("Subject"), o.optString("Body"), o.optString("HTML"), o.optString("Parent"),
                List(refs.length()) { refs.getString(it) },
                List(files.length()) { DraftFile(files.getJSONObject(it)) }) to o.optString("Revision")
        }
    }
}

internal class DraftRow(o: JSONObject) {
    val attachmentCount = o.optInt("AttachmentCount")
    val revision = o.getString("Revision")
    val key = o.getString("Key")
    val subject = o.optString("Subject")
    val to = o.optString("To")
    val body = o.optString("Body")
    val date = o.getLong("Date")
    val pending = o.optBoolean("Pending")
    val local = o.optBoolean("Local")
    val synced = o.optBoolean("Synced")
}

internal class PendingSubmission(o: JSONObject) {
    val token = o.getString("Token")
    val key = o.optString("Key")
    val subject = o.optString("Subject")
    val to = o.optString("To")
}

internal fun <T> ByteArray.decodeRows(decode: (JSONObject) -> T): List<T> {
    val rows = JSONArray(decodeToString())
    return List(rows.length()) { decode(rows.getJSONObject(it)) }
}
