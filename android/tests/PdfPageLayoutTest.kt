package ru.kotletter.android

import java.nio.ByteBuffer

fun main() {
    fun reject(block: () -> Unit) {
        try {
            block()
            error("Invalid dimensions accepted")
        } catch (_: IllegalArgumentException) { }
    }
    for ((width, height) in listOf(595 to 842, 1600 to 1600, Int.MAX_VALUE to 1, 1 to Int.MAX_VALUE)) {
        val scaled = PdfPageLayout.fit(2, width, height)
        val frame = PdfPageLayout.read(scaled.header(), 1)
        check(frame.count == 2 && scaled.width == frame.width && scaled.height == frame.height)
        check(maxOf(frame.width, frame.height) == 1600)
        check(minOf(frame.width, frame.height) >= 1)
        check(frame.bufferSize <= 1600 * 32 * 4)
        reject { PdfPageLayout.read(frame.header(), 2) }
        reject { PdfPageLayout.read(frame.header(), -1) }
    }
    reject { PdfPageLayout.read(ByteArray(0), 0) }
    reject { PdfPageLayout.fit(1, 0, 4) }
    reject { PdfPageLayout.fit(1, 4, -1) }
    for ((count, width, height) in listOf(
        Triple(0, 10, 10), Triple(-1, 10, 10), Triple(1, 0, 1), Triple(1, 1601, 1),
        Triple(1, Int.MAX_VALUE, Int.MAX_VALUE), Triple(1, 1, -1),
    )) reject {
        PdfPageLayout.read(ByteBuffer.allocate(12).putInt(count).putInt(width).putInt(height).array(), 0)
    }
    println("PASS PDF dimensions, bounded frames, page range and malformed headers")
}
