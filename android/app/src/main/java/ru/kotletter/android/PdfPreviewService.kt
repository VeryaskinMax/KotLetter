package ru.kotletter.android

import android.app.Service
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.pdf.PdfRenderer
import android.os.Binder
import android.os.Build
import android.os.IBinder
import android.os.Parcel
import android.os.ParcelFileDescriptor
import android.os.Process
import androidx.core.graphics.createBitmap
import java.io.OutputStream
import java.nio.ByteBuffer

// No application data, network, URIs, file names or mailbox identifiers. Binder
// dispatches one-way requests for this instance serially on a background thread.
class PdfPreviewService : Service() {
    override fun onBind(intent: Intent): IBinder? {
        if (Build.VERSION.SDK_INT >= 28 && !Process.isIsolated()) return null
        return object : Binder() {
            override fun onTransact(code: Int, data: Parcel, reply: Parcel?, flags: Int): Boolean {
                if (code != RENDER) return super.onTransact(code, data, reply, flags)
                data.enforceInterface(INTERFACE)
                val index = data.readInt()
                try {
                    ParcelFileDescriptor.CREATOR.createFromParcel(data).use { source ->
                        val pipe = ParcelFileDescriptor.CREATOR.createFromParcel(data)
                        ParcelFileDescriptor.AutoCloseOutputStream(pipe).use { output ->
                            PdfRenderer(source).use { renderer ->
                                renderer.openPage(index).use { page ->
                                    render(page, renderer.pageCount, output)
                                }
                            }
                        }
                    }
                } catch (_: Exception) {
                    // A closed or incomplete pipe reports failure. Never forward
                    // exceptions from the PDF parser or log document contents.
                }
                return true
            }
        }
    }

    private fun render(page: PdfRenderer.Page, count: Int, output: OutputStream) {
        val layout = PdfPageLayout.fit(count, page.width, page.height)
        val bitmap = createBitmap(layout.width, layout.height, Bitmap.Config.ARGB_8888)
        try {
            bitmap.eraseColor(Color.WHITE)
            page.render(bitmap, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
            output.write(layout.header())
            val pixels = IntArray(layout.bufferSize / Int.SIZE_BYTES)
            val buffer = ByteArray(layout.bufferSize)
            val colors = ByteBuffer.wrap(buffer).asIntBuffer()
            for (y in 0 until layout.height step layout.rowBatch) {
                val rows = minOf(layout.rowBatch, layout.height - y)
                val n = rows * layout.width
                bitmap.getPixels(pixels, 0, layout.width, 0, y, layout.width, rows)
                colors.rewind()
                colors.put(pixels, 0, n)
                output.write(buffer, 0, n * Int.SIZE_BYTES)
            }
        } finally {
            bitmap.recycle()
        }
    }

    internal companion object {
        const val INTERFACE = "ru.kotletter.android.PdfPreviewService"
        const val RENDER = IBinder.FIRST_CALL_TRANSACTION
    }
}
