package ru.kotletter.android

import androidx.core.graphics.toColorInt

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.input.InputTransformation
import androidx.compose.foundation.text.input.OutputTransformation
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.maxLengthReject
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlin.math.roundToInt

internal class SignatureEditor(initial: SignatureText, val message: Boolean) {
    constructor(profile: Outgoing?) : this(
        SignatureText(profile?.signature.orEmpty(), profile?.signatureStyles.orEmpty()), false)
    val input = TextFieldState(initial.text, if (message) TextRange.Zero else TextRange(initial.text.length))
    private var saved by mutableStateOf(initial)
    private var typing by mutableStateOf<Pair<Int, Int>?>(null)
    private val undo = mutableStateListOf<SignatureText>()
    private val redo = mutableStateListOf<SignatureText>()
    val canUndo get() = undo.isNotEmpty()
    val canRedo get() = redo.isNotEmpty()
    val value by derivedStateOf { saved.edit(input.text.toString(), typing) }
    val active: Int get() {
        val range = input.selection
        if (message && range.collapsed) {
            typing?.takeIf { it.first == range.start }?.let { return it.second }
            return value.codes.getOrNull(range.start - 1)?.minus('\u0100') ?: 0
        }
        return value.codes.getOrNull(if (range.collapsed) 0 else range.min)?.minus('\u0100') ?: 0
    }

    fun style(mask: Int, exact: Int? = null) {
        record()
        val range = input.selection
        if (message && range.collapsed) {
            val bits = active
            typing = range.start to (if (exact == null) bits xor mask else (bits and mask.inv()) or exact)
        } else edit { a, b -> format(a, b, mask, exact) }
    }
    fun toggleList(numbered: Boolean) = edit { a, b ->
        list(a, b, numbered, if (message) Int.MAX_VALUE else 4096)
    }

    fun record() {
        if (saved.text != input.text.toString()) {
            set(value)
            typing = null
        } else if (typing?.first != input.selection.start) typing = null
    }

    private fun set(next: SignatureText) {
        if (next == saved) return
        while (undo.isNotEmpty() && (undo.size >= 50 || message && undo.sumOf { it.text.length } > 1000000)) {
            undo.removeAt(0)
        }
        undo.add(saved)
        redo.clear()
        saved = next
    }

    private fun render(next: SignatureText) {
        if (input.text.toString() != next.text) {
            val old = input.selection
            val delta = next.text.length - input.text.length
            val end = (old.max + delta).coerceIn(0, next.text.length)
            input.edit {
                replace(0, length, next.text)
                selection = if (old.collapsed) TextRange(end) else TextRange(old.min.coerceAtMost(end), end)
            }
        }
    }

    fun edit(operation: SignatureText.(Int, Int) -> SignatureText) {
        record()
        typing = null
        val range = input.selection
        set(saved.operation(range.min, range.max))
        render(saved)
    }

    fun history(back: Boolean) {
        record()
        typing = null
        val stack = if (back) undo else redo
        if (stack.isEmpty()) return
        (if (back) redo else undo).add(saved)
        saved = stack.removeAt(stack.lastIndex)
        render(saved)
    }
}

private fun span(bits: Int): SpanStyle {
    val size = signatureSizes[(bits and SIGNATURE_SIZE) shr 4]
    val color = signatureColors[(bits and SIGNATURE_COLOR) shr 6]
    val decoration = when (bits and (SIGNATURE_UNDERLINE or SIGNATURE_STRIKE)) {
        0 -> null
        SIGNATURE_UNDERLINE -> TextDecoration.Underline
        SIGNATURE_STRIKE -> TextDecoration.LineThrough
        else -> TextDecoration.combine(listOf(TextDecoration.Underline, TextDecoration.LineThrough))
    }
    return SpanStyle(
        color = if (color.isEmpty()) Color.Unspecified else Color(color.toColorInt()),
        fontSize = if (size == 0) androidx.compose.ui.unit.TextUnit.Unspecified else size.sp,
        fontWeight = if (bits and SIGNATURE_BOLD != 0) FontWeight.Bold else null,
        fontStyle = if (bits and SIGNATURE_ITALIC != 0) FontStyle.Italic else null,
        textDecoration = decoration,
    )
}

@Composable
internal fun SignatureInput(
    editor: SignatureEditor, enabled: Boolean, label: String,
    modifier: Modifier = Modifier, signature: String = "",
) {
    val input = editor.input
    LaunchedEffect(editor) { snapshotFlow { input.text.toString() to input.selection }.collect { editor.record() } }
    val current = editor.value
    val bits = editor.active
    val canFormat = enabled && (editor.message || current.text.isNotEmpty())
    val colorIndex = (bits and SIGNATURE_COLOR) shr 6
    val sizeIndex = (bits and SIGNATURE_SIZE) shr 4
    val color = span(bits).color
    val shape = RoundedCornerShape(14.dp)
    Column(modifier.fillMaxWidth().clip(shape).border(1.dp, Ink.line, shape)) {
        val gap = current.text.signatureGap(signature)
        var viewport by remember(editor) { mutableIntStateOf(0) }
        var naturalHeight by remember(editor) { mutableIntStateOf(0) }
        var lineHeight by remember(editor) { mutableIntStateOf(0) }
        val lines = if (gap == null) 0 else signaturePaddingLines(viewport, naturalHeight, lineHeight)
        // Changing the transformation object restarts the focused input session.
        // Let Compose re-render the spacer during IME animation without requesting
        // the keyboard again when the user has just dismissed it.
        val paddingLines by rememberUpdatedState(lines)
        val display = remember(editor, signature) {
            OutputTransformation {
                val padding = paddingLines
                val latest = editor.value
                if (latest.text == asCharSequence().toString()) {
                    // OutputTransformation never writes into the draft or the MIME body.
                    // Map taps on the visual spacer to the end of the user's text.
                    val at = if (padding > 0) latest.text.signatureGap(signature)?.minus(1) else null
                    if (at != null) replace(at, at, "\n".repeat(padding))
                    latest.each(0, at ?: latest.text.length) { start, end, style ->
                        if (style != 0) addStyle(span(style), start, end)
                    }
                    if (at != null) latest.each(at) { start, end, style ->
                        if (style != 0) addStyle(span(style), start + padding, end + padding)
                    }
                }
            }
        }
        BasicTextField(
            state = input, enabled = enabled, textStyle = TextStyle(fontSize = 16.sp, color = Ink.primary),
            lineLimits = if (editor.message) TextFieldLineLimits.MultiLine()
                else TextFieldLineLimits.MultiLine(minHeightInLines = 3, maxHeightInLines = 8),
            cursorBrush = SolidColor(Ink.link),
            inputTransformation = if (editor.message) null else InputTransformation.maxLengthReject(4096),
            outputTransformation = display,
            onTextLayout = { result ->
                val layout = result()
                if (gap != null && layout != null && layout.layoutInput.text.length == current.text.length + lines) {
                    // Remove the visual padding from the measured height before computing
                    // the next layout. Wrapped lines, font sizes and the keyboard can change it.
                    val first = layout.getLineForOffset(gap)
                    val last = layout.getLineForOffset(gap + lines)
                    val padding = layout.getLineTop(last) - layout.getLineTop(first)
                    lineHeight = (layout.getLineBottom(last) - layout.getLineTop(last)).roundToInt()
                    naturalHeight = (layout.multiParagraph.height - padding).roundToInt()
                }
            },
            modifier = Modifier.fillMaxWidth().then(if (editor.message) Modifier.weight(1f) else Modifier)
                .semantics { contentDescription = label }.padding(15.dp).onSizeChanged { viewport = it.height },
        )
        // Android normally floats Cut / Copy / Paste above the selection.
        // Keep the controls below the text so selecting does not shift the cursor.
        Divider()
        Row(Modifier.fillMaxWidth().background(Ink.top).horizontalScroll(rememberScrollState()).padding(4.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
            @Composable fun button(
                title: String, symbol: String, flag: Int = 0, available: Boolean = canFormat,
                tint: Color = Ink.primary, action: () -> Unit,
            ) {
                val on = flag != 0 && bits and flag != 0
                val foreground = if (!available) Ink.muted else if (on) Ink.link else tint
                Box(Modifier.size(42.dp).clip(RoundedCornerShape(10.dp)).background(if (on) Ink.paper else Ink.top)
                    .semantics { contentDescription = title }
                    .clickable(enabled = available, role = Role.Button, onClick = action),
                    contentAlignment = Alignment.Center) {
                    BasicText(symbol, style = TextStyle(fontSize = 18.sp, color = foreground)
                        .merge(span(flag).let { TextStyle(fontWeight = it.fontWeight, fontStyle = it.fontStyle,
                            textDecoration = it.textDecoration) }))
                }
            }
            button(stringResource(if (editor.message) R.string.out_undo else R.string.signature_undo), "↶", available = enabled && editor.canUndo) { editor.history(true) }
            button(stringResource(if (editor.message) R.string.out_redo else R.string.signature_redo), "↷", available = enabled && editor.canRedo) { editor.history(false) }
            button(stringResource(R.string.signature_size), if (sizeIndex == 0) "16" else signatureSizes[sizeIndex].toString()) {
                editor.style(SIGNATURE_SIZE, ((sizeIndex + 1) % 4) shl 4)
            }
            val english = LocalSettings.current.language == AppLanguage.ENGLISH
            button(stringResource(R.string.signature_bold), if (english) "B" else "Ж", SIGNATURE_BOLD) {
                editor.style(SIGNATURE_BOLD)
            }
            button(stringResource(R.string.signature_italic), if (english) "I" else "К", SIGNATURE_ITALIC) {
                editor.style(SIGNATURE_ITALIC)
            }
            button(stringResource(R.string.signature_underline), if (english) "U" else "Ч", SIGNATURE_UNDERLINE) {
                editor.style(SIGNATURE_UNDERLINE)
            }
            button(stringResource(R.string.signature_strike), if (english) "S" else "З", SIGNATURE_STRIKE) {
                editor.style(SIGNATURE_STRIKE)
            }
            button(stringResource(R.string.signature_color), "A", tint = if (colorIndex == 0) Ink.primary else color) {
                editor.style(SIGNATURE_COLOR, ((colorIndex + 1) % 4) shl 6)
            }
            button(stringResource(R.string.signature_bullets), "• ≡") {
                editor.toggleList(false)
            }
            button(stringResource(R.string.signature_numbers), "1. ≡") {
                editor.toggleList(true)
            }
            button(stringResource(R.string.signature_remove), "Tₓ") {
                editor.style(255, 0)
            }
        }
    }
}
