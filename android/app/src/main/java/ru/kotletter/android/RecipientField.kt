package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.input.key.*
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import bridge.Mailbox
import kotlinx.coroutines.*
import org.json.JSONArray
import org.json.JSONObject

internal class Recipient(o: JSONObject) {
    val address = o.getString("address")
    val name = o.getString("name")
}

// Both fields share one local scan, tied to the mailbox captured when the
// editor opened. No contacts or search terms are saved in Activity state.
internal class RecipientLookup(box: Mailbox, sender: String) {
    private val directory by lazy { box.newRecipientDirectory(sender) }

    suspend fun find(input: RecipientInput): List<Recipient> = withContext(Dispatchers.IO) {
        val contacts = directory
        ensureActive()
        val excluded = JSONArray(input.excluded).toString().encodeToByteArray()
        contacts.matches(input.query, excluded).decodeRows(::Recipient)
    }
}

@Composable
internal fun RecipientField(
    label: Int, state: TextFieldState, other: TextFieldState, enabled: Boolean, lookup: RecipientLookup,
) {
    var focused by remember(state) { mutableStateOf(false) }
    val text = state.text.toString()
    val selection = state.selection
    val peer = other.text.toString()
    var dismissed by remember(state, focused) { mutableStateOf<String?>(null) }
    val input = remember(text, selection, peer, enabled, focused, dismissed) {
        if (enabled && focused && selection.collapsed && dismissed != text) recipientAt(text, selection.start, peer)
        else null
    }
    var rows by remember(lookup, input) { mutableStateOf(emptyList<Recipient>()) }
    var highlight by remember(lookup, input) { mutableIntStateOf(-1) }
    LaunchedEffect(lookup, input) {
        if (input == null) return@LaunchedEffect
        dismissed = null
        delay(100)
        try {
            rows = lookup.find(input)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // A failed optional lookup must not prevent entering an address.
            rows = emptyList()
        }
    }

    fun choose(row: Recipient) {
        if (input == null || !enabled || !focused || row !in rows ||
            text != state.text.toString() || selection != state.selection || peer != other.text.toString()) return
        val insert = input.replacement(row.address)
        state.edit {
            replace(input.start, input.end, insert)
            this.selection = TextRange(input.start + insert.length)
        }
        dismissed = state.text.toString()
    }
    val controls = Modifier.onFocusChanged { focused = it.isFocused }.onPreviewKeyEvent { event ->
        if (event.type != KeyEventType.KeyDown || rows.isEmpty() || event.isCtrlPressed ||
            event.isMetaPressed || event.isAltPressed || event.isShiftPressed) return@onPreviewKeyEvent false
        when (event.key) {
            Key.DirectionDown -> highlight = (highlight + 1) % rows.size
            Key.DirectionUp -> highlight = if (highlight <= 0) rows.lastIndex else highlight - 1
            Key.Enter, Key.NumPadEnter -> choose(rows.getOrNull(highlight) ?: return@onPreviewKeyEvent false)
            Key.Escape -> dismissed = text
            else -> return@onPreviewKeyEvent false
        }
        true
    }
    EditorField(label, state, enabled, controls)
    if (rows.isEmpty()) return
    BackHandler { dismissed = text }
    Column(Modifier.fillMaxWidth().padding(vertical = 4.dp).clip(RoundedCornerShape(12.dp))
        .background(Ink.top)) {
        rows.forEachIndexed { index, row ->
            val active = index == highlight
            Row(Modifier.fillMaxWidth().semantics { selected = active }
                .background(if (active) Ink.link.copy(alpha = .13f) else Ink.top)
                .clickable(role = Role.Button, onClickLabel = stringResource(R.string.recipient_insert)) { choose(row) }
                .heightIn(min = 48.dp).padding(horizontal = 12.dp, vertical = 7.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Icon(Glyph.Envelope, Ink.link, 20)
                Column(Modifier.weight(1f)) {
                    Label(row.address, 15, weight = FontWeight.Medium, lines = 2)
                    if (row.name.isNotBlank()) Label(row.name, 13, color = Ink.muted)
                }
            }
        }
    }
}
