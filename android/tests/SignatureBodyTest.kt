package ru.kotletter.android

fun main() {
    val html = "<strong>Team</strong>"
    val original = "\n\nTeam\n\n> <quote>"
    val template = checkNotNull(SignatureBody.create(original, "Team", html, null))
    val text = "<script>&\ntest" + original
    val rendered = template.render(text)
    check(rendered == "<div>&lt;script&gt;&amp;<br>test<br><br><strong>Team</strong><br><br>&gt; &lt;quote&gt;</div>")
    check(SignatureBody.create(text, "Team", html, rendered)?.render(text) == rendered)
    check(SignatureBody.create(text, "Team", html, "<b>other</b>") == null)
    check(template.render(text.replace("Team", "Me")) == "")
    check(SignatureBody.create(original, "Team", "", null) == null)
}
