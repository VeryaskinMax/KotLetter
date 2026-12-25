package ru.kotletter.android

// null reserves all profiles. An empty selection only writes preferences
// or deferred sign-ins. Queued transfers cannot start during the commit.
internal fun canConfigureProfiles(targets: Set<String>?, active: Set<String>, pending: Boolean): Boolean =
    if (targets == null) active.isEmpty() && !pending else targets.none { it in active }

// One place per profile. Manual requests run in tap order, followed by
// automatic checks in arrival order and the remaining scheduled profiles.
internal data class SyncQueue(
    private val requests: Map<String, Request> = emptyMap(),
    val limit: Int = DEFAULT_LIMIT,
) {
    internal data class Request(val manual: Boolean, val regular: Boolean, val pageOnly: Boolean)

    fun atCapacity(activeCount: Int) = limit != ALL && activeCount >= limit

    fun next(active: Set<String>, scheduled: Collection<String> = emptyList()): String? {
        if (atCapacity(active.size)) return null
        return requests.entries.firstOrNull { it.value.manual && it.key !in active }?.key
            ?: requests.keys.firstOrNull { it !in active }
            ?: scheduled.firstOrNull { it !in active }
    }

    fun waiting(id: String?): Boolean = requests[id]?.manual == true
    fun pageOnly(id: String?): Boolean = requests[id]?.pageOnly == true

    fun enqueue(id: String, manual: Boolean, large: Boolean = false, pageOnly: Boolean = false): SyncQueue {
        val previous = requests[id]
        val request = Request(manual || previous?.manual == true, !large || previous?.regular == true,
            pageOnly && previous?.pageOnly != false)
        if (request == previous) return this
        // Upgrade at the time of the tap, behind earlier manual requests.
        val ordered = if (manual && previous?.manual == false) requests - id else requests
        return copy(requests = ordered + (id to request))
    }

    // A large-body download does not check for new mail. Preserve a regular
    // check requested for the same profile until it actually starts.
    fun started(id: String, large: Boolean): SyncQueue =
        if (large && requests[id]?.regular == true) this else remove(id)

    fun remove(id: String?): SyncQueue = copy(requests = if (id == null) emptyMap() else requests - id)

    companion object {
        const val DEFAULT_LIMIT = 2
        const val ALL = 0

        // Only the explicit “All” option may remove the limit.
        fun parseLimit(input: String): Int? = input.takeIf { it.all(Char::isDigit) }
            ?.toIntOrNull()?.takeIf { it > 0 }
    }
}
