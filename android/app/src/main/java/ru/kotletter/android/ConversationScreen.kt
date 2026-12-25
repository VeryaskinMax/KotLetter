package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp

@Composable
internal fun ConversationCount(count: Int, show: (() -> Unit)?) {
    MessageBadge(Glyph.Thread, count, stringResource(R.string.threads_count, count), show)
}

@Composable
internal fun AttachmentCount(count: Int) {
    if (count > 0) MessageBadge(Glyph.Attachment, count, stringResource(R.string.attachment_count, count))
}

@Composable
private fun MessageBadge(icon: Glyph, count: Int, description: String, show: (() -> Unit)? = null) {
    val action = if (show == null) Modifier else Modifier.clickable(role = Role.Button, onClick = show)
    Row(Modifier.clip(CircleShape).background(Ink.link.copy(alpha = .10f))
        .semantics { contentDescription = description }.then(action).padding(horizontal = 8.dp, vertical = 3.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        Icon(icon, Ink.link, 14)
        Label(number(count), 13, color = Ink.link, weight = FontWeight.SemiBold)
    }
}

@Composable
internal fun ConversationButton(cards: List<Letter>, current: Letter, show: () -> Unit) {
    val position = cards.indexOfFirst { it.id == current.id } + 1
    val title = stringResource(R.string.threads_list)
    Row(Modifier.heightIn(min = 48.dp).clickable(role = Role.Button, onClick = show)
        .padding(horizontal = 7.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        Icon(Glyph.Thread, Ink.link, 19)
        Label(stringResource(R.string.threads_position, position, cards.size), 13,
            Modifier.semantics { contentDescription = title }, color = Ink.link)
    }
}

@Composable
internal fun ConversationScreen(model: InboxModel, current: Letter?, close: () -> Unit, open: (Letter) -> Unit) {
    val cards = model.conversation
    val parents = remember(cards) {
        cards.withIndex().filter { it.value.messageID.isNotEmpty() }.associate { it.value.messageID to it.index }
    }
    val position = cards.indexOfFirst { it.id == current?.id }.takeIf { it >= 0 } ?: cards.lastIndex
    val list = rememberLazyListState((position - 2).coerceAtLeast(0))
    BackHandler(onBack = close)
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        Row(Modifier.fillMaxWidth().padding(start = 6.dp, end = 16.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically) {
            Action(Glyph.Back, R.string.back, onClick = close)
            Label(stringResource(R.string.threads_list), 20, Modifier.weight(1f), weight = FontWeight.Bold, lines = 2)
            ConversationCount(cards.size, null)
        }
        Label(stringResource(R.string.threads_info), 14, Modifier.padding(start = 18.dp, end = 18.dp, bottom = 14.dp),
            color = Ink.muted, lines = 3)
        model.problem?.let { Label(stringResource(it), 14, Modifier.padding(12.dp), Ink.problem(it), lines = 4) }
        Divider()
        LazyColumn(Modifier.fillMaxSize(), state = list) {
            itemsIndexed(cards, key = { _, letter -> letter.id }) { index, letter ->
                val here = letter.id == current?.id
                Row(Modifier.fillMaxWidth().background(if (here) Ink.top else Ink.paper)
                    .semantics { selected = here }.clickable(enabled = !model.editing, role = Role.Button) { open(letter) }
                    .padding(horizontal = 16.dp, vertical = 13.dp),
                    horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    Avatar(letter, allowLogo = false)
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            Label(letter.sender.ifBlank { stringResource(R.string.no_sender) }, 16, Modifier.weight(1f),
                                weight = if (letter.seen) FontWeight.Medium else FontWeight.Bold)
                            AttachmentCount(letter.attachmentCount)
                            if (letter.important) Icon(Glyph.Star, Ink.link, 16, true)
                            Label(sentAt(letter.date), 12, color = Ink.muted)
                        }
                        Label(letter.subject.ifBlank { stringResource(R.string.no_subject) }, 15,
                            weight = if (letter.seen) FontWeight.Normal else FontWeight.SemiBold)
                        if (letter.body.isNotBlank()) Label(letter.body.trim(), 14, color = Ink.muted)
                        Row(verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            Label((index + 1).toString(), 12, color = Ink.muted)
                            Label(displayFolder(letter.localFolder), 13, Modifier.weight(1f, fill = false), color = Ink.link)
                            if (here) Label(stringResource(R.string.threads_active), 13, color = Ink.link)
                            else parents[letter.parentID]?.takeIf { it != index }?.let {
                                Label(stringResource(R.string.threads_reply, it + 1), 12, color = Ink.muted)
                            }
                        }
                    }
                }
                Divider(74)
            }
        }
    }
}
