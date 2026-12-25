package ru.kotletter.android

import android.content.Intent
import android.net.Uri
import android.os.Build
import android.view.MotionEvent
import android.view.View
import android.webkit.RenderProcessGoneDetail
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import bridge.ImageSession
import java.io.ByteArrayInputStream

private const val ORIGIN = "https://kotletter.invalid/"
private const val REMOTE = ORIGIN + "image/remote/"

// A fixed-width table can still be wider than the viewport after WebView's
// initial layout. Measure only rendered pixels. No script or DOM bridge.
private class LetterWebView(context: android.content.Context) : WebView(context) {
    var back: () -> Unit = {}
    private var swipeStart: Pair<Float, Float>? = null
    private var touched = false
    private var closed = false

    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        // A WebView consumes touch events before Compose. Only treat a
        // one-finger horizontal swipe on a fitted page as navigation.
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                touched = true
                swipeStart = if (canScrollHorizontally(1) || canScrollHorizontally(-1)) null else event.x to event.y
            }
            MotionEvent.ACTION_POINTER_DOWN, MotionEvent.ACTION_CANCEL -> swipeStart = null
            MotionEvent.ACTION_MOVE -> swipeStart?.let { (_, y) ->
                if (kotlin.math.abs(y - event.y) > 44 * resources.displayMetrics.density) swipeStart = null
            }
            MotionEvent.ACTION_UP -> {
                val start = swipeStart
                swipeStart = null
                if (start != null && start.first - event.x > 88 * resources.displayMetrics.density &&
                    kotlin.math.abs(start.second - event.y) < 44 * resources.displayMetrics.density) {
                    val cancel = MotionEvent.obtain(event)
                    cancel.action = MotionEvent.ACTION_CANCEL
                    super.dispatchTouchEvent(cancel)
                    cancel.recycle()
                    back()
                    return true
                }
            }
        }
        return super.dispatchTouchEvent(event)
    }

    fun fitContent() {
        if (closed || touched) return
        postVisualStateCallback(0, object : VisualStateCallback() {
            override fun onComplete(requestId: Long) {
                if (closed || touched || !isAttachedToWindow || width <= 0) return
                val extent = computeHorizontalScrollRange()
                if (extent > width + 2) zoomBy((width.toFloat() / extent).coerceAtLeast(0.01f))
            }
        })
    }

    override fun destroy() {
        closed = true
        super.destroy()
    }
}

private class MailPage(
    letter: Letter, private val model: InboxModel,
    private val remote: ImageSession?, private val imageError: () -> Unit,
    private val ask: (Uri) -> Unit, private val failed: () -> Unit,
) : WebViewClient() {
    private val id = letter.id
    private val images = letter.attachments.filter { it.inline && it.image && it.size > 0 }
        .associateBy { ORIGIN + "image/" + it.token }

    // WebView may intercept its own data: URL for loadDataWithBaseURL.
    // Let it decode that in-memory document, never a network request.
    override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse? {
        if (request.isForMainFrame && request.url.scheme == "data") return null
        val url = request.url.toString()
        val file = images[url]
        if (!request.isForMainFrame && request.method == "GET" && file != null) {
            try {
                return WebResourceResponse(file.media, null, 200, "OK",
                    mapOf("Cache-Control" to "no-store", "X-Content-Type-Options" to "nosniff"),
                    model.attachment(id, file))
            } catch (_: Exception) {
                // A missing local image must never fall back to the network.
            }
        }
        if (remote != null && !request.isForMainFrame && request.method == "GET" && url.startsWith(REMOTE)) {
            val photo = remote.fetch(url.removePrefix(REMOTE))
            val data = photo?.bytes()
            if (photo != null && data != null && displayableImage(data)) {
                return WebResourceResponse(photo.media(), null, 200, "OK",
                    mapOf("Cache-Control" to "no-store", "X-Content-Type-Options" to "nosniff"),
                    ByteArrayInputStream(data))
            }
            view.post { imageError() }
        }
        return WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", emptyMap(), ByteArrayInputStream(byteArrayOf()))
    }

    override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest): Boolean {
        val target = request.url
        if (request.isForMainFrame && request.hasGesture() &&
            target.scheme in listOf("https", "http") && !target.host.isNullOrBlank() &&
            target.userInfo == null && target.host != "kotletter.invalid") ask(target)
        return true
    }

    override fun onReceivedError(view: WebView, request: WebResourceRequest, error: WebResourceError) {
        if (request.isForMainFrame) failed()
    }

    override fun onReceivedHttpError(view: WebView, request: WebResourceRequest, response: WebResourceResponse) {
        if (request.isForMainFrame) failed()
    }

    override fun onRenderProcessGone(view: WebView, detail: RenderProcessGoneDetail): Boolean {
        failed()
        return true
    }

    override fun onPageFinished(view: WebView, url: String?) {
        (view as? LetterWebView)?.fitContent()
    }
}

@Composable
internal fun MailHtml(letter: Letter, model: InboxModel, modifier: Modifier, failed: () -> Unit) {
    val policy = LocalSettings.current.imagePolicy
    // Never retain a grant across closes, profiles or messages with the same local ID.
    key(model.mailbox, letter.id, letter.address, letter.html, policy) {
        var requested by remember { mutableStateOf(false) }
        var unavailable by remember { mutableStateOf(false) }
        val permitted = !BuildConfig.DEMO && letter.blockedImages && policy.allowImages(requested)
        val hasImages = remember { letter.html.contains(REMOTE) }
        if (letter.blockedImages && !permitted) {
            Row(Modifier.fillMaxWidth().background(Ink.top).padding(horizontal = 16.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Label(stringResource(R.string.blocked_images), 13,
                    Modifier.weight(1f).padding(vertical = 8.dp), color = Ink.muted, lines = 3)
                if (!BuildConfig.DEMO && policy == ImagePolicy.ASK) {
                    Label(stringResource(R.string.privacy_show), 14,
                        Modifier.weight(1f, fill = false).clickable(role = Role.Button) { requested = true }
                            .padding(vertical = 12.dp), color = Ink.link, weight = FontWeight.SemiBold, lines = 3)
                }
            }
        } else if (permitted && (unavailable || !hasImages)) {
            Label(stringResource(R.string.privacy_unavailable), 13, Modifier.padding(12.dp),
                color = Ink.muted, lines = 3)
        }
        key(permitted) {
            val session = remember { if (permitted && hasImages) model.mailbox.openImages(letter.id) else null }
            DisposableEffect(session) { onDispose { session?.close() } }
            MessagePage(letter, model, modifier, session, { unavailable = true }, failed)
        }
    }
}

@Composable
private fun MessagePage(
    letter: Letter, model: InboxModel, modifier: Modifier, session: ImageSession?,
    imageError: () -> Unit, failed: () -> Unit,
) {
    var destination by remember { mutableStateOf<Uri?>(null) }
    var openError by remember { mutableStateOf(false) }
    val context = LocalContext.current
    val zoom = LocalSettings.current.scalePercent
    val dark = isSystemInDarkTheme()
    if (WebView.getCurrentWebViewPackage() == null) {
        LaunchedEffect(Unit) { failed() }
        return
    }
    AndroidView(
        modifier = modifier,
        factory = { ctx ->
            LetterWebView(ctx).apply {
                back = model::backFromReader
                setBackgroundColor(if (dark) 0xff191d26.toInt() else android.graphics.Color.WHITE)
                isSaveEnabled = false
                importantForAutofill = View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS
                settings.apply {
                    textZoom = zoom
                    javaScriptEnabled = false
                    domStorageEnabled = false
                    allowFileAccess = false
                    allowContentAccess = false
                    blockNetworkLoads = true
                    cacheMode = WebSettings.LOAD_NO_CACHE
                    mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                    if (Build.VERSION.SDK_INT >= 33) isAlgorithmicDarkeningAllowed = dark
                    setSupportZoom(true)
                    builtInZoomControls = true
                    displayZoomControls = false
                    useWideViewPort = true
                    loadWithOverviewMode = true
                }
                setOnLongClickListener { true }
                setDownloadListener { _, _, _, _, _ -> }
                webViewClient = MailPage(letter, model, session, imageError, { destination = it; openError = false }, failed)
                loadDataWithBaseURL(ORIGIN, letter.html, "text/html", "UTF-8", null)
            }
        },
        onReset = null,
        onRelease = { it.destroy() },
    )
    val target = destination ?: return
    MailDialog(onDismissRequest = { destination = null }) {
        Column(Modifier.background(Ink.paper, RoundedCornerShape(20.dp)).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Label(stringResource(R.string.open_link), 19, weight = FontWeight.Bold, lines = 3)
            Label(target.host.orEmpty(), 17, color = Ink.link, weight = FontWeight.SemiBold, lines = 4)
            Label(target.toString(), 14, Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState()),
                color = Ink.muted, lines = Int.MAX_VALUE)
            if (openError) Label(stringResource(R.string.open_failed), 14, color = Ink.error, lines = 3)
            Row(Modifier.align(Alignment.End)) {
                Label(stringResource(R.string.cancel), 16, Modifier.clickable(role = Role.Button) {
                    destination = null
                }.padding(12.dp))
                Label(stringResource(R.string.open), 16, Modifier.clickable(role = Role.Button) {
                    try {
                        context.startActivity(Intent(Intent.ACTION_VIEW, target).addCategory(Intent.CATEGORY_BROWSABLE))
                        destination = null
                    } catch (_: Exception) {
                        openError = true
                    }
                }.padding(12.dp), color = Ink.link, weight = FontWeight.SemiBold)
            }
        }
    }
}
