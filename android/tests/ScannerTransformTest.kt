package ru.kotletter.android

import kotlin.math.abs

fun main() {
    for (sensor in listOf(90, 270)) {
        val portrait = scannerTransform(16f / 9f, sensor, 0)
        check(portrait.degrees == 0)
        check(portrait.scaleX == 1f && abs(portrait.scaleY - 16f / 9f) < 0.0001f)
        for (turn in 1..3) {
            check(scannerTransform(16f / 9f, sensor, turn) == portrait.copy(degrees = -90 * turn))
        }
    }
    for (sensor in listOf(0, 180)) {
        check(scannerTransform(4f / 3f, sensor, 0) == ScannerTransform(4f / 3f, 1f, 0))
    }
    check(scannerTransform(1f, 90, 1) == ScannerTransform(1f, 1f, -90))
}
