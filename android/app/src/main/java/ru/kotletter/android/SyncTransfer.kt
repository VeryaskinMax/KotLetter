package ru.kotletter.android

internal data class Transfer(
    val id: String,
    val large: Boolean = false,
    val running: Boolean = true,
    val stopping: Boolean = false,
    val initial: Boolean = false,
    val progress: SyncProgress? = null,
    val snapshot: InboxSnapshot? = null,
    val error: Int? = null,
    val profileTitle: String? = null,
)

internal data class InboxSnapshot(
    val loaded: Int, val server: Int, val skipped: Int, val headers: Int,
    val folders: List<FolderSnapshot>, val pendingFlags: Int, val pendingMoves: Int,
)

internal data class SyncProgress(
    val running: Boolean, val success: Boolean, val processed: Int,
    val loaded: Int, val server: Int, val elapsedMs: Long, val downloadMs: Long,
    val folder: String, val diagnostic: String, val checkingFolder: String,
    val interrupted: Boolean, val reconnecting: Boolean,
    val gmailCheck: GmailCheck?, val gmailUncached: Boolean,
    val moves: MoveProgress?,
)

internal data class MoveProgress(val moved: Int, val total: Int, val updated: Int, val updateTotal: Int, val ms: Long)

// Build every part of the notification from one live snapshot. Transfer
// history stays in BackgroundSync for diagnostics, including finished runs.
internal class InitialDownloads(transfers: Collection<Transfer>) {
    val active = transfers.filter { it.initial && it.running }
    val titles = active.associate { it.id to it.profileTitle }
    private val samples = active.mapNotNull { it.countedProgress() }
    val known = samples.size == active.size
    val total = samples.sumOf { it.server.toLong() }
    val loaded = samples.sumOf { it.loaded.toLong() }.coerceAtMost(total)
    val percent = if (known && total > 0) (100 * loaded / total).toInt() else null
}

internal fun Transfer.countedProgress() = progress?.takeIf { it.server >= 0 && it.loaded >= 0 }
