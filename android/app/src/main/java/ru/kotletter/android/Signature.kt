package ru.kotletter.android

// One fixed, printable code per UTF-16 unit (the index used by TextFieldState).
// Empty means plain text. No markup, CSS, fonts or URLs come from the record.
private const val PLAIN = '\u0100'
internal const val SIGNATURE_BOLD = 1
internal const val SIGNATURE_ITALIC = 2
internal const val SIGNATURE_UNDERLINE = 4
internal const val SIGNATURE_STRIKE = 8
internal const val SIGNATURE_SIZE = 0x30
internal const val SIGNATURE_COLOR = 0xC0
internal val signatureSizes = listOf(0, 12, 18, 22)
internal val signatureColors = listOf("", "#315FE8", "#16845D", "#CE3541")

// Only the empty line immediately above the original trailing signature
// can absorb extra height. Never move a quote or rewrite an edited draft.
internal fun String.signatureGap(signature: String): Int? =
    if (signature.isNotBlank() && endsWith("\n\n$signature")) length - signature.length - 1 else null

internal fun signaturePaddingLines(viewport: Int, naturalHeight: Int, lineHeight: Int): Int =
    if (naturalHeight <= 0 || lineHeight <= 0 || viewport <= naturalHeight) 0
    else (viewport - naturalHeight) / lineHeight

internal data class SignatureText(val text: String, val styles: String = "") {
    val codes: String = styles.takeIf { raw ->
        raw.length == text.length && raw.all { it in PLAIN..'\u01ff' } &&
            text.indices.none { it > 0 && text[it].isLowSurrogate() && raw[it] != raw[it - 1] }
    } ?: PLAIN.toString().repeat(text.length)
    val encoded: String get() = codes.takeUnless { it.all { code -> code == PLAIN } }.orEmpty()

    fun each(start: Int = 0, end: Int = text.length, visit: (Int, Int, Int) -> Unit) {
        var i = start
        while (i < end) {
            var next = i + 1
            while (next < end && codes[next] == codes[i]) next++
            visit(i, next, codes[i] - PLAIN)
            i = next
        }
    }

    fun format(from: Int, to: Int, mask: Int, value: Int? = null): SignatureText {
        var start = if (from == to) 0 else from
        var end = if (from == to) text.length else to
        if (start > 0 && text.getOrNull(start)?.isLowSurrogate() == true) start--
        if (text.getOrNull(end)?.isLowSurrogate() == true) end++
        val newBits = value ?: if ((start until end).all { ((codes[it] - PLAIN) and mask) == mask }) 0 else mask
        val result = codes.toCharArray()
        for (i in start until end) {
            result[i] = PLAIN + (((result[i] - PLAIN) and mask.inv()) or (newBits and mask))
        }
        return SignatureText(text, result.concatToString())
    }

    // Typed or pasted text inherits the style at the insertion point. Only
    // the replaced interval changes, so formatting after it stays aligned.
    fun edit(newText: String, typing: Pair<Int, Int>? = null): SignatureText {
        if (newText == text) return this
        val insertion = typing?.first
        val added = newText.length - text.length
        val exact = insertion != null && added > 0 && insertion in 0..text.length &&
            text.regionMatches(0, newText, 0, insertion) &&
            text.regionMatches(insertion, newText, insertion + added, text.length - insertion)
        val start = if (exact) requireNotNull(insertion) else text.commonPrefixWith(newText).length
        val suffix = text.substring(start).commonSuffixWith(newText.substring(start)).length
        val inherit = if (exact) PLAIN + requireNotNull(typing).second
            else codes.getOrNull(start - 1) ?: codes.firstOrNull() ?: PLAIN
        val updated = codes.take(start) + inherit.toString().repeat(newText.length - start - suffix) + codes.takeLast(suffix)
        return SignatureText(newText, updated)
    }

    fun list(from: Int, to: Int, numbered: Boolean, limit: Int = 4096): SignatureText {
        val start = text.lastIndexOf('\n', from - 1) + 1
        val end = text.indexOf('\n', (to - 1).coerceAtLeast(from)).takeIf { it >= 0 } ?: text.length
        val lines = text.substring(start, end).split('\n')
        val marker = Regex("^(?:• |[0-9]{1,4}\\. )")
        val remove = lines.all { line -> marker.containsMatchIn(line) && (line.first().isDigit() == numbered) }
        val content = StringBuilder(text.take(start))
        val format = StringBuilder(codes.take(start))
        var index = start
        for ((n, line) in lines.withIndex()) {
            if (n > 0) {
                content.append('\n')
                format.append(codes[index - 1])
            }
            val skipped = marker.find(line)?.value?.length ?: 0
            val prefix = if (remove) "" else if (numbered) "${n + 1}. " else "• "
            content.append(prefix).append(line.drop(skipped))
            format.append(PLAIN.toString().repeat(prefix.length)).append(codes, index + skipped, index + line.length)
            index += line.length + 1
        }
        content.append(text.substring(end))
        format.append(codes.substring(end))
        return if (content.length > limit) this else SignatureText(content.toString(), format.toString())
    }
}

internal fun Outgoing.signatureHtml(): String {
    if (signatureStyles.isEmpty() || signature.length > 4096 || signature.isBlank()) return ""
    val source = SignatureText(signature, signatureStyles)
    val from = signature.indexOfFirst { !it.isWhitespace() }
    val to = signature.indexOfLast { !it.isWhitespace() } + 1
    if ((from until to).all { source.codes[it] == PLAIN }) return ""
    return source.htmlFragment(from, to)
}

private fun SignatureText.htmlFragment(from: Int, to: Int): String {
    val signature = text
    return buildString {
        each(from, to) { start, end, bits ->
            val size = signatureSizes[(bits and SIGNATURE_SIZE) shr 4]
            val color = signatureColors[(bits and SIGNATURE_COLOR) shr 6]
            val span = size != 0 || color.isNotEmpty()
            if (span) {
                append("<span style=\"")
                if (size != 0) append("font-size:").append(size).append("px;")
                if (color.isNotEmpty()) append("color:").append(color).append(';')
                append("\">")
            }
            if (bits and SIGNATURE_BOLD != 0) append("<strong>")
            if (bits and SIGNATURE_ITALIC != 0) append("<em>")
            if (bits and SIGNATURE_UNDERLINE != 0) append("<u>")
            if (bits and SIGNATURE_STRIKE != 0) append("<s>")
            for (i in start until end) {
                when (val c = signature[i]) {
                    '&' -> append("&amp;")
                    '<' -> append("&lt;")
                    '>' -> append("&gt;")
                    '"' -> append("&quot;")
                    '\'' -> append("&#39;")
                    '\n' -> append("<br>")
                    '\r' -> if (signature.getOrNull(i + 1) != '\n') append("<br>")
                    else -> append(c)
                }
            }
            if (bits and SIGNATURE_STRIKE != 0) append("</s>")
            if (bits and SIGNATURE_UNDERLINE != 0) append("</u>")
            if (bits and SIGNATURE_ITALIC != 0) append("</em>")
            if (bits and SIGNATURE_BOLD != 0) append("</strong>")
            if (span) append("</span>")
        }
    }
}

// Reopen only our exact, escaped markup. An external HTML draft remains
// untouched unless the user explicitly converts it to editable text.
internal fun SignatureText.messageHtml(): String =
    if (encoded.isEmpty()) "" else "<div>" + htmlFragment(0, text.length) + "</div>"

internal fun messageText(body: String, html: String): SignatureText? {
    if (html.isEmpty()) return SignatureText(body)
    if (!html.startsWith("<div>") || !html.endsWith("</div>")) return null
    var bits = 0
    var i = 5
    val styles = StringBuilder(body.length)
    while (i < html.length - 6) {
        val ch = html[i++]
        if (ch == '<') {
            val end = html.indexOf('>', i)
            if (end !in i..(i + 60)) return null
            val tag = html.substring(i, end)
            i = end + 1
            when (tag) {
                "br" -> Unit
                "strong", "em", "u", "s", "/strong", "/em", "/u", "/s" -> {
                    bits = bits xor when (tag.removePrefix("/")) {
                        "strong" -> SIGNATURE_BOLD
                        "em" -> SIGNATURE_ITALIC
                        "u" -> SIGNATURE_UNDERLINE
                        else -> SIGNATURE_STRIKE
                    }
                    continue
                }
                "/span" -> { bits = bits and 15; continue }
                else -> {
                    if (!tag.startsWith("span style=")) return null
                    for (n in 1..3) {
                        if ("font-size:${signatureSizes[n]}px;" in tag) bits = bits or (n shl 4)
                        if ("color:${signatureColors[n]};" in tag) bits = bits or (n shl 6)
                    }
                    continue
                }
            }
        } else if (ch == '&') {
            val end = html.indexOf(';', i)
            if (end !in i..(i + 4)) return null
            i = end + 1
        }
        if (styles.length >= body.length) return null
        styles.append('\u0100' + bits)
    }
    if (styles.length != body.length) return null
    return SignatureText(body, styles.toString()).takeIf { it.messageHtml() == html }
}
