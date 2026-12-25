package ru.kotletter.android

import java.time.LocalDate
import java.time.ZoneId
import org.json.JSONObject

internal enum class SearchScope { FOLDER, PROFILE, ALL }

internal data class SearchFilters(
    val from: String = "",
    val to: String = "",
    val subject: String = "",
    val since: LocalDate? = null,
    val through: LocalDate? = null,
    val unread: Boolean = false,
    val important: Boolean = false,
    val attachments: Boolean = false,
) {
    val count: Int get() = listOf(from.isNotBlank(), to.isNotBlank(), subject.isNotBlank(),
        since != null, through != null, unread, important, attachments).count { it }
}

internal data class SearchRequest(
    val query: String, val filters: SearchFilters, val folder: String,
    val zone: ZoneId = ZoneId.systemDefault(),
    val group: Boolean = false,
) {
    fun encode(offset: Int, limit: Int): ByteArray = with(filters) {
        require(query.isNotBlank() || count != 0)
        require(since == null || through == null || since <= through)
        val data = JSONObject().put("folder", folder).put("query", query.trim())
            .put("from", from.trim()).put("to", to.trim()).put("subject", subject.trim())
            .put("important", important).put("unread", unread).put("attachments", attachments)
            .put("group", group && folder.isNotBlank() && !unread)
            .put("offset", offset).put("limit", limit)
        // Use two local midnights. A calendar day can last 23 or 25 hours.
        since?.let { data.put("since", it.atStartOfDay(zone).toEpochSecond()) }
        through?.let { data.put("until", it.plusDays(1).atStartOfDay(zone).toEpochSecond()) }
        data.toString().encodeToByteArray()
    }
}

// Each source supplies a prefix in descending timestamp order. Before consuming
// the last row of any non-exhausted prefix, all earlier rows are known. Keep
// the unused suffix for the next page instead of rereading all profiles.
internal data class SearchSlice<T>(
    val rows: List<T> = emptyList(), val fetched: Int = 0, val total: Int = -1,
) {
    val more get() = total < 0 || fetched < total
    fun append(page: List<T>, count: Int): SearchSlice<T> {
        check(page.isNotEmpty() || fetched >= count)
        return SearchSlice(rows + page, fetched + page.size, count)
    }
}

internal fun <T> mergePage(
    sources: List<SearchSlice<T>>, limit: Int, date: (T) -> Long,
): Pair<List<T>, List<SearchSlice<T>>> {
    val result = mutableListOf<T>()
    val used = IntArray(sources.size)
    while (result.size < limit) {
        var best = -1
        for ((index, source) in sources.withIndex()) {
            val head = source.rows.getOrNull(used[index])
            if (head == null) {
                if (source.more) { best = -1; break }
                continue
            }
            // Keep registry order on ties, then the exact SQLite/draft order.
            if (best < 0 || date(head) > date(sources[best].rows[used[best]])) best = index
        }
        if (best < 0) break
        result += sources[best].rows[used[best]++]
    }
    return result to sources.mapIndexed { i, part -> part.copy(rows = part.rows.drop(used[i])) }
}
