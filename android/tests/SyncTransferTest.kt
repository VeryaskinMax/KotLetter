package ru.kotletter.android

fun main() {
    fun download(id: String, loaded: Int, total: Int) = Transfer(
        id, initial = true, profileTitle = "$id@example.test",
        progress = SyncProgress(true, false, loaded, loaded, total, 1_000, 1_000,
            "", "", "", false, false, null, false, null),
    )
    val yandex = download("yandex", 14_386, 30_467)
    val gmail = download("gmail", 5_330, 5_330)
    val completed = gmail.copy(running = false, progress = gmail.progress!!.copy(running = false, success = true))
    val before = InitialDownloads(listOf(yandex, gmail))
    check(before.titles.size == 2 && before.percent == 55 && before.loaded == 19_716L && before.total == 35_797L)
    val after = InitialDownloads(listOf(yandex, completed))
    check(after.active.single() == yandex && after.titles == mapOf(yandex.id to yandex.profileTitle))
    check(after.percent == 47 && after.loaded == 14_386L && after.total == 30_467L)
    check(after.titles != before.titles)
    val empty = InitialDownloads(listOf(yandex.copy(running = false), completed, Transfer("routine")))
    check(empty.active.isEmpty() && empty.titles.isEmpty() && empty.percent == null)
    val next = InitialDownloads(listOf(yandex, completed, Transfer("new", initial = true)))
    check(next.titles.keys == setOf("yandex", "new") && !next.known && next.percent == null)
    val failed = download("failed", 300, 800).copy(running = false, error = 1)
    val extra = download("extra", 1_000, 2_000)
    val concurrent = InitialDownloads(listOf(extra, completed, failed, yandex))
    check(concurrent.active == listOf(extra, yandex) && concurrent.percent == 47)
    check(concurrent.total == 32_467L && concurrent.loaded == 15_386L)
}
