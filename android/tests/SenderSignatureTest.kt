package ru.kotletter.android

fun main() {
    val noSignature = Outgoing("smtp.example.test", 465, "one@example.test")
    val one = noSignature.copy(signature = "  Team ", signatureStyles = "\u0101".repeat(7)).automaticSignature()
    val two = noSignature.copy(signature = "Regards").automaticSignature()
    val empty = noSignature.automaticSignature()
    val input = SignatureText("Hi").format(0, 2, SIGNATURE_ITALIC)
    val first = input.withSender(empty, one)
    check(first.text == "Hi\n\nTeam")
    check(first.messageHtml() == "<div><em>Hi</em><br><br><strong>Team</strong></div>")
    val second = first.withSender(one, two)
    check(second.text == "Hi\n\nRegards")
    check(second.withSender(two, empty).messageHtml() == input.messageHtml())
    check(input.withSender(one, two) == input)
    check(first.withSender(null, two) == first)
    val manual = first.edit("Hi\n\nMy name")
    check(manual.withSender(one, two) == manual)
    val styled = first.format(4, 8, SIGNATURE_ITALIC)
    check(styled.withSender(one, two) == styled)
}
