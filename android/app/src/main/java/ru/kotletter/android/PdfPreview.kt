package ru.kotletter.android

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.graphics.Bitmap
import android.os.Build
import android.os.IBinder
import android.os.Parcel
import android.os.ParcelFileDescriptor
import android.system.Os
import android.system.OsConstants
import android.system.StructPollfd
import androidx.core.graphics.createBitmap
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.withTimeoutOrNull
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.nio.ByteBuffer
import java.util.concurrent.atomic.AtomicLong

private val pdfInstance = AtomicLong()

// The renderer requires a seekable file. Unlink this private scratch file before
// copying anything into it. The isolated process receives only its read-only FD.
internal suspend fun withPdfPreview(
    app: Context, open: () -> InputStream, show: suspend (PdfPreview) -> Unit,
) {
    val file = File.createTempFile("preview-", ".pdf", app.cacheDir)
    try {
        ParcelFileDescriptor.open(file, ParcelFileDescriptor.MODE_READ_ONLY).use { source ->
            file.outputStream().use { output ->
                check(file.delete())
                open().use { input ->
                    val bytes = ByteArray(128 * 1024)
                    var size = 0L
                    while (true) {
                        currentCoroutineContext().ensureActive()
                        val n = input.read(bytes)
                        if (n < 0) break
                        size += n
                        check(n > 0 && size <= 128L * 1024 * 1024)
                        output.write(bytes, 0, n)
                    }
                }
            }
            bindPreview(app, source, show)
        }
    } finally {
        file.delete()
    }
}

private suspend fun bindPreview(
    app: Context, source: ParcelFileDescriptor, show: suspend (PdfPreview) -> Unit,
) {
    val connected = CompletableDeferred<IBinder>()
    val connection = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName, service: IBinder) {
            connected.complete(service)
        }
        override fun onServiceDisconnected(name: ComponentName) {
            connected.completeExceptionally(IOException())
        }
        override fun onBindingDied(name: ComponentName) = onServiceDisconnected(name)
        override fun onNullBinding(name: ComponentName) = onServiceDisconnected(name)
    }
    val intent = Intent(app, PdfPreviewService::class.java)
    val bound = if (Build.VERSION.SDK_INT >= 29) {
        app.bindIsolatedService(intent, Context.BIND_AUTO_CREATE, "pdf" + pdfInstance.incrementAndGet(),
            app.mainExecutor, connection)
    } else app.bindService(intent, connection, Context.BIND_AUTO_CREATE)
    try {
        check(bound)
        val remote = withTimeoutOrNull(10_000) { connected.await() } ?: throw IOException()
        show(PdfPreview(remote, source))
    } finally {
        app.unbindService(connection)
    }
}

internal class PdfPreview(private val remote: IBinder, private val source: ParcelFileDescriptor) {
    class Page(val count: Int, val bitmap: Bitmap)

    suspend fun page(index: Int): Page = withTimeoutOrNull(20_000) {
        val (reader, writer) = ParcelFileDescriptor.createPipe()
        reader.use {
            writer.use {
                val data = Parcel.obtain()
                try {
                    data.writeInterfaceToken(PdfPreviewService.INTERFACE)
                    data.writeInt(index)
                    source.writeToParcel(data, 0)
                    writer.writeToParcel(data, 0)
                    check(remote.transact(PdfPreviewService.RENDER, data, null, IBinder.FLAG_ONEWAY))
                } finally {
                    data.recycle()
                }
            }
            readPage(reader, index)
        }
    } ?: throw IOException()

    private suspend fun readPage(reader: ParcelFileDescriptor, index: Int): Page {
        // Poll in short intervals so closing the dialog, rotation or a stalled
        // renderer never keeps the source file and service bound indefinitely.
        val poll = arrayOf(StructPollfd().apply {
            fd = reader.fileDescriptor
            events = OsConstants.POLLIN.toShort()
        })
        suspend fun fill(buffer: ByteArray, size: Int) {
            var offset = 0
            while (offset < size) {
                currentCoroutineContext().ensureActive()
                if (Os.poll(poll, 200) == 0) continue
                val n = Os.read(reader.fileDescriptor, buffer, offset, size - offset)
                if (n <= 0) throw IOException()
                offset += n
            }
        }
        val header = ByteArray(PdfPageLayout.HEADER)
        fill(header, header.size)
        val layout = PdfPageLayout.read(header, index)
        val bitmap = createBitmap(layout.width, layout.height, Bitmap.Config.ARGB_8888)
        try {
            val buffer = ByteArray(layout.bufferSize)
            val pixels = IntArray(buffer.size / Int.SIZE_BYTES)
            val colors = ByteBuffer.wrap(buffer).asIntBuffer()
            for (y in 0 until layout.height step layout.rowBatch) {
                val rows = minOf(layout.rowBatch, layout.height - y)
                val n = rows * layout.width
                fill(buffer, n * Int.SIZE_BYTES)
                colors.rewind()
                colors.get(pixels, 0, n)
                bitmap.setPixels(pixels, 0, layout.width, 0, y, layout.width, rows)
            }
            return Page(layout.count, bitmap)
        } catch (e: Throwable) {
            bitmap.recycle()
            throw e
        }
    }
}
