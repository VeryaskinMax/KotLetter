package ru.kotletter.android

// Character offsets are UTF-16, as in TextFieldState. Keep the original
// separators, spacing and display names when completing a middle address.
internal data class RecipientInput(
    val query: String, val start: Int, val end: Int, val closeAngle: Boolean, val excluded: Set<String>,
) {
    fun replacement(address: String): String = if (closeAngle) "$address>" else address
}

private data class RecipientPart(val start: Int, val end: Int, val angle: Int)

private fun String.recipientParts(): List<RecipientPart> = buildList {
    var start = 0
    var angle = -1
    var inside = false
    var quoted = false
    var escaped = false
    for (i in this@recipientParts.indices) {
        val c = this@recipientParts[i]
        when {
            escaped -> escaped = false
            quoted && c == '\\' -> escaped = true
            c == '"' -> quoted = !quoted
            quoted -> Unit
            c == '<' -> { inside = true; angle = i }
            c == '>' -> inside = false
            !inside && (c == ',' || c == ';') -> {
                add(RecipientPart(start, i, angle))
                start = i + 1
                angle = -1
            }
        }
    }
    add(RecipientPart(start, this@recipientParts.length, angle))
}

private fun String.addressOf(part: RecipientPart): String =
    if (part.angle < 0) substring(part.start, part.end).trim()
    else substring(part.angle + 1, part.end).trim().removeSuffix(">").trim()

internal fun recipientAt(text: String, cursor: Int, other: String): RecipientInput? {
    val parts = text.recipientParts()
    val part = parts.firstOrNull { cursor in it.start..it.end } ?: return null
    if (part.angle >= cursor) return null
    var start = if (part.angle < 0) part.start else part.angle + 1
    var end = part.end
    while (start < end && text[start].isWhitespace()) start++
    while (start < end && text[end - 1].isWhitespace()) end--
    val query = text.addressOf(part)
    if (query.isEmpty() || query.any { it.isWhitespace() || it in "<>,;\"" }) return null
    val excluded = buildSet {
        for (p in parts) if (p != part) add(text.addressOf(p))
        for (p in other.recipientParts()) add(other.addressOf(p))
        remove("")
    }
    return RecipientInput(query, start, end, part.angle >= 0, excluded)
}
