package ru.kotletter.android

internal fun Outgoing.automaticSignature(): SignatureText {
    val trimmed = signature.trim()
    if (trimmed.isEmpty()) return SignatureText("")
    val start = signature.indexOf(trimmed)
    val style = SignatureText(signature, signatureStyles).codes.substring(start, start + trimmed.length)
    return SignatureText("\n\n" + trimmed, "\u0100\u0100" + style)
}

// Replace only text and styling still owned by the editor. A manually edited
// or removed signature belongs to the user, including after further switches.
internal fun SignatureText.withSender(previous: SignatureText?, next: SignatureText): SignatureText {
    if (previous == null || !text.endsWith(previous.text) || !codes.endsWith(previous.codes)) return this
    return SignatureText(text.dropLast(previous.text.length) + next.text,
        codes.dropLast(previous.codes.length) + next.codes)
}
