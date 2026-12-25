package ru.kotletter.android

// Camera2 supplies TextureView with the sensor rotation already applied.
// Restore that rotated buffer's proportions in our square before compensating
// for the display. Applying sensorDegrees a second time turns phones sideways.
internal data class ScannerTransform(val scaleX: Float, val scaleY: Float, val degrees: Int)

internal fun scannerTransform(bufferRatio: Float, sensorDegrees: Int, displayTurns: Int): ScannerTransform {
    val upright = if (sensorDegrees % 180 == 0) bufferRatio else 1f / bufferRatio
    return ScannerTransform(maxOf(1f, upright), maxOf(1f, 1f / upright), -90 * displayTurns)
}
