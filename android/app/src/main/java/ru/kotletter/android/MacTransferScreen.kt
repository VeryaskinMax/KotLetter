package ru.kotletter.android

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import bridge.Bridge
import bridge.Pairing
import kotlinx.coroutines.*
import java.net.Inet4Address

internal enum class MacTransferAction { SCAN, RESUME }

@Composable
private fun WaitingProfiles(addresses: List<String>) {
    Label(stringResource(R.string.mac_pending, addresses.size), 17, weight = FontWeight.Bold, lines = 3)
    addresses.forEach { ImportNote(it) }
    ImportNote(stringResource(R.string.mac_saved_hint))
}

@Composable
internal fun rememberWaitingProfiles(): List<WaitingMailbox>? {
    val context = LocalContext.current.applicationContext
    // Re-read on entry so a completed or discarded profile cannot linger.
    // Keep only identifiers here, without rules, signature or login secrets.
    val addresses by produceState<List<WaitingMailbox>?>(null, context) {
        try {
            value = withContext(profileIO) {
                AccountStore(context).waitingForLogin().map(::WaitingMailbox)
            }
        } catch (e: CancellationException) { throw e }
        catch (_: Exception) {
            // Opening the transfer screen retries the read and shows storage errors.
            value = emptyList()
        }
    }
    return addresses
}

@Composable
internal fun TransferEntry(open: (MacTransferAction) -> Unit) {
    var revision by remember { mutableIntStateOf(0) }
    val pending = key(revision) { rememberWaitingProfiles() } ?: return
    if (pending.isNotEmpty()) {
        var discarding by remember(pending) { mutableStateOf(false) }
        if (discarding) DiscardSetup(pending, close = { discarding = false }, removed = {
            discarding = false
            revision++
        })
        Card {
            WaitingProfiles(pending.map { it.address })
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Box(Modifier.weight(1f)) {
                    ImportLink(R.string.mac_continue) { open(MacTransferAction.RESUME) }
                }
                Box(Modifier.weight(1f)) {
                    SignOutButton(R.string.transfer_cancel_setup) { discarding = true }
                }
            }
        }
    }
    Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { open(MacTransferAction.SCAN) }
        .heightIn(min = 58.dp).padding(horizontal = 21.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(18.dp)) {
        Icon(Glyph.QR, Ink.link, 23)
        Label(stringResource(R.string.scanner_title), 17, Modifier.weight(1f), weight = FontWeight.Medium, lines = 2)
        Icon(Glyph.Forward, Ink.muted, 18)
    }
}

@Composable
private fun DiscardSetup(pending: List<WaitingMailbox>, close: () -> Unit, removed: () -> Unit) {
    val selected = remember { mutableStateListOf<Int>() }
    val context = LocalContext.current.applicationContext
    val scope = rememberCoroutineScope()
    var saving by remember { mutableStateOf(false) }
    var failed by remember { mutableStateOf(false) }
    WriteDialog(R.string.transfer_cancel_setup, { if (!saving) close() }) {
        ImportNote(stringResource(R.string.transfer_cancel_help))
        if (pending.size > 1 && !saving) {
            val all = selected.size == pending.size
            ImportLink(if (all) R.string.ops_clear else R.string.folders_all) {
                selected.clear()
                if (!all) selected.addAll(pending.indices.toList())
            }
        }
        pending.forEachIndexed { index, box ->
            ImportCheck(box.address, index in selected, !saving) {
                if (it) selected.add(index) else selected.remove(index)
            }
            if (pending.count { it.address == box.address } > 1) {
                ImportNote("${box.host}:${box.port} · ${box.login}")
            }
        }
        if (failed) ImportNote(stringResource(R.string.storage_failure), true)
        if (saving) ImportNote(stringResource(R.string.mac_saving))
        else if (selected.isNotEmpty()) SignOutButton(R.string.transfer_discard_selected) {
            if (saving) return@SignOutButton
            val indices = selected.toSet()
            saving = true
            scope.launch {
                try {
                    withContext(profileIO) { AccountStore(context).discardWaiting(pending, indices) }
                    removed()
                } catch (e: CancellationException) { throw e }
                catch (_: Exception) { failed = true; saving = false }
            }
        }
    }
}

private fun Context.localPrefix(): String {
    val manager = getSystemService(ConnectivityManager::class.java)
    val network = manager.activeNetwork ?: error("network")
    val caps = manager.getNetworkCapabilities(network) ?: error("network")
    if (caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) error("vpn")
    if (!caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_VPN) ||
        !(caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) ||
            caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))) error("network")
    val link = manager.getLinkProperties(network)?.linkAddresses?.firstOrNull {
        it.address is Inet4Address && it.address.isSiteLocalAddress
    } ?: error("network")
    return "${link.address.hostAddress}/${link.prefixLength}"
}

@Composable
internal fun ImportNote(text: String, error: Boolean = false) =
    Label(text, 14, color = if (error) Ink.error else Ink.muted, lines = Int.MAX_VALUE, height = 20)

@Composable
internal fun ImportLink(title: Int, action: () -> Unit) {
    Label(stringResource(title), 16, Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = action)
        .padding(vertical = 13.dp), color = Ink.link, lines = 3, weight = FontWeight.Medium)
}

private enum class Stage { LOADING, SCAN, CONNECT, CODE, RECEIVE, PREVIEW, ERROR }

@Composable
internal fun MacTransferScreen(model: InboxModel) {
    val status = model.transfer.status.collectAsState().value
    if (status == ImportStatus.Idle) {
        TransferSession(model)
        return
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(R.string.scanner_title, busy = status == ImportStatus.Saving) {
            if (status is ImportStatus.Saved) model.finishMacTransfer()
            else {
                model.macTransferAction = null
                model.transfer.reset()
            }
        }
        Divider()
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp)) {
            when (status) {
                ImportStatus.Idle -> Unit
                ImportStatus.Saving -> ImportNote(stringResource(R.string.mac_saving))
                is ImportStatus.Saved -> TransferReceipt(model, status)
                ImportStatus.Failed, is ImportStatus.Interrupted -> {
                    val resume = model.macTransferAction == MacTransferAction.RESUME
                    val message = when {
                        status == ImportStatus.Failed -> R.string.mac_failed
                        status is ImportStatus.Interrupted && status.expired -> R.string.import_preview_expired
                        resume -> R.string.transfer_setup_interrupted
                        else -> R.string.transfer_scan_interrupted
                    }
                    ImportNote(stringResource(message), status == ImportStatus.Failed)
                    PrimaryButton(stringResource(if (resume) R.string.mac_continue else R.string.mac_another)) {
                        model.transfer.reset()
                    }
                }
            }
        }
    }
}

@Composable
private fun TransferReceipt(model: InboxModel, status: ImportStatus.Saved) {
    val context = LocalContext.current.applicationContext
    Label(stringResource(R.string.mac_success), 22, weight = FontWeight.Bold, lines = 2)
    if (status.warning) ImportNote(stringResource(R.string.transfer_apply_warning), true)
    status.profiles.forEach { item ->
        ImportNote(item.address + " · " + stringResource(
            if (item.fresh) R.string.mac_added else R.string.mac_updated))
    }
    if (status.deferred.isNotEmpty()) WaitingProfiles(status.deferred)
    val ready = status.profiles.filter { it.ready }
    if (ready.isNotEmpty()) {
        ImportNote(stringResource(R.string.mac_download_note))
        val selected = remember { mutableStateListOf<String>().apply { addAll(ready.map { it.id }) } }
        ready.forEach { row ->
            ImportCheck(row.address, row.id in selected, true) {
                if (it) selected.add(row.id) else selected.remove(row.id)
            }
        }
        if (selected.isNotEmpty()) PrimaryButton(stringResource(R.string.mac_start)) {
            selected.forEach { BackgroundSync.start(context, it, manual = true) }
            model.finishMacTransfer()
        }
    }
    ImportLink(R.string.mac_done, model::finishMacTransfer)
}

@Composable
private fun TransferSession(model: InboxModel) {
    val context = LocalContext.current.applicationContext
    var stage by remember { mutableStateOf(Stage.LOADING) }
    var pending by remember { mutableStateOf(emptyList<MacProfile>()) }
    var registry by remember { mutableStateOf(emptyList<ImportMatch>()) }
    var pairing by remember { mutableStateOf<Pairing?>(null) }
    var scanned by remember { mutableStateOf("") }
    var code by remember { mutableStateOf("") }
    var data by remember { mutableStateOf<MacTransfer?>(null) }
    var failed by remember { mutableIntStateOf(R.string.mac_invalid) }
    val store = remember(context) { AccountStore(context) }
    val fixture = BuildConfig.DEBUG && BuildConfig.TRANSFER_FIXTURE
    fun cancel() {
        pairing?.cancel()
        pairing = null
        scanned = ""
        code = ""
    }
    fun close() {
        if (model.transfer.status.value != ImportStatus.Idle) return
        cancel()
        model.macTransferAction = null
    }
    DisposableEffect(Unit) {
        onDispose {
            // A lock or recreation removes the whole session. Keep an explanation
            // for the next screen, never the exchange or an uncommitted preview.
            if (model.macTransferAction != null && (scanned.isNotEmpty() || pairing != null ||
                stage == Stage.CONNECT || stage == Stage.PREVIEW)) model.transfer.interrupt()
            cancel()
            data = null
        }
    }
    androidx.activity.compose.BackHandler(enabled = stage != Stage.PREVIEW, onBack = ::close)
    LaunchedEffect(Unit) {
        try {
            withContext(profileIO) {
                val profiles = store.profiles()
                profiles.map { ImportMatch(checkNotNull(store.load(it.id))) } to store.waitingForLogin()
            }.let { (local, incomplete) -> registry = local; pending = incomplete }
            if (model.macTransferAction == MacTransferAction.RESUME && pending.isNotEmpty()) {
                data = MacTransfer(null, pending)
                stage = Stage.PREVIEW
            } else stage = Stage.SCAN
        } catch (e: CancellationException) { throw e }
        catch (_: Exception) { failed = R.string.storage_failure; stage = Stage.ERROR }
    }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        if (scanned.isEmpty() || stage != Stage.SCAN) return@rememberLauncherForActivityResult
        if (granted) stage = Stage.CONNECT
        else { scanned = ""; failed = R.string.mac_permission; stage = Stage.ERROR }
    }
    // A scan is never put into saved state or sent to a deep link handler.
    if (stage == Stage.SCAN) {
        TransferScanner(::close) { qr ->
            scanned = qr
            if (!fixture && Build.VERSION.SDK_INT >= 37 &&
                context.checkSelfPermission(Manifest.permission.ACCESS_LOCAL_NETWORK) != PackageManager.PERMISSION_GRANTED) {
                permission.launch(Manifest.permission.ACCESS_LOCAL_NETWORK)
            } else stage = Stage.CONNECT
        }
        return
    }
    LaunchedEffect(stage) {
        try {
            when (stage) {
                Stage.CONNECT -> {
                    val client = Bridge.newPairing()
                    pairing = client
                    val input = scanned
                    scanned = ""
                    code = withContext(Dispatchers.IO) {
                        if (!fixture) client.setNetwork(context.localPrefix())
                        client.connect(input, fixture)
                    }
                    stage = Stage.CODE
                }
                Stage.RECEIVE -> {
                    val client = checkNotNull(pairing)
                    data = withContext(Dispatchers.IO) {
                        val bytes = client.receive()
                        try { MacTransfer.decode(bytes) } finally { bytes.fill(0) }
                    }
                    code = ""
                    if (data?.passwordRefs.isNullOrEmpty()) cancel()
                    stage = Stage.PREVIEW
                }
                else -> Unit
            }
        } catch (e: CancellationException) { throw e }
        catch (e: Exception) {
            cancel()
            failed = when (e.message) {
                "vpn" -> R.string.mac_vpn
                "network" -> R.string.mac_network
                "expired", "cancelled" -> R.string.mac_expired
                "untrusted" -> R.string.mac_untrusted
                else -> R.string.mac_invalid
            }
            stage = Stage.ERROR
        }
    }
    if (stage == Stage.PREVIEW) {
        MacPreview(checkNotNull(data), registry, pending, pairing, ::cancel, ::close, expire = {
            cancel()
            model.transfer.interrupt(expired = true)
        }, lifecycle = model.transfer)
        return
    }
    Column(Modifier.fillMaxSize().statusBarsPadding()) {
        FolderHeader(R.string.scanner_title, back = ::close)
        Divider()
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp)) {
            when (stage) {
                Stage.CODE -> {
                    ProtectSensitiveContent()
                    Label(stringResource(R.string.mac_compare), 22, weight = FontWeight.Bold, lines = 3)
                    Card {
                        Label(code, 32, Modifier.align(Alignment.CenterHorizontally), color = Ink.link, weight = FontWeight.Bold)
                    }
                    ImportNote(stringResource(R.string.mac_safety))
                    PrimaryButton(stringResource(R.string.mac_confirm)) { stage = Stage.RECEIVE }
                    ImportLink(R.string.cancel, ::close)
                }
                Stage.ERROR -> {
                    ImportNote(stringResource(failed), error = true)
                    if (failed != R.string.storage_failure) {
                        PrimaryButton(stringResource(R.string.mac_another)) { stage = Stage.SCAN }
                    }
                }
                else -> {
                    ImportNote(stringResource(when (stage) {
                        Stage.CONNECT -> R.string.mac_connect
                        Stage.RECEIVE -> R.string.mac_wait
                        else -> R.string.loading
                    }))
                    ImportLink(R.string.cancel, ::close)
                }
            }
        }
    }
}
