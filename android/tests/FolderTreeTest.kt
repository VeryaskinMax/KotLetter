package ru.kotletter.android

fun main() {
    val initial = FolderExpansion(setOf("first"))
    val both = initial.toggleProfile("second").toggleFolder("first", "Входящие")
    check(both.expanded == setOf("first", "second"))
    check(both.collapsed["first"] == setOf("Входящие"))
    check(both.collapsed["second"].isNullOrEmpty())
    check(both.toggleProfile("first").expanded == setOf("second"))
    check(both.toggleProfile("first").toggleProfile("first") == both)
    val other = both.toggleFolder("second", "Входящие").toggleFolder("first", "Входящие")
    check(other.collapsed["first"].isNullOrEmpty())
    check(other.collapsed["second"] == setOf("Входящие"))
    check(folderTree(emptyList(), emptySet()).isEmpty())

    // Folder aliases, including Cyrillic names and dots, are literal path segments.
    val paths = listOf(
        "Спам", "Входящие/Моё", "Проект/Новости/Почта.ру", "Входящие", "Черновики",
        "Входящие/Магазины/Ozon", "Корзина", "Входящие/Магазины", "Проект/Моё", "Отправленные",
    )
    val tree = folderTree(paths, emptySet())
    check(tree.map { it.path } == listOf(
        "Входящие", "Входящие/Моё", "Входящие/Магазины", "Входящие/Магазины/Ozon",
        "Проект", "Проект/Новости", "Проект/Новости/Почта.ру", "Проект/Моё",
        "Отправленные", "Черновики", "Спам", "Корзина",
    ))
    check(tree.map { it.depth } == listOf(0, 1, 1, 2, 0, 1, 2, 1, 0, 0, 0, 0))
    check(tree.filter { it.hasChildren }.map { it.path } ==
        listOf("Входящие", "Входящие/Магазины", "Проект", "Проект/Новости"))
    check(tree[6].name == "Почта.ру")
    check(tree[1].name == tree[7].name && tree[1].path != tree[7].path)
    check(FolderKind.of("Проект/Спам") == FolderKind.Personal)

    val closed = folderTree(paths, setOf("Проект", "Входящие/Магазины"))
    check(closed.map { it.path } == listOf(
        "Входящие", "Входящие/Моё", "Входящие/Магазины", "Проект",
        "Отправленные", "Черновики", "Спам", "Корзина",
    ))
    check(closed.first { it.path == "Проект" }.hasChildren)
    check(folderTree(paths, setOf("Входящие")).none { it.path.startsWith("Входящие/") })
    check(folderTree(paths, setOf("Нет такой папки")) == tree)

    val one = LocalFolder(0, 0, 0, 1)
    val data = mapOf(
        "Входящие" to one, "A" to one, "A/B/C" to one, "AA" to one, "AA/A" to one,
        "Домен" to one.copy(sources = 2), "Локальная" to one.copy(sources = 0),
        "Спам" to one, "Отправленные" to one, "Корзина" to one, "Черновики" to one,
    )
    check(data.branchPaths("A") == listOf("A", "A/B/C"))
    check(data.deletionTargets("A", mirror = true) == listOf("Входящие", "AA", "AA/A", "Корзина"))
    check(data.deletionTargets("A", mirror = false) == listOf("Входящие", "AA", "AA/A", "Домен", "Локальная", "Корзина"))
    check(data.parentTargets("A", mirror = true) == listOf("Входящие", "AA/A"))
    check(data.parentTargets("A", mirror = false) == listOf("Входящие", "AA/A", "Домен", "Локальная"))
    check("" in data.parentTargets("A/B/C", mirror = true))
    check(data.canMoveTo("A", "Локальная") && !data.canMoveTo("A", "Домен"))
    check(data.filterKeys { data.canTrashContents(it) }.keys == data.keys - setOf("Корзина", "Черновики"))
    check(!data.canTrashContents("A/B")) // synthetic parent
    check((data + ("A/Корзина" to one)).canTrashContents("A/Корзина"))
    check("Мои проекты".validFolderSegment() && "B".inFolder("A") == "A/B")
    check(listOf("", " ", ".", "..", "A/B", "X\nY").none { it.validFolderSegment() })
}
