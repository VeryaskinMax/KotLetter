package ru.kotletter.android

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject

private data class SenderResults(
    val messages: List<Letter> = emptyList(),
    val addresses: List<String> = emptyList(),
    val total: Int = 0,
)

@Composable
internal fun SenderMessages(model: InboxModel, current: Letter) {
    key(model.account?.id, current.id) { SenderList(model, current) }
}

@Composable
private fun SenderList(model: InboxModel, current: Letter) {
    val list = rememberLazyListState()
    val mailbox = model.mailbox
    val owner = model.account?.address.orEmpty()
    val size = LocalSettings.current.senderPageSize
    val cards = model.conversation.ifEmpty { listOf(current) }.map { it.id }
    var results by remember { mutableStateOf(SenderResults()) }
    var loading by remember { mutableStateOf(true) }
    var failed by remember { mutableStateOf(false) }
    var request by remember { mutableIntStateOf(0) }
    LaunchedEffect(request) {
        loading = true
        failed = false
        val previous = results.messages
        val cursor = previous.lastOrNull()
        try {
            results = withContext(Dispatchers.IO) {
                val raw = mailbox.otherMessages(current.id, JSONArray(cards).toString().encodeToByteArray(), owner,
                    size.toLong(), cursor?.date ?: 0L, cursor?.id ?: 0L)
                val page = JSONObject(raw.decodeToString())
                val peers = page.getJSONArray("peers")
                val batch = page.getJSONArray("items")
                val added = List(batch.length()) { batch.getJSONObject(it).letter() }
                val rows = (previous + added).distinctBy { it.id }
                // A concurrent move may invalidate the cursor. Never repeat a page
                // indefinitely when the query yields no new rows.
                val remaining = if (rows.size == previous.size) 0 else (page.getInt("total") - added.size).coerceAtLeast(0)
                SenderResults(rows, List(peers.length()) { peers.getString(it) }, rows.size + remaining)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            failed = true
        } finally {
            loading = false
        }
    }
    val rows = results.messages
    val peers = results.addresses
    val title = if (peers.size > 1 || current.fromSent) R.string.sender_participants else R.string.sender_messages
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(title, model.editing) { model.showSender(false) }
        if (peers.isNotEmpty()) {
            Row(Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Label(peers.joinToString(", "), 14, Modifier.weight(1f), color = Ink.muted, lines = 2)
                Label(stringResource(R.string.sender_shown, rows.size, results.total), 14, color = Ink.link)
            }
        }
        model.problem?.let { Label(stringResource(it), 14, Modifier.padding(12.dp), Ink.problem(it), lines = 4) }
        Divider()
        if (!loading && !failed && rows.isNotEmpty() && rows.size < results.total) {
            LaunchedEffect(list, rows.size, size) {
                val nearEnd = rows.lastIndex - minOf(4, size / 4)
                snapshotFlow {
                    val layout = list.layoutInfo
                    val last = layout.visibleItemsInfo.lastOrNull()?.index ?: -1
                    layout.totalItemsCount == rows.size && last >= maxOf(0, nearEnd)
                }.first { it }
                request++
            }
        }
        LazyColumn(Modifier.fillMaxSize(), state = list) {
            items(rows, key = { it.id }) { message ->
                Row(Modifier.fillMaxWidth().clickable(enabled = !model.editing, role = Role.Button) {
                    model.openSenderResult(message.id)
                }.padding(horizontal = 16.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Avatar(message, allowLogo = false)
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            Label(message.sender.ifBlank { stringResource(R.string.no_sender) }, 16, Modifier.weight(1f),
                                weight = if (message.seen) FontWeight.Medium else FontWeight.Bold)
                            AttachmentCount(message.attachmentCount)
                            if (message.important) Icon(Glyph.Star, Ink.link, 16, true)
                            Label(sentAt(message.date), 12, color = Ink.muted)
                        }
                        Label(message.subject.ifBlank { stringResource(R.string.no_subject) }, 15,
                            weight = if (message.seen) FontWeight.Normal else FontWeight.SemiBold)
                        if (message.body.isNotBlank()) Label(message.body.trim(), 14, color = Ink.muted)
                        Label(displayFolder(message.localFolder), 13, color = Ink.link)
                    }
                }
                Divider(74)
            }
            when {
                loading -> item { Notice(R.string.loading) }
                failed -> item { Notice(R.string.failure, R.string.retry) { request++ } }
                rows.isEmpty() -> item { Notice(R.string.sender_empty) }
            }
        }
    }
}
