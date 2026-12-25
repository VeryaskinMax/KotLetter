package ru.kotletter.android

import android.content.Intent
import android.os.Bundle
import android.os.SystemClock
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.launch
import kotlinx.coroutines.flow.first
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter

// Keep screenshots available on regular screens, including transfer help.
// A form can reveal more than one password at a time.
@Composable
internal fun ProtectSensitiveContent() {
    val activity = androidx.activity.compose.LocalActivity.current as? MainActivity ?: return
    DisposableEffect(activity) { onDispose(activity.appLock.protectScreen()) }
}

class MainActivity : ComponentActivity() {
    internal val appLock by lazy { AppLock(this) }

    private val model by lazy { ViewModelProvider(this)[InboxModel::class.java] }
    private val folderWatch by lazy { FolderWatchWindow(lifecycleScope, SystemClock::elapsedRealtime) }
    private var alert by mutableStateOf<MailRequest?>(null)

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        alert = intent.mailRequest(this)?.takeUnless { it.command == MailCommand.READ }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        if (alert == null) outState.putString("consumedMail", intent.action)
    }

    override fun onStart() {
        appLock.start()
        super.onStart()
        model.updates.check(manual = false)
        if (!BuildConfig.DEMO) folderWatch.show {
            applicationContext.watchFolder(model, folderWatch)
        }
    }

    override fun onPause() {
        appLock.cover()
        super.onPause()
    }

    override fun onResume() {
        appLock.start()
        super.onResume()
    }

    override fun onStop() {
        appLock.stop()
        if (!BuildConfig.DEMO) folderWatch.hide(
            !isFinishing && !isChangingConfigurations && model.screen == Screen.MAIL &&
                model.liveVisible && model.mode == SyncMode.ENABLED && !model.initialDownload
        )
        model.writer.flush()
        super.onStop()
    }

    override fun onDestroy() {
        appLock.destroy()
        super.onDestroy()
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        appLock.secureWindows()
        if (intent.action != savedInstanceState?.getString("consumedMail")) {
            alert = intent.mailRequest(this)?.takeUnless { it.command == MailCommand.READ }
        }
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.STARTED) { watchMail(model) }
        }
        if (android.os.Build.VERSION.SDK_INT >= 33 && !BuildConfig.DEMO) setRecentsScreenshotEnabled(false)
        enableEdgeToEdge()
        setContent {
            SettingsTheme(window, model.deviceSettings) {
                Box(Modifier.fillMaxSize().background(Ink.paper), contentAlignment = Alignment.TopCenter) {
                    Box(
                        Modifier.widthIn(max = 720.dp).fillMaxSize().windowInsetsPadding(
                            WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom)
                        )
                    ) {
                        val settings = LocalSettings.current
                        val locked = appLock.locked
                        // A notification may already be waiting to open a message.
                        // Gate the first frame after unlock on the current privacy
                        // settings. An active transaction owns its own reload.
                        var ready by remember(locked, model.screen == Screen.STARTING) { mutableStateOf(BuildConfig.DEMO) }
                        LaunchedEffect(model.screen, locked) {
                            if (!locked && !BuildConfig.DEMO && model.screen != Screen.STARTING) {
                                if (model.transfer.status.value != ImportStatus.Saving) settings.reload()
                                ready = true
                            }
                        }
                        // Keep saved navigation and document launchers across a lock,
                        // but remove every mail UI (including separate windows).
                        val state = rememberSaveableStateHolder()
                        if (locked) UnlockScreen(appLock)
                        else if (!ready) Notice(R.string.loading)
                        else state.SaveableStateProvider("mail") {
                            if (model.macTransferAction != null && !BuildConfig.DEMO) MacTransferScreen(model)
                            else when (model.screen) {
                                Screen.STARTING -> Notice(R.string.loading)
                                Screen.LOCKED -> AccountSettings(model) {}
                                Screen.SIGN_IN -> SignIn(model)
                                Screen.MAIL -> if (model.mapping != null) FolderMappingScreen(model)
                                    else CompositionLocalProvider(LocalFolderNames provides model.account?.folderNames.orEmpty()) {
                                        MailScreen(model, alert) { alert = null }
                                    }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MailScreen(model: InboxModel, alert: MailRequest?, consumed: () -> Unit) {
    var searching by rememberSaveable { mutableStateOf(false) }
    var showDemo by rememberSaveable { mutableStateOf(false) }
    var settings by rememberSaveable { mutableStateOf(false) }
    var pickingFolder by rememberSaveable { mutableStateOf(false) }
    val menu = remember(model.profiles.map { it.id }) { FolderMenuState(model.account?.id) }
    var showSync by rememberSaveable { mutableStateOf(false) }
    val opened = model.opened
    val inbox = model.inbox
    val context = LocalContext.current
    LaunchedEffect(alert) {
        val request = alert ?: return@LaunchedEffect
        // Never close an editor or a confirmation dialog to follow a notification.
        if (settings || model.writer.current != null || model.writer.configure || model.writer.selected != null ||
            model.actions.prompt != null || model.folderTask != null || model.cleanup != null || model.checkingFolders) {
            Toast.makeText(context, R.string.mail_alert_finish, Toast.LENGTH_LONG).show()
            consumed()
            return@LaunchedEffect
        }
        if (model.follow(request)) {
            model.find.finish()
            searching = false
            pickingFolder = false
            showSync = false
        }
        consumed()
    }
    // Reset only when the new rows arrive. Otherwise LazyColumn can keep the
    // previous filter's first visible message as its anchor in the new list.
    val listState = key(model.account?.id, model.folder, inbox?.filter, inbox?.query, inbox?.grouped, inbox?.pageSize) { rememberLazyListState() }
    val searchState = key(model.find.revision) { rememberLazyListState() }
    LaunchedEffect(listState) {
        snapshotFlow { listState.firstVisibleItemIndex }.collect { model.liveOffset = it }
    }
    SideEffect { model.liveVisible = !settings && !showSync && model.writer.current == null }
    val first = inbox?.letters?.firstOrNull()
    val firstId = first?.id
    var previousTop by remember(listState) { mutableStateOf(first) }
    var newAbove by remember(listState) { mutableStateOf(false) }
    // With stable keys Compose keeps the old first row anchored even at the
    // very top, hiding a new delivery above it. Sample before the next layout.
    val atTop = remember(listState, firstId) {
        listState.firstVisibleItemIndex == 0
    }
    LaunchedEffect(listState, firstId) {
        val prior = previousTop
        previousTop = first
        if (first == null) newAbove = false
        else if (atTop && !listState.isScrollInProgress) listState.requestScrollToItem(0)
        else if (prior != null && first.date >= prior.date && !BuildConfig.DEMO) newAbove = true
    }
    LaunchedEffect(listState, newAbove) {
        if (newAbove) {
            snapshotFlow { listState.firstVisibleItemIndex == 0 && !listState.isScrollInProgress }.first { it }
            newAbove = false
        }
    }
    fun endSearch() {
        searching = false
        model.search("")
    }
    BackHandler(enabled = searching && opened == null) { endSearch() }
    if (model.writer.current != null) {
        EditorScreen(model.writer)
        return
    }
    if (model.writer.configure) {
        model.account?.let { OutgoingSettings(it, model.writer::settingsClosed) }
        return
    }
    if (!BuildConfig.DEMO) {
        WriterDialogs(model.writer)
        ActionDialogs(model)
    }
    if (showSync) {
        SyncDetails(model) { showSync = false }
        return
    }
    if (pickingFolder) {
        FolderPicker(model, menu) { pickingFolder = false }
        return
    }
    if (settings) {
        AccountSettings(model) { settings = false }
        return
    }
    if (opened != null) {
        key(opened.id) { Reader(opened, model) }
        return
    }
    if (model.conversation.isNotEmpty()) {
        ConversationScreen(model, null, model::back, model::openMember)
        return
    }
    if (model.find.active) {
        SearchScreen(model, searchState)
        return
    }

    val backToFolder = !searching && !model.actions.selecting && !model.writer.selectingDrafts && model.canGoBackFolder
    BackHandler(enabled = backToFolder, onBack = model::backFolder)
    // ActionRow consumes its own horizontal drags first. Empty space and
    // drafts can use the same back gesture as the plain-text reader.
    val swipe = if (!backToFolder) Modifier else Modifier.pointerInput(model.account?.id, model.folder) {
        var distance = 0f
        detectHorizontalDragGestures(
            onDragStart = { distance = 0f },
            onDragEnd = { if (distance < -88.dp.toPx()) model.backFolder() },
        ) { change, delta -> change.consume(); distance += delta }
    }
    Box(Modifier.fillMaxSize().then(swipe)) {
        InboxContent(model, inbox, searching, ::endSearch,
            { if (BuildConfig.DEMO) searching = true else model.find.start() }, { settings = true },
            { showDemo = true }, { pickingFolder = true }, { showSync = true }, listState)
        if (!BuildConfig.DEMO && !searching && !model.actions.selecting && !model.writer.selectingDrafts) {
            if (newAbove) {
                val jobs = rememberCoroutineScope()
                Label(stringResource(R.string.new_above), 15,
                    Modifier.align(Alignment.BottomStart).padding(18.dp).clip(CircleShape)
                        .background(Ink.top).clickable(role = Role.Button) {
                            jobs.launch { listState.scrollToItem(0) }
                        }.padding(horizontal = 16.dp, vertical = 15.dp),
                    color = Ink.link, weight = FontWeight.SemiBold)
            }
            ComposeButton(Modifier.align(Alignment.BottomEnd).padding(18.dp), model.writer)
        }
    }
    if (showDemo) DemoInfo { showDemo = false }
}

@Composable
private fun InboxContent(
    model: InboxModel, inbox: Inbox?, searching: Boolean, endSearch: () -> Unit,
    search: () -> Unit, settings: () -> Unit, demo: () -> Unit, folders: () -> Unit,
    details: () -> Unit, listState: androidx.compose.foundation.lazy.LazyListState,
) {
    Column(Modifier.fillMaxSize()) {
        Column(
            Modifier.fillMaxWidth().background(Brush.verticalGradient(listOf(Ink.top, Ink.paper)))
                .statusBarsPadding()
        ) {
            if (model.actions.selecting) {
                SelectionBar(model)
            } else if (searching) {
                SearchBar(model.query, model::search, endSearch)
            } else {
                Row(Modifier.fillMaxWidth().padding(horizontal = 4.dp).heightIn(min = 56.dp),
                    verticalAlignment = Alignment.CenterVertically) {
                    if (!BuildConfig.DEMO) Action(Glyph.Menu, R.string.folders, Ink.link, onClick = folders)
                    val syncLabel = stringResource(R.string.sync_details)
                    Column(Modifier.weight(1f).heightIn(min = 48.dp)
                        .then(if (BuildConfig.DEMO) Modifier.clickable(onClick = demo)
                            else Modifier.clickable(role = Role.Button, onClickLabel = syncLabel, onClick = details))
                        .padding(start = if (BuildConfig.DEMO) 12.dp else 2.dp),
                        verticalArrangement = Arrangement.Center) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Label(displayFolder(model.folder), 19, Modifier.weight(1f, fill = false),
                                weight = FontWeight.Bold, spacing = -0.3f)
                            if (inbox != null && inbox.unread > 0) {
                                val count = stringResource(R.string.unread_count, inbox.unread)
                                Spacer(Modifier.width(6.dp))
                                Label(inbox.unread.toString(), 12, Modifier.background(Ink.blue, CircleShape)
                                    .clearAndSetSemantics { contentDescription = count }
                                    .padding(horizontal = 6.dp, vertical = 1.dp), Color.White, FontWeight.Bold)
                            }
                        }
                        if (BuildConfig.DEMO) Label(stringResource(R.string.demo), 12, color = Ink.link)
                        else model.account?.let {
                            Label(it.title, 12, Modifier.semantics { contentDescription = syncLabel }, Ink.muted)
                        }
                    }
                    if (!BuildConfig.DEMO) {
                        if (model.canRefresh) Action(Glyph.Refresh, R.string.sync_now, onClick = model::refreshManually)
                        else Action(Glyph.Refresh, if (model.syncing) R.string.sync_active else R.string.sync_details,
                            Ink.link, onClick = details)
                    }
                    Action(Glyph.Search, R.string.search, onClick = search)
                    if (!BuildConfig.DEMO) Box {
                        val available = model.updates.release != null
                        Action(Glyph.Gear, if (available) R.string.settings_update_available
                            else R.string.account_settings, onClick = settings)
                        if (available) Box(Modifier.align(Alignment.TopEnd).padding(6.dp)
                            .size(9.dp).background(Ink.blue, CircleShape))
                    }
                }
            }
            if (model.folder != DRAFTS && !model.actions.selecting) FilterBar(model.filter, model::select)
        }
        if (!BuildConfig.DEMO && (!searching || model.syncing || model.waitingForSync)) {
            SyncStrip(model, details)
        }
        if (!model.syncing) model.problem?.let {
            Label(stringResource(it), 14, Modifier.padding(horizontal = 18.dp, vertical = 10.dp),
                color = Ink.problem(it), lines = Int.MAX_VALUE)
        }
        Divider()
        if (!BuildConfig.DEMO) SubmissionBanner(model.writer)
        when {
            model.folder == DRAFTS -> DraftRows(model.writer)
            model.failed -> Notice(R.string.failure, R.string.retry) { model.reload() }
            inbox == null -> Notice(R.string.loading)
            inbox.letters.isEmpty() -> {
                val title = when {
                    model.query.isNotBlank() -> R.string.no_results
                    model.filter == Filter.UNREAD -> R.string.no_unread
                    model.filter == Filter.IMPORTANT -> R.string.no_important
                    else -> R.string.no_mail
                }
                Notice(title, R.string.show_all) {
                    endSearch()
                    model.select(Filter.ALL)
                }
            }
            else -> {
                val hasMore = !BuildConfig.DEMO && inbox.hasMore(model.committed) &&
                    inbox.folder == model.folder && inbox.filter == model.filter && inbox.query == model.query
                if (hasMore && !model.loadingNext && !model.pageFailed) {
                    val count = inbox.letters.size
                    LaunchedEffect(listState, count) {
                        // Wait for this page to be laid out. A refresh can replace
                        // a long list while the old visible indices are still high.
                        snapshotFlow {
                            val layout = listState.layoutInfo
                            val last = layout.visibleItemsInfo.lastOrNull()?.index ?: -1
                            layout.totalItemsCount == count && last >= maxOf(0, count - minOf(10, inbox.pageSize / 4))
                        }.first { it }
                        model.loadNextPage()
                    }
                }
                LazyColumn(state = listState, modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(bottom = if (BuildConfig.DEMO) 0.dp else 88.dp)) {
                    items(inbox.letters, key = { it.id }) { letter ->
                        ActionRow(model, letter)
                        Divider(start = 78)
                    }
                    if (hasMore && model.pageFailed) {
                        item { Notice(R.string.failure, R.string.retry, model::loadNextPage) }
                    } else if (hasMore && model.loadingNext) {
                        item { Notice(R.string.loading) }
                    }
                }
            }
        }
    }
}

@Composable
private fun FilterBar(selected: Filter, select: (Filter) -> Unit) {
    Row(
        Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).selectableGroup()
            .padding(horizontal = 12.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Filter.entries.forEach { filter ->
            val active = selected == filter
            val color = if (active) Color.White else Ink.primary
            val icon = when (filter) {
                Filter.ALL -> Glyph.Tray
                Filter.UNREAD -> Glyph.Envelope
                Filter.IMPORTANT -> Glyph.Star
            }
            Row(
                Modifier.heightIn(min = 48.dp).clip(CircleShape)
                    .selectable(active, role = Role.Tab, onClick = { select(filter) })
                    .padding(vertical = 5.dp)
                    .background(if (active) Ink.blue else Ink.wash, CircleShape)
                    .padding(horizontal = 11.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Icon(icon, color, 17)
                Label(stringResource(filter.label), 14, color = color, weight = FontWeight.Medium)
            }
        }
    }
}

@Composable
internal fun SearchBar(
    query: String, onChange: (String) -> Unit, close: () -> Unit, autofocus: Boolean = true,
    trailing: @Composable () -> Unit = {},
) {
    val focus = remember { FocusRequester() }
    val manager = LocalFocusManager.current
    val label = stringResource(R.string.search)
    val text = remember { TextFieldState(query) }
    Row(
        Modifier.fillMaxWidth().padding(12.dp).background(Ink.wash, CircleShape),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Action(Glyph.Back, R.string.back, onClick = close)
        BasicTextField(
            state = text, lineLimits = TextFieldLineLimits.SingleLine,
            modifier = Modifier.weight(1f).focusRequester(focus).semantics { contentDescription = label },
            textStyle = TextStyle(color = Ink.primary, fontSize = 17.sp),
            cursorBrush = SolidColor(Ink.link),
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
            onKeyboardAction = { manager.clearFocus() },
            decorator = { field ->
                Box {
                    if (text.text.isEmpty()) Label(label, 17, color = Ink.muted)
                    field()
                }
            },
        )
        if (text.text.isNotEmpty()) Action(Glyph.Clear, R.string.clear) {
            text.edit { replace(0, length, "") }
            focus.requestFocus()
        }
        trailing()
    }
    LaunchedEffect(text) {
        if (autofocus) focus.requestFocus()
        snapshotFlow { text.text.toString() }.collect(onChange)
    }
}

private val timeFormat = DateTimeFormatter.ofPattern("HH:mm", java.util.Locale.ROOT)
private val dateFormats = AppLanguage.entries.associateWith { language ->
    val english = language == AppLanguage.ENGLISH
    DateTimeFormatter.ofPattern(if (english) "MMM d" else "d MMM", language.locale) to
        DateTimeFormatter.ofPattern(if (english) "MMMM d, HH:mm" else "d MMMM, HH:mm", language.locale)
}
private val spaces = Regex("\\s+")

@Composable
internal fun sentAt(seconds: Long, full: Boolean = false): String {
    val (dateFormat, fullDateFormat) = dateFormats.getValue(LocalSettings.current.language)
    val date = Instant.ofEpochSecond(seconds).atZone(ZoneId.systemDefault())
    val today = LocalDate.now()
    return when {
        full -> date.format(fullDateFormat)
        date.toLocalDate() == today -> date.format(timeFormat)
        date.toLocalDate() == today.minusDays(1) -> stringResource(R.string.yesterday)
        else -> date.format(dateFormat).trimEnd('.')
    }
}

@Composable
internal fun MailRow(
    letter: Letter, modifier: Modifier, active: Boolean, selecting: Boolean,
    origin: String? = null, onThread: (() -> Unit)? = null,
    onStar: (() -> Unit)? = null,
) {
    Row(
        modifier.fillMaxWidth()
            .padding(start = 18.dp, end = 6.dp, top = 15.dp, bottom = 15.dp)
    ) {
        if (selecting) SelectedAvatar(active) else Avatar(letter, Modifier.padding(top = 2.dp), allowLogo = origin == null)
        Spacer(Modifier.width(14.dp))
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                val name = if (letter.fromSent && letter.to.isNotBlank() && letter.count > 1)
                    stringResource(R.string.threads_to, letter.to) else letter.sender
                Label(name.ifBlank { stringResource(R.string.no_sender) }, 17, Modifier.weight(1f, fill = false),
                    weight = if (letter.seen) FontWeight.Medium else FontWeight.Bold, spacing = -0.2f)
                if (letter.count > 1) ConversationCount(letter.count, if (selecting) null else onThread)
                AttachmentCount(letter.attachmentCount)
            }
            Label(letter.subject.ifBlank { stringResource(R.string.no_subject) }, 15, weight = if (letter.seen) FontWeight.Normal else FontWeight.SemiBold)
            if (letter.pendingMove.isEmpty()) Label(letter.body.replace(spaces, " ").trim(), 14, color = Ink.muted)
            else Label(stringResource(R.string.ops_queued, displayFolder(letter.pendingMove)), 14, color = Ink.link, lines = 2)
            if (origin != null) SearchOrigin(origin)
        }
        Column(horizontalAlignment = Alignment.End) {
            Label(
                sentAt(letter.date), 12, Modifier.padding(start = 6.dp, top = 2.dp, end = 13.dp),
                if (letter.seen) Ink.muted else Ink.link,
                if (letter.seen) FontWeight.Normal else FontWeight.SemiBold,
            )
            if (!selecting && letter.pendingMove.isEmpty()) {
                if (onStar != null) Star(letter, onClick = onStar)
                else if (letter.important) Box(Modifier.padding(12.dp)) { Icon(Glyph.Star, Ink.link, 20, true) }
            }
        }
    }
}

@Composable
internal fun Divider(start: Int = 0) {
    Spacer(Modifier.fillMaxWidth().padding(start = start.dp).height(1.dp).background(Ink.line))
}

@Composable
internal fun Notice(title: Int, button: Int? = null, action: () -> Unit = {}) {
    Column(
        Modifier.fillMaxSize().padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        Label(stringResource(title), 18, weight = FontWeight.SemiBold, lines = 3)
        if (button != null) Label(
            stringResource(button), 16, Modifier.clickable(role = Role.Button, onClick = action).padding(16.dp),
            Ink.link, FontWeight.Medium,
        )
    }
}

@Composable
private fun DemoInfo(close: () -> Unit) {
    MailDialog(onDismissRequest = close) {
        Column(Modifier.background(Ink.paper, RoundedCornerShape(24.dp)).padding(24.dp)) {
            Label(stringResource(R.string.demo_title), 21, weight = FontWeight.Bold, lines = 2)
            Label(stringResource(R.string.demo_info), 16, Modifier.padding(top = 14.dp), Ink.muted, lines = Int.MAX_VALUE)
            LanguageSwitch()
            Label(
                stringResource(R.string.close), 16,
                Modifier.align(Alignment.End).clickable(role = Role.Button, onClick = close).padding(top = 22.dp, bottom = 8.dp),
                Ink.link, FontWeight.SemiBold,
            )
        }
    }
}
