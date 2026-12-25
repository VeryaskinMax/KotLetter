package ru.kotletter.android

fun main() {
    check(ImagePolicy.fromSetting(null) == ImagePolicy.ASK)
    check(ImagePolicy.fromSetting("legacy") == ImagePolicy.ASK)
    for (policy in ImagePolicy.entries) {
        check(ImagePolicy.fromSetting(policy.name) == policy)
        check(!policy.allowLogos(false))
        check(policy.allowLogos(true) == (policy != ImagePolicy.NEVER))
    }
    check(!ImagePolicy.ASK.allowImages(false))
    check(ImagePolicy.ASK.allowImages(true))
    for (requested in listOf(false, true)) {
        check(!ImagePolicy.NEVER.allowImages(requested))
        check(ImagePolicy.ALWAYS.allowImages(requested))
    }
}
