package ru.kotletter.android

import java.nio.ByteBuffer

// Only fixed-size integers and rows of ARGB pixels cross back from the sandbox.
// Check all dimensions in the caller before allocating a bitmap or a row buffer.
internal class PdfPageLayout(val count: Int, val width: Int, val height: Int) {
    init {
        require(count > 0 && width in 1..EDGE && height in 1..EDGE)
    }

    val rowBatch = minOf(32, height)
    val bufferSize = width * rowBatch * Int.SIZE_BYTES

    fun header(): ByteArray = ByteBuffer.allocate(HEADER)
        .putInt(count).putInt(width).putInt(height).array()

    companion object {
        private const val EDGE = 1600
        const val HEADER = 3 * Int.SIZE_BYTES

        fun fit(count: Int, width: Int, height: Int): PdfPageLayout {
            require(width > 0 && height > 0)
            val edge = maxOf(width, height)
            fun scale(side: Int) = (EDGE.toLong() * side / edge).toInt().coerceAtLeast(1)
            return PdfPageLayout(count, scale(width), scale(height))
        }

        fun read(header: ByteArray, page: Int): PdfPageLayout {
            require(header.size == HEADER)
            val input = ByteBuffer.wrap(header)
            val count = input.int
            require(page in 0 until count)
            return PdfPageLayout(count, input.int, input.int)
        }
    }
}
