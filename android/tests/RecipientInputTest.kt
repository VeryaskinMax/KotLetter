package ru.kotletter.android

fun main() {
    fun input(value: String, other: String = ""): RecipientInput? {
        val cursor = value.indexOf('|')
        return recipientAt(value.replace("|", ""), cursor, other)
    }

    check(input("|") == null)
    check(input("  |  ") == null)
    check(input("a@example.test; |") == null)
    check(input("name| <a@example.test>") == null)
    check(input("two words|") == null)
    check(input("Name <|") == null)
    check(input("a@example.test, m|")?.query == "m")
    check(input("a@example.test; MAX@|")?.query == "MAX@")

    val prefix = "\"A, \\\"B\\\"; C\" <first@example.test>;  "
    val suffix = " , second@example.test"
    val peer = "Other <THIRD@example.test>, fourth@example.test"
    val original = prefix + "ma|x" + suffix
    val middle = checkNotNull(input(original, peer))
    check(middle.query == "max")
    check(middle.excluded == setOf("first@example.test", "second@example.test", "THIRD@example.test", "fourth@example.test"))
    val selected = "max@example.test"
    check(original.replace("|", "").replaceRange(middle.start, middle.end, middle.replacement(selected)) ==
        prefix + selected + suffix)

    for (value in listOf("Имя <m|", "Имя <m|>", "Имя <m>|")) {
        val part = checkNotNull(input(value))
        check(part.query == "m")
        check(value.replace("|", "").replaceRange(part.start, part.end, part.replacement(selected)) == "Имя <$selected>")
    }
    check(input("a|; b")?.excluded == setOf("b"))
    check(input("a;| b")?.excluded == setOf("a"))
    check(input("a,b|", "name <a>")?.excluded == setOf("a"))
}
