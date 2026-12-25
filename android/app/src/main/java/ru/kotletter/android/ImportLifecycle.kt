package ru.kotletter.android

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

// Only a receipt survives the screen. Never keep the packet, codes, passwords or
// VerifiedImport objects in a UI state, SavedStateHandle or Bundle.
internal class ImportedProfile(val id: String, val address: String, val fresh: Boolean, val ready: Boolean)

internal sealed interface ImportStatus {
    object Idle : ImportStatus
    object Saving : ImportStatus
    object Failed : ImportStatus
    class Interrupted(val expired: Boolean) : ImportStatus
    class Saved(val profiles: List<ImportedProfile>, val deferred: List<String>, val warning: Boolean) : ImportStatus
}

// All transitions run on Main. The write is serialized on profileIO. The
// configuration reservation covers both the transaction and its live effects.
internal class ImportLifecycle(
    private val owner: CoroutineScope,
    private val io: CoroutineDispatcher,
    private val reserve: (Set<String>) -> Boolean,
    private val release: () -> Unit,
    private val reload: () -> Unit,
    private val credentialsChanged: (String) -> Unit,
    private val notifications: (String, Boolean) -> Unit,
    private val updateInterval: () -> Unit,
) {
    private val current = MutableStateFlow<ImportStatus>(ImportStatus.Idle)
    val status = current.asStateFlow()

    fun interrupt(expired: Boolean = false) {
        if (current.value == ImportStatus.Idle) current.value = ImportStatus.Interrupted(expired)
    }

    fun reset() {
        if (current.value != ImportStatus.Saving) current.value = ImportStatus.Idle
    }

    fun save(profiles: List<ImportedProfile>, deferred: List<String>, alerts: Map<String, Boolean?>,
        write: () -> Unit): Boolean {
        if (current.value != ImportStatus.Idle || !reserve(profiles.mapTo(mutableSetOf()) { it.id })) return false
        current.value = ImportStatus.Saving
        // Enter before the first suspension. Protect the return from IO too:
        // cancelling the preview must never skip live policy updates after commit.
        owner.launch(start = CoroutineStart.UNDISPATCHED) {
            withContext(NonCancellable) {
                try {
                    withContext(io) { write() }
                    // A completed transaction cannot be retried as a failed save.
                    // Continue applying independent changes if a system service fails.
                    var warning = false
                    fun refresh(block: () -> Unit) {
                        try { block() } catch (_: Exception) { warning = true }
                    }
                    refresh(reload)
                    for (profile in profiles) {
                        refresh { credentialsChanged(profile.id) }
                        alerts[profile.id]?.let { enabled -> refresh { notifications(profile.id, enabled) } }
                    }
                    refresh(updateInterval)
                    current.value = ImportStatus.Saved(profiles, deferred, warning)
                } catch (_: Exception) {
                    current.value = ImportStatus.Failed
                } finally {
                    release()
                }
            }
        }
        return true
    }
}
