package ru.kotletter.android

fun main() {
    val idle = emptySet<String>()
    val syncing = setOf("gmail", "beget")
    for (pending in listOf(true, false)) {
        check(canConfigureProfiles(setOf("yandex"), syncing, pending))
        check(canConfigureProfiles(setOf("yandex", "new"), syncing, pending))
        check(canConfigureProfiles(emptySet(), syncing, pending))
        check(!canConfigureProfiles(setOf("gmail"), syncing, pending))
        check(!canConfigureProfiles(setOf("new", "beget"), syncing, pending))
        check(!canConfigureProfiles(null, syncing, pending))
        check(canConfigureProfiles(null, idle, pending) == !pending)
    }
    val imported = SyncQueue().enqueue("yandex", manual = true)
    check(imported.next(setOf("gmail")) == "yandex")
    check(imported.next(syncing) == null)
    check(imported.copy(limit = 3).next(syncing) == "yandex")
    val silent = SyncQueue().enqueue("first", false).enqueue("second", false)
    check(silent.next(idle) == "first")
    check(!silent.waiting("first") && !silent.waiting("second") && !silent.waiting(null))

    // A tap wins over an older automatic check, without creating a duplicate.
    val tapped = silent.enqueue("second", true).enqueue("first", false)
        .enqueue("second", false).enqueue("second", true)
    check(!tapped.waiting("first") && tapped.waiting("second"))
    check(tapped.next(idle) == "second")
    check(tapped.next(setOf("first")) == "second")
    check(tapped.next(setOf("second")) == "first")
    check(tapped.next(setOf("third", "fourth")) == null)
    check(tapped.next(setOf("third"), listOf("fourth")) == "second")
    check(tapped.remove("second").next(setOf("first")) == null)

    // Repeated taps and background refreshes preserve the order of taps.
    val both = tapped.enqueue("first", true).enqueue("second", true)
    check(both.next(idle) == "second")
    check(both.remove("second") == SyncQueue().enqueue("first", true))
    check(both.remove("missing") == both)
    check(both.remove(null).next(idle) == null)
    check(both.remove("first").enqueue("first", false).next(idle) == "second")

    val scheduled = listOf("first", "second", "third")
    check(SyncQueue().next(setOf("first"), scheduled) == "second")
    check(SyncQueue().next(setOf("first", "second"), scheduled) == null)
    val manual = SyncQueue().enqueue("third", true)
    check(manual.next(setOf("first"), scheduled) == "third")
    check(manual.next(setOf("third"), scheduled) == "first")
    check(manual.started("third", false) == SyncQueue())

    val large = SyncQueue().enqueue("first", manual = true, large = true)
    check(large.started("first", large = true).next(idle) == null)
    val combined = large.enqueue("first", manual = false).enqueue("first", manual = true, large = true)
    check(combined.started("first", large = true).next(idle) == "first")
    check(combined.started("first", large = true).next(setOf("first"), scheduled) == "second")
    check(combined.started("first", large = false).next(idle) == null)

    val page = silent.enqueue("legacy", manual = true, pageOnly = true)
    check(page.next(setOf("a", "b")) == null)
    check(page.next(setOf("a")) == "legacy" && page.pageOnly("legacy"))
    check(!page.enqueue("legacy", manual = true).pageOnly("legacy"))
    check(page.started("legacy", large = false) == silent)

    check(silent.limit == 2)
    for (input in listOf("", "0", "-1", "3.2", "4a", "2147483648")) {
        check(SyncQueue.parseLimit(input) == null)
    }
    check(SyncQueue.parseLimit("1") == 1)
    check(SyncQueue.parseLimit("12") == 12)
    val active = setOf("first", "second")
    check(manual.copy(limit = 1).next(setOf("first")) == null)
    val three = manual.copy(limit = 3)
    check(three.next(active) == "third")
    check(three.next(active + "third", listOf("fourth")) == null)
    check(three.started("third", false).next(active, listOf("fourth")) == "fourth")
    val all = silent.copy(limit = SyncQueue.ALL).enqueue("fourth", manual = true)
    check(all.next(active + "third", scheduled) == "fourth")
    check(all.next(active + "fourth") == null)
    check(all.remove(null).next(active + "third", listOf("fourth")) == "fourth")
    check(all.copy(limit = 2).next(active + "third") == null)
    check(all.copy(limit = 2).next(setOf("second")) == "fourth")
    val many = (1..100).map { "box$it" }.toSet()
    check(all.next(many) == "fourth")
    check(all.remove(null).next(many, many) == null)
}
