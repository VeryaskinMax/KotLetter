package ru.kotletter.android

import androidx.compose.runtime.*
import bridge.Bridge
import kotlinx.coroutines.*
import org.json.JSONObject

internal data class SearchHit(
    val account: Account, val folder: String,
    val letter: Letter?, val draft: DraftRow?,
) {
    init { require((letter == null) != (draft == null) && folder.isNotBlank()) }
    val key = account.id + (letter?.let { "/mail/${it.id}" } ?: "/draft/${draft!!.key}")
    val date = letter?.date ?: draft!!.date
}

private const val MAX_SEARCH_BATCH = 100
private val searchIO = Dispatchers.IO.limitedParallelism(2)

private data class Source(
    val account: Account, val slice: SearchSlice<SearchHit> = SearchSlice(), val failed: Boolean = false,
) {
    suspend fun fill(files: String, request: SearchRequest, size: Int): Source {
        if (failed || slice.rows.isNotEmpty() || !slice.more) return this
        return try {
            withContext(searchIO) {
                val search = Bridge.newMailSearch(files, account.id)
                val raw = suspendCancellableCoroutine<ByteArray> { continuation ->
                    // A superseded query must also interrupt sqlite3_step inside Go.
                    continuation.invokeOnCancellation { search.cancel() }
                    continuation.resumeWith(runCatching { search.run(request.encode(slice.fetched, minOf(size, MAX_SEARCH_BATCH))) })
                }
                val result = JSONObject(raw.decodeToString())
                val items = result.getJSONArray("items")
                val hits = List(items.length()) { index ->
                    val item = items.getJSONObject(index)
                    SearchHit(account, item.getString("folder"),
                        item.optJSONObject("letter")?.letter(), item.optJSONObject("draft")?.let(::DraftRow))
                }
                copy(slice = slice.append(hits, result.getInt("total")))
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // A failed database is not an empty mailbox. Other sources remain usable.
            copy(failed = true, slice = slice.copy(total = slice.fetched))
        }
    }
}

private data class Results(
    val sources: List<Source>, val hits: List<SearchHit> = emptyList(),
) {
    val more get() = sources.any { it.slice.more || it.slice.rows.isNotEmpty() }
    suspend fun next(files: String, request: SearchRequest, size: Int): Results = coroutineScope {
        val pages = sources.map { async { it.fill(files, request, size) } }.awaitAll()
        val (added, rest) = mergePage(pages.map { it.slice }, size) { it.date }
        val updated = pages.mapIndexed { i, p -> p.copy(slice = rest[i]) }
        // A simultaneous sync can shift an offset. Do not render duplicate keys.
        Results(updated, (hits + added).distinctBy { it.key })
    }
}

// Owned by InboxModel. Neither the query nor previews go into SavedState or
// preferences. Opening the reader or draft editor leaves this instance alive.
internal class MailSearch(
    private val model: InboxModel, private val files: String, private val jobs: CoroutineScope,
) {
    var active by mutableStateOf(false)
        private set
    var scope by mutableStateOf(SearchScope.PROFILE)
        private set
    var query by mutableStateOf("")
        private set
    var filters by mutableStateOf(SearchFilters())
        private set
    var loading by mutableStateOf(false)
        private set
    var revision by mutableIntStateOf(0)
        private set
    var autofocus = false
    var folder by mutableStateOf(INBOX)
        private set
    private var owner = ""
    private var originalFilter = Filter.ALL
    private var inheritUnread = false
    private var results by mutableStateOf<Results?>(null)
    private var job: Job? = null
    private var request: SearchRequest? = null
    val empty get() = query.isBlank() && filters.count == 0
    val rows get() = results?.hits.orEmpty()
    val total get() = results?.sources.orEmpty().sumOf { it.slice.total.coerceAtLeast(0) }
    val more get() = results?.more == true
    val failures get() = results?.sources.orEmpty().filter { it.failed }.map { it.account.title }

    fun start() {
        model.actions.clear()
        active = true
        autofocus = true
        scope = SearchScope.PROFILE
        rememberLocation()
        filters = SearchFilters(important = originalFilter == Filter.IMPORTANT)
        restart()
    }

    // The reader and its actions need the folder of the hit. Keep the source
    // folder for a later scope change and for returning to the initial list.
    fun rememberLocation() {
        owner = model.account?.id.orEmpty()
        folder = model.folder
        originalFilter = model.filter
        inheritUnread = originalFilter == Filter.UNREAD
    }

    fun close() {
        finish()
        if (owner != model.account?.id) return
        model.selectFolder(folder)
        if (model.folder == folder && model.filter != originalFilter) model.select(originalFilter)
    }

    fun finish() {
        if (!active) return
        job?.cancel()
        request = null
        active = false
        results = null
        loading = false
        query = ""
        filters = SearchFilters()
        model.actions.clear()
    }

    fun text(value: String) {
        if (query == value) return
        query = value
        restart(debounce = true)
    }

    fun area(value: SearchScope) {
        if (value == scope) return
        scope = value
        if (inheritUnread) filters = filters.copy(unread = value == SearchScope.FOLDER)
        restart()
    }

    fun filter(value: SearchFilters) {
        if (value == filters) return
        if (filters.unread != value.unread) inheritUnread = false
        filters = value
        restart()
    }

    private fun restart(debounce: Boolean = false) {
        model.actions.clear()
        revision++
        job?.cancel()
        results = null
        loading = false
        request = null
        if (active && !empty) load(fresh = true, debounce = debounce)
    }

    fun retry() = restart()

    fun changed(id: String) {
        if (!active || empty || (scope != SearchScope.ALL && model.account?.id != id)) return
        // Don't restart an in-flight full text scan on every progress event.
        if (loading) {
            dirty = true
            return
        }
        load(fresh = true, debounce = true)
    }

    private var dirty = false

    fun next() {
        if (active && !loading && more && !empty) load(fresh = false)
    }

    private fun load(fresh: Boolean, debounce: Boolean = false) {
        val account = model.account ?: return
        val owners = if (scope == SearchScope.ALL) model.profiles else listOf(account)
        val filter = if (fresh) SearchRequest(query, filters, if (scope == SearchScope.FOLDER) folder else "",
            group = model.grouped && folder != DRAFTS)
            else request ?: return
        val initial = if (fresh) Results(owners.map { Source(it) }) else results ?: return
        val size = model.pageSize
        val retained = if (fresh) maxOf(size, rows.size) else rows.size + size
        request = filter
        loading = true
        dirty = false
        job = jobs.launch {
            if (debounce) delay(260)
            var page = initial.next(files, filter, size)
            while (page.more && page.hits.size < retained) page = page.next(files, filter, minOf(size, retained - page.hits.size))
            ensureActive()
            results = page
            loading = false
            if (dirty) changed(account.id)
        }
    }
}
