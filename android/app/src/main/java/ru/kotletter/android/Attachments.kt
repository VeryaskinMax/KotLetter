package ru.kotletter.android

import android.content.ActivityNotFoundException
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import android.text.format.Formatter
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.DialogProperties
import bridge.Attachment
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.IOException
import java.io.InputStream

data class MailFile(
    val token: String, val name: String, val media: String, val size: Long, val inline: Boolean,
) {
    val image get() = media in setOf("image/png", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/avif")
}

internal fun JSONObject.mailFiles(): List<MailFile> {
    val files = optJSONArray("Files") ?: return emptyList()
    return List(files.length()) { index ->
        val item = files.getJSONObject(index)
        MailFile(item.getString("Token"), item.getString("Name"), item.getString("Media"),
            item.getLong("Size"), item.getBoolean("Inline"))
    }.sortedBy { it.inline }
}

// Never buffer a whole MIME part in the Java heap. Detect a short read before
// telling the user that the document was saved.
internal class AttachmentStream(private val file: Attachment, private var remaining: Long) : InputStream() {
    private var closed = false
    private val single = ByteArray(1)

    override fun read(): Int = if (read(single, 0, 1) == -1) -1 else single[0].toInt() and 255

    @Synchronized
    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (closed) throw IOException("closed")
        if (offset < 0 || length < 0 || length > buffer.size - offset) throw IndexOutOfBoundsException()
        if (length == 0) return 0
        if (remaining == 0L) return -1
        val count = minOf(length.toLong(), remaining, 128L * 1024)
        val bytes = try {
            file.readChunk(count)
        } catch (_: Exception) {
            throw IOException("attachment")
        }
        if (bytes == null || bytes.isEmpty() || bytes.size > count) throw IOException("short read")
        bytes.copyInto(buffer, offset)
        remaining -= bytes.size
        return bytes.size
    }

    @Synchronized
    override fun close() {
        if (!closed) {
            closed = true
            file.close()
        }
    }
}

internal fun attachmentThumbnail(open: () -> InputStream): Bitmap? {
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    open().buffered().use { BitmapFactory.decodeStream(it, null, options) }
    val edge = maxOf(options.outWidth, options.outHeight)
    if (edge !in 1..65536) return null
    options.inJustDecodeBounds = false
    while (edge / options.inSampleSize.coerceAtLeast(1) > 1600) {
        options.inSampleSize = options.inSampleSize.coerceAtLeast(1) * 2
    }
    return open().buffered().use { BitmapFactory.decodeStream(it, null, options) }
}

private val MailFile.kind: PreviewKind?
    get() = if (size < 0) null else previewKind(name, media)

@Composable
private fun ReceivedPreview(letter: Letter, model: InboxModel, file: MailFile, close: () -> Unit) {
    val kind = file.kind ?: return
    key(letter.id, file.token) {
        AttachmentPreview(file.name, kind, { model.attachment(letter.id, file) }, R.string.preview_partial, close)
    }
}

// Give ordinary attachments a direct entry point in both HTML and plain text.
// Keep embedded logos and inline images out of the header, but in the full list.
@Composable
internal fun ReaderAttachments(letter: Letter, model: InboxModel) {
    val files = remember(letter.attachments) { letter.attachments.filter { !it.inline && it.kind != null } }
    if (files.isEmpty()) return
    var preview by remember(letter.id) { mutableStateOf<MailFile?>(null) }
    LazyRow(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        items(files, key = { it.token }) { file ->
            val description = stringResource(R.string.draft_preview_open, file.name)
            Row(Modifier.widthIn(max = 216.dp).heightIn(min = 48.dp)
                .semantics { contentDescription = description }
                .clickable(role = Role.Button) { preview = file }
                .padding(vertical = 2.dp).background(Ink.wash, RoundedCornerShape(10.dp))
                .padding(horizontal = 10.dp, vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                Icon(Glyph.Attachment, Ink.link, 18)
                Column(Modifier.weight(1f, fill = false)) {
                    Label(file.name, 13, weight = FontWeight.Medium)
                    Label(stringResource(R.string.preview), 12, color = Ink.link)
                }
            }
        }
    }
    preview?.let { ReceivedPreview(letter, model, it) { preview = null } }
}

@Composable
internal fun Attachments(letter: Letter, model: InboxModel, dismiss: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var preview by remember(letter.id) { mutableStateOf<MailFile?>(null) }
    var pending by rememberSaveable { mutableStateOf<String?>(null) }
    var saving by remember { mutableStateOf(false) }
    var status by remember { mutableIntStateOf(0) }
    var saved by remember { mutableStateOf<Uri?>(null) }
    val selected = letter.attachments.firstOrNull { it.token == pending }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.StartActivityForResult()) { result ->
        val uri = result.data?.data
        val file = selected
        if (result.resultCode == android.app.Activity.RESULT_OK && uri?.scheme == "content" && file != null) {
            saving = true
            scope.launch {
                try {
                    withContext(Dispatchers.IO) {
                        model.attachment(letter.id, file).use { source ->
                            checkNotNull(context.contentResolver.openOutputStream(uri, "wt")).use { target ->
                                source.copyTo(target, 128 * 1024)
                            }
                        }
                    }
                    saved = uri
                    status = R.string.saved_file
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    status = R.string.file_failed
                } finally {
                    saving = false
                }
            }
        }
    }
    fun save(file: MailFile) {
        pending = file.token
        status = 0
        saved = null
        val intent = Intent(Intent.ACTION_CREATE_DOCUMENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = file.media
            putExtra(Intent.EXTRA_TITLE, file.name)
        }
        try {
            launcher.launch(intent)
        } catch (_: ActivityNotFoundException) {
            status = R.string.open_failed
        }
    }

    val listState = rememberLazyListState()
    val fileToPreview = preview
    if (fileToPreview != null) {
        ReceivedPreview(letter, model, fileToPreview) { preview = null }
        return
    }
    MailDialog(onDismissRequest = { if (!saving) dismiss() },
        properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Column(Modifier.widthIn(max = 550.dp).fillMaxWidth().padding(14.dp)
            .background(Ink.paper, RoundedCornerShape(22.dp)).padding(14.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Label(stringResource(R.string.attachments), 20, Modifier.weight(1f),
                    weight = FontWeight.Bold, lines = 2)
                if (!saving) Action(Glyph.Clear, R.string.close_attachment, onClick = dismiss)
            }
            LazyColumn(Modifier.weight(1f, fill = false), state = listState) {
                items(letter.attachments, key = { it.token }) { file ->
                    Divider()
                    val available = file.size >= 0
                    val canPreview = file.kind != null
                    val description = stringResource(R.string.draft_preview_open, file.name)
                    val target = if (canPreview) Modifier.semantics { contentDescription = description }
                        .clickable(enabled = !saving, role = Role.Button) { preview = file } else Modifier
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Row(Modifier.weight(1f).then(target).padding(vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically) {
                            Icon(Glyph.Attachment, if (canPreview) Ink.link else Ink.muted)
                            Spacer(Modifier.width(10.dp))
                            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                Label(file.name, 16, lines = 3, weight = FontWeight.SemiBold)
                                val size = if (available) Formatter.formatShortFileSize(context, file.size)
                                    else stringResource(R.string.file_missing)
                                val info = if (file.inline) stringResource(R.string.inline_file) else file.media
                                Label("$info · $size", 13, color = Ink.muted, lines = 2)
                                if (available) {
                                    val hint = if (canPreview) R.string.preview else R.string.draft_preview_unsupported
                                    Label(stringResource(hint), 14, color = if (canPreview) Ink.link else Ink.muted, lines = 2)
                                }
                            }
                        }
                        if (available) {
                            val saveDescription = stringResource(R.string.save_as, file.name)
                            Column(Modifier.semantics { contentDescription = saveDescription }
                                .clickable(enabled = !saving, role = Role.Button) { save(file) }
                                .padding(8.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                                Icon(Glyph.Download, Ink.link)
                                Label(stringResource(R.string.save_file), 12, color = Ink.link)
                            }
                        }
                    }
                }
            }
            if (saving || status != 0) {
                Divider()
                Row(Modifier.fillMaxWidth().padding(vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
                    Label(stringResource(if (saving) R.string.saving_file else status), 14, Modifier.weight(1f),
                        if (saving || saved != null) Ink.muted else Ink.error, lines = 3)
                    val uri = saved
                    if (!saving && uri != null && selected != null) {
                        Label(stringResource(R.string.open), 15, Modifier.clickable(role = Role.Button) {
                            try {
                                context.startActivity(Intent(Intent.ACTION_VIEW)
                                    .setDataAndType(uri, selected.media)
                                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
                            } catch (_: Exception) {
                                saved = null
                                status = R.string.open_failed
                            }
                        }.padding(10.dp), color = Ink.link, weight = FontWeight.SemiBold)
                    }
                }
            }
        }
    }
}
