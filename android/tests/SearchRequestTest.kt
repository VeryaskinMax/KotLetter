package ru.kotletter.android

import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import org.json.JSONObject

fun main() {
    requestParameters()
    localDateBounds()
    mergeAcrossPages()
    waitForMissingSource()
}

private fun SearchRequest.json(offset: Int = 0, limit: Int = 100) =
    JSONObject(encode(offset, limit).decodeToString())

private fun requestParameters() {
    val filters = SearchFilters(
        from = " отправитель@example.test ", to = " Получатель ", subject = " Счёт \"А\" ",
        since = LocalDate.parse("2026-01-01"), through = LocalDate.parse("2026-01-05"),
        unread = true, important = true, attachments = true,
    )
    check(filters.count == 8)
    val request = SearchRequest("  договор  № 7 ", filters, "Входящие/Работа", ZoneId.of("Asia/Kolkata"))
    val data = request.json(offset = 200, limit = 75)
    check(data.get("folder") == "Входящие/Работа" && data.get("query") == "договор  № 7")
    check(data.get("from") == "отправитель@example.test" && data.get("to") == "Получатель")
    check(data.get("subject") == "Счёт \"А\"")
    check(data.get("offset") == 200 && data.get("limit") == 75)
    check(data.getLong("since") == Instant.parse("2025-12-31T18:30:00Z").epochSecond)
    check(data.getLong("until") == Instant.parse("2026-01-05T18:30:00Z").epochSecond)
    val flags = listOf("unread", "important", "attachments")
    check(flags.all { data.get(it) == true })
    val singleFlags = listOf(SearchFilters(unread = true), SearchFilters(important = true),
        SearchFilters(attachments = true))
    for ((index, filter) in singleFlags.withIndex()) {
        val single = SearchRequest("", filter, "").json()
        check(filter.count == 1 && single.get("query") == "" && single.get("folder") == "")
        check(flags.filter { single.get(it) == true } == listOf(flags[index]))
    }
    val textOnly = SearchRequest("отчёт", SearchFilters(), "").json()
    val grouped = SearchRequest("отчёт", SearchFilters(), "Входящие", group = true)
    check(grouped.json().getBoolean("group"))
    check(!grouped.copy(folder = "").json().getBoolean("group"))
    check(!grouped.copy(filters = SearchFilters(unread = true)).json().getBoolean("group"))
    check(!textOnly.getBoolean("group"))
    check(!textOnly.has("since") && !textOnly.has("until") && flags.all { textOnly.get(it) == false })
    val blank = SearchFilters(from = " ", to = "\t", subject = "  ")
    check(blank.count == 0)
    check(runCatching { SearchRequest(" ", blank, "").json() }.exceptionOrNull() is IllegalArgumentException)
    val reversed = filters.copy(since = filters.through, through = filters.since)
    check(runCatching { request.copy(filters = reversed).json() }.exceptionOrNull() is IllegalArgumentException)
}

private fun localDateBounds() {
    val zone = ZoneId.of("Europe/Berlin")
    for ((date, hours) in listOf("2026-03-29" to 23, "2026-10-25" to 25)) {
        val day = LocalDate.parse(date)
        val request = SearchRequest("", SearchFilters(since = day, through = day), "", zone)
        val bounds = request.json()
        check(bounds.getLong("until") - bounds.getLong("since") == hours * 3600L)
        val start = request.copy(filters = SearchFilters(since = day)).json()
        val end = request.copy(filters = SearchFilters(through = day)).json()
        check(start.getLong("since") == bounds.getLong("since") && !start.has("until"))
        check(end.getLong("until") == bounds.getLong("until") && !end.has("since"))
    }
}

private data class Hit(val key: String, val date: Long)

private fun mergeAcrossPages() {
    val a = listOf(Hit("a1", 90), Hit("a2", 70), Hit("a3", 70), Hit("a4", 30))
    val b = listOf(Hit("b1", 80), Hit("b2", 70), Hit("b3", 40))
    val first = listOf(SearchSlice<Hit>().append(a.take(2), a.size),
        SearchSlice<Hit>().append(b.take(2), b.size), SearchSlice<Hit>().append(emptyList(), 0))
    val (page1, rest1) = mergePage(first, 2, Hit::date)
    check(page1.map { it.key } == listOf("a1", "b1"))
    check(rest1[0].rows == listOf(a[1]) && rest1[1].rows == listOf(b[1]))

    // A may have more letters with the same date. B must wait until A is refilled.
    val (page2, rest2) = mergePage(rest1, 2, Hit::date)
    check(page2 == listOf(a[1]) && rest2[0].more && rest2[0].fetched == 2)
    check(rest2[1] == rest1[1])
    val nextA = rest2[0].append(a.drop(rest2[0].fetched), a.size)
    val (page3, rest3) = mergePage(listOf(nextA, rest2[1], rest2[2]), 2, Hit::date)
    check(page3.map { it.key } == listOf("a3", "b2"))
    check(!rest3[0].more && rest3[0].rows == listOf(a[3]) && rest3[1].more)
    val nextB = rest3[1].append(b.drop(rest3[1].fetched), b.size)
    val (page4, rest4) = mergePage(listOf(rest3[0], nextB, rest3[2]), 2, Hit::date)
    check(page4.map { it.key } == listOf("b3", "a4"))
    check(rest4.all { !it.more && it.rows.isEmpty() })
    check(rest4.map { it.fetched } == listOf(4, 3, 0))
}

private fun waitForMissingSource() {
    val known = SearchSlice<Long>().append(listOf(10L), 1)
    val unknown = SearchSlice<Long>()
    val sources = listOf(known, unknown)
    val (blocked, pending) = mergePage(sources, 2) { it }
    check(blocked.isEmpty() && pending == sources)
    val ready = listOf(known, unknown.append(listOf(20L), 1))
    check(mergePage(ready, 2) { it }.first == listOf(20L, 10L))
    check(runCatching { unknown.append(emptyList(), 1) }.exceptionOrNull() is IllegalStateException)
}
