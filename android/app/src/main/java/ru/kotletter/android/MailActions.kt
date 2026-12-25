package ru.kotletter.android

import androidx.compose.runtime.*
import bridge.Mailbox
import org.json.JSONArray

internal const val TRASH = "Корзина"

internal enum class BatchKind { MOVE, SEEN, IMPORTANT, CANCEL }

internal data class Batch(
    val account: String, val folder: String, val ids: Set<Long>, val kind: BatchKind,
    val target: String = "", val enabled: Boolean = false, val subject: String = "",
) {
    fun applyTo(box: Mailbox) {
        val payload = JSONArray(ids.toList()).toString().encodeToByteArray()
        when (kind) {
            BatchKind.MOVE -> box.batchMove(folder, target, payload)
            BatchKind.SEEN -> box.batchSeen(folder, payload, enabled)
            BatchKind.IMPORTANT -> box.batchImportant(folder, payload, enabled)
            BatchKind.CANCEL -> box.cancelMoves(folder, payload)
        }
    }
}

// An explicit set of mail IDs, never a search/filter that may expand while
// confirmation is on screen. The bridge checks every ID and source again.
internal class MailActions(private val model: InboxModel) {
    var selection by mutableStateOf<Map<Long, Letter>>(emptyMap())
        private set
    var prompt by mutableStateOf<Batch?>(null)
        private set
    val selecting get() = selection.isNotEmpty()
    val selected get() = selection.values.toList()

    fun clear() {
        selection = emptyMap()
        dismiss()
    }

    fun dismiss() { prompt = null }

    fun toggle(letter: Letter) {
        if (model.editing || letter.pendingMove.isNotBlank()) return
        selection = if (letter.id in selection) selection - letter.id else selection + (letter.id to letter)
    }

    fun selectLoaded(rows: List<Letter>) {
        selection = rows.filter { it.pendingMove.isEmpty() }.associateBy { it.id }
    }

    private fun batch(rows: List<Letter>, kind: BatchKind, target: String = "", value: Boolean = false): Batch? {
        val id = model.account?.id ?: return null
        val folder = model.actionFolder
        if (rows.isEmpty() || model.editing || folder == DRAFTS) return null
        // In a list the preview can be an answer from Sent. Act only on the
        // matched IDs in this folder. A reader action targets one open card.
        val ids = if (model.opened != null) setOf(rows.singleOrNull()?.id ?: return null)
            else rows.flatMapTo(linkedSetOf()) { it.members }
        return Batch(id, folder, ids, kind, target, value,
            rows.singleOrNull()?.subject.orEmpty())
    }

    fun pickTarget(rows: List<Letter>) { prompt = batch(rows, BatchKind.MOVE) }
    fun trash(rows: List<Letter>) { prompt = batch(rows, BatchKind.MOVE, TRASH) }
    fun cancel(letter: Letter) { prompt = batch(listOf(letter), BatchKind.CANCEL, letter.pendingMove) }
    fun destination(path: String) { prompt = prompt?.copy(target = path) }
    fun mark(rows: List<Letter>, seen: Boolean) {
        batch(rows, BatchKind.SEEN, value = seen)?.let { model.perform(it) }
    }
    fun important(rows: List<Letter>, flag: Boolean) {
        batch(rows, BatchKind.IMPORTANT, value = flag)?.let { model.perform(it) }
    }
    fun confirm(senders: List<String>, history: Boolean) {
        val approved = prompt ?: return
        dismiss()
        model.perform(approved, senders, history)
    }
}
