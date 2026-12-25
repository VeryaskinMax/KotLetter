package ru.kotletter.android

import android.Manifest
import android.content.ContentResolver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.graphics.SurfaceTexture
import android.hardware.camera2.CameraCaptureSession
import android.hardware.camera2.CameraCharacteristics
import android.hardware.camera2.CameraDevice
import android.hardware.camera2.CameraManager
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.Surface
import android.view.TextureView
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.LifecycleResumeEffect
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import kotlinx.coroutines.*

@Composable
internal fun TransferScanner(onBack: () -> Unit, onScan: (String) -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var scanning by remember { mutableStateOf(false) }
    var reading by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<Int?>(null) }
    fun accept(value: String?) {
        scanning = false
        // Never interpret a QR code as a URL. The transport validates the complete invitation.
        if (value != null && value.startsWith("KotLetterTransfer:1:") && value.length <= 256) onScan(value)
        else error = R.string.scanner_invalid
    }
    val camera = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (granted) scanning = true else error = R.string.scanner_permission
    }
    val picker = rememberLauncherForActivityResult(LocalImageDocument) { uri ->
        if (uri != null) scope.launch {
            reading = true
            try {
                val value = withContext(Dispatchers.IO) { scanFile(context.contentResolver, uri) }
                accept(value)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                error = R.string.scanner_image_error
            } finally {
                reading = false
            }
        }
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(R.string.scanner_title, back = onBack)
        Column(
            Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(18.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Label(stringResource(if (scanning) R.string.scanner_active else R.string.scanner_guide),
                16, color = Ink.muted, lines = Int.MAX_VALUE)
            error?.let { Label(stringResource(it), 15, color = Ink.error, lines = Int.MAX_VALUE) }
            if (reading) {
                Label(stringResource(R.string.scanner_reading), 16, color = Ink.link)
            } else {
                if (scanning) ScannerPreview(::accept) {
                    scanning = false
                    error = R.string.scanner_unavailable
                }
                PrimaryButton(stringResource(if (scanning) R.string.scanner_stop else R.string.scanner_camera)) {
                    error = null
                    if (scanning) scanning = false else camera.launch(Manifest.permission.CAMERA)
                }
                if (!scanning) {
                    Label(stringResource(R.string.scanner_pick), 16,
                        Modifier.fillMaxWidth().clickable(role = Role.Button) {
                            error = null
                            try {
                                picker.launch(arrayOf("image/*"))
                            } catch (_: Exception) {
                                error = R.string.scanner_image_error
                            }
                        }.padding(vertical = 14.dp), Ink.link, FontWeight.SemiBold, lines = 3)
                }
            }
        }
    }
}

private object LocalImageDocument : ActivityResultContracts.OpenDocument() {
    override fun createIntent(context: Context, input: Array<String>): Intent =
        super.createIntent(context, input).putExtra(Intent.EXTRA_LOCAL_ONLY, true)
}

private fun scanFile(resolver: ContentResolver, uri: Uri): String? {
    require(uri.scheme == ContentResolver.SCHEME_CONTENT)
    // A provider can omit the size or return different bytes on a second open.
    val bytes = ByteArray(8 * 1024 * 1024)
    var size = 0
    requireNotNull(resolver.openInputStream(uri)).use { input ->
        while (size < bytes.size) {
            val read = input.read(bytes, size, bytes.size - size)
            if (read < 0) break
            require(read > 0)
            size += read
        }
        require(input.read() < 0)
    }
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, size, options)
    require(options.outWidth in 1..8192 && options.outHeight in 1..8192)
    options.inJustDecodeBounds = false
    options.inPreferredConfig = Bitmap.Config.RGB_565
    options.inSampleSize = 1
    while (maxOf(options.outWidth, options.outHeight) > 2048 * options.inSampleSize) {
        options.inSampleSize *= 2
    }
    return readQr(requireNotNull(BitmapFactory.decodeByteArray(bytes, 0, size, options)))
}

private fun readQr(image: Bitmap): String? {
    val width = image.width
    val height = image.height
    val pixels = try {
        require(width in 1..2048 && height in 1..2048)
        IntArray(width * height).also { image.getPixels(it, 0, width, 0, 0, width, height) }
    } finally {
        image.recycle()
    }
    val data = BinaryBitmap(HybridBinarizer(RGBLuminanceSource(width, height, pixels)))
    return try {
        QRCodeReader().decode(data, mapOf(DecodeHintType.TRY_HARDER to true)).text
    } catch (_: ReaderException) {
        null
    }
}

@Composable
private fun ScannerPreview(found: (String) -> Unit, failed: () -> Unit) {
    val onFound by rememberUpdatedState(found)
    val onFailed by rememberUpdatedState(failed)
    val scope = rememberCoroutineScope()
    var preview by remember { mutableStateOf<TextureView?>(null) }
    AndroidView(
        factory = { context -> TextureView(context).also { preview = it } },
        modifier = Modifier.sizeIn(maxWidth = 360.dp).fillMaxWidth().aspectRatio(1f)
            .clip(RoundedCornerShape(16.dp)).background(Ink.wash),
    )
    val view = preview ?: return
    LifecycleResumeEffect(view) {
        var camera: QrCamera? = null
        val listener = object : TextureView.SurfaceTextureListener {
            override fun onSurfaceTextureAvailable(surface: SurfaceTexture, width: Int, height: Int) {
                camera = QrCamera(view, scope, { onFound(it) }, { onFailed() }).also { it.open(surface) }
            }
            override fun onSurfaceTextureDestroyed(surface: SurfaceTexture): Boolean {
                camera?.close()
                camera = null
                return true
            }
            override fun onSurfaceTextureUpdated(surface: SurfaceTexture) { camera?.sample() }
            override fun onSurfaceTextureSizeChanged(surface: SurfaceTexture, width: Int, height: Int) {
                camera?.orient()
            }
        }
        view.surfaceTextureListener = listener
        view.surfaceTexture?.let { listener.onSurfaceTextureAvailable(it, view.width, view.height) }
        onPauseOrDispose {
            view.surfaceTextureListener = null
            camera?.close()
        }
    }
}

// The main looper owns the preview and every camera callback. A single decoder
// samples the visible square, so neither frames nor callbacks build up.
private class QrCamera(
    private val view: TextureView, private val scope: CoroutineScope,
    private val found: (String) -> Unit, private val failed: () -> Unit,
) : CameraDevice.StateCallback() {
    private val main = Handler(Looper.getMainLooper())
    private var output: Surface? = null
    private var device: CameraDevice? = null
    private var session: CameraCaptureSession? = null
    private var sensorDegrees = 0
    private var displayTurns = -1
    private var ratio = 1f
    private var decoder: Job? = null
    private var next = 0L
    private var closed = false

    fun open(texture: SurfaceTexture) {
        try {
            val context = view.context
            if (context.checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) return fail()
            val manager = checkNotNull(context.getSystemService(CameraManager::class.java))
            val cameras = manager.cameraIdList.map { it to manager.getCameraCharacteristics(it) }
            val (id, info) = cameras.firstOrNull {
                it.second[CameraCharacteristics.LENS_FACING] == CameraCharacteristics.LENS_FACING_BACK
            } ?: cameras.first()
            val sizes = checkNotNull(info[CameraCharacteristics.SCALER_STREAM_CONFIGURATION_MAP])
                .getOutputSizes(SurfaceTexture::class.java)
            val size = sizes.filter { it.width <= 1920 && it.height <= 1080 }
                .minByOrNull { kotlin.math.abs(it.width - 1280) } ?: sizes.minBy { it.width }
            texture.setDefaultBufferSize(size.width, size.height)
            ratio = size.width.toFloat() / size.height
            sensorDegrees = info[CameraCharacteristics.SENSOR_ORIENTATION] ?: 0
            orient()
            output = Surface(texture)
            manager.openCamera(id, this, main)
        } catch (_: Exception) {
            fail()
        }
    }

    fun orient() {
        displayTurns = view.display?.rotation ?: Surface.ROTATION_0
        val transform = scannerTransform(ratio, sensorDegrees, displayTurns)
        view.setTransform(Matrix().apply {
            val cx = view.width / 2f
            val cy = view.height / 2f
            setScale(transform.scaleX, transform.scaleY, cx, cy)
            postRotate(transform.degrees.toFloat(), cx, cy)
        })
    }

    @Suppress("DEPRECATION") // The SessionConfiguration overload requires API 28.
    override fun onOpened(camera: CameraDevice) {
        if (closed) return camera.close()
        device = camera
        try {
            val surface = checkNotNull(output)
            val request = camera.createCaptureRequest(CameraDevice.TEMPLATE_PREVIEW).apply {
                addTarget(surface)
            }.build()
            camera.createCaptureSession(listOf(surface), object : CameraCaptureSession.StateCallback() {
                override fun onConfigured(value: CameraCaptureSession) {
                    if (closed) return value.close()
                    session = value
                    try {
                        value.setRepeatingRequest(request, null, main)
                    } catch (_: Exception) {
                        fail()
                    }
                }
                override fun onConfigureFailed(value: CameraCaptureSession) {
                    value.close()
                    fail()
                }
            }, main)
        } catch (_: Exception) {
            fail()
        }
    }

    override fun onDisconnected(camera: CameraDevice) {
        camera.close()
        fail()
    }

    override fun onError(camera: CameraDevice, error: Int) = onDisconnected(camera)

    fun sample() {
        if (closed || decoder?.isActive == true || SystemClock.elapsedRealtime() < next) return
        // A half-turn can leave the surface size and activity unchanged.
        if (displayTurns != (view.display?.rotation ?: Surface.ROTATION_0)) {
            orient()
            return
        }
        next = SystemClock.elapsedRealtime() + 300
        decoder = scope.launch {
            try {
                val frame = view.getBitmap(720, 720) ?: return@launch
                val code = withContext(Dispatchers.Default) { readQr(frame) } ?: return@launch
                if (!closed) {
                    close()
                    found(code)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                fail()
            }
        }
    }

    private fun fail() {
        if (closed) return
        close()
        failed()
    }

    fun close() {
        if (closed) return
        closed = true
        decoder?.cancel()
        session?.close()
        device?.close()
        output?.release()
    }
}
