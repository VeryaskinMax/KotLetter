package ru.kotletter.android

import android.graphics.Bitmap
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.rememberTransformableState
import androidx.compose.foundation.gestures.transformable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.InputStream

internal enum class PreviewKind { IMAGE, PDF, TEXT }

// Both sources supply local streams. Only use passive renderers, never a WebView
// or an external viewer. Some servers send every attachment as octet-stream.
internal fun previewKind(name: String, media: String = ""): PreviewKind? {
    val type = media.substringBefore(';').trim().lowercase()
    return when (type) {
        "image/jpeg", "image/png", "image/webp", "image/gif", "image/bmp",
        "image/avif", "image/heic", "image/heif" -> PreviewKind.IMAGE
        "application/pdf" -> PreviewKind.PDF
        else -> when (name.substringAfterLast('.', "").lowercase()) {
            "jpg", "jpeg", "png", "webp", "gif", "bmp", "avif", "heic", "heif" -> PreviewKind.IMAGE
            "pdf" -> PreviewKind.PDF
            "txt", "md", "csv", "tsv", "log", "json", "xml" -> PreviewKind.TEXT
            else -> when (type) {
                "text/plain", "text/csv", "text/markdown", "text/tab-separated-values",
                "application/json", "application/xml", "text/xml" -> PreviewKind.TEXT
                else -> null
            }
        }
    }
}

@Composable
internal fun AttachmentPreview(
    name: String,
    kind: PreviewKind,
    open: () -> InputStream,
    partialHint: Int,
    close: () -> Unit,
) {
    val app = LocalContext.current.applicationContext
    var picture by remember { mutableStateOf<Bitmap?>(null) }
    var text by remember { mutableStateOf<String?>(null) }
    var page by remember { mutableIntStateOf(0) }
    var total by remember { mutableIntStateOf(0) }
    var failed by remember { mutableStateOf(false) }
    val textLimit = 32 * 1024
    LaunchedEffect(name, kind) {
        try {
            withContext(Dispatchers.IO) {
                when (kind) {
                    PreviewKind.IMAGE -> picture = checkNotNull(attachmentThumbnail(open))
                    PreviewKind.TEXT -> text = open().bufferedReader().use { reader ->
                        val chars = CharArray(textLimit + 1)
                        var count = 0
                        while (count < chars.size) {
                            val read = reader.read(chars, count, chars.size - count)
                            if (read <= 0) break
                            count += read
                        }
                        String(chars, 0, count)
                    }
                    PreviewKind.PDF -> withPdfPreview(app, open) { renderer ->
                        snapshotFlow { page }.collect { index ->
                            val result = renderer.page(index)
                            total = result.count
                            picture = result.bitmap
                        }
                    }
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            failed = true
        }
    }
    MailDialog(close, DialogProperties(usePlatformDefaultWidth = false)) {
        Column(Modifier.fillMaxWidth().padding(12.dp).background(Ink.paper, RoundedCornerShape(18.dp))
            .padding(14.dp), horizontalAlignment = Alignment.CenterHorizontally) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Label(name, 17, Modifier.weight(1f), weight = FontWeight.SemiBold, lines = 2)
                Action(Glyph.Clear, R.string.close_attachment, onClick = close)
            }
            val content = text
            val bitmap = picture
            when {
                failed -> Hint(R.string.draft_preview_error)
                content != null -> Column(Modifier.fillMaxWidth().weight(1f, fill = false)
                    .verticalScroll(rememberScrollState())) {
                    if (content.length > textLimit) Hint(partialHint)
                    if (content.isEmpty()) Hint(R.string.draft_preview_empty)
                    else Label(content.take(textLimit), 15, lines = Int.MAX_VALUE)
                }
                bitmap == null -> Hint(R.string.loading)
                else -> {
                    var zoom by remember(bitmap) { mutableFloatStateOf(1f) }
                    var offset by remember(bitmap) { mutableStateOf(Offset.Zero) }
                    val transform = rememberTransformableState { _, factor, pan, _ ->
                        zoom = (zoom * factor).coerceIn(1f, 5f)
                        offset = if (zoom == 1f) Offset.Zero else offset + pan
                    }
                    Image(bitmap.asImageBitmap(), name, Modifier.fillMaxWidth().weight(1f, fill = false)
                        .clipToBounds().transformable(transform).graphicsLayer {
                            scaleX = zoom
                            scaleY = zoom
                            val dx = (zoom - 1) * size.width / 2
                            val dy = (zoom - 1) * size.height / 2
                            translationX = offset.x.coerceIn(-dx, dx)
                            translationY = offset.y.coerceIn(-dy, dy)
                        })
                }
            }
            if (total > 1 && !failed) Row(verticalAlignment = Alignment.CenterVertically) {
                Action(Glyph.Back, R.string.draft_preview_previous, enabled = bitmap != null && page > 0) {
                    picture = null
                    page--
                }
                Label(stringResource(R.string.draft_preview_page, page + 1, total), 15)
                Action(Glyph.Forward, R.string.draft_preview_next, enabled = bitmap != null && page < total - 1) {
                    picture = null
                    page++
                }
            }
        }
    }
}
