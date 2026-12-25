package ru.kotletter.android

// Only the app-generated signature may supply markup. User text and quoted
// mail are escaped as plain text, including after reopening a saved draft.
internal class SignatureBody private constructor(
    private val ending: String, private val formatted: String,
) {
    fun render(text: String): String {
        if (!text.endsWith(ending)) return ""
        return "<div>" + escape(text.dropLast(ending.length)) + "<br><br>" + formatted + "</div>"
    }

    companion object {
        private fun escape(value: String) = value.replace("&", "&amp;").replace("<", "&lt;")
            .replace(">", "&gt;").replace("\r\n", "\n").replace("\n", "<br>")

        fun create(body: String, signature: String, html: String, savedHtml: String?): SignatureBody? {
            if (signature.isBlank() || html.isBlank()) return null
            val anchor = "\n\n" + signature
            val offset = body.indexOf(anchor)
            if (offset < 0) return null
            val ending = body.substring(offset)
            val format = SignatureBody(ending, html + escape(ending.substring(anchor.length)))
            if (savedHtml != null && savedHtml != format.render(body)) return null
            return format
        }
    }
}
