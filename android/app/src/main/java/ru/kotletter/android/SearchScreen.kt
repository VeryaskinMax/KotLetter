package ru.kotletter.android

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.*
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.flow.first

@Composable
internal fun SearchScreen(model: InboxModel, list: LazyListState) {
    val find = model.find
    val focus = LocalFocusManager.current
    val selecting = model.actions.selecting
    var editing by remember { mutableStateOf(false) }
    var remote by remember { mutableStateOf<SearchHit?>(null) }
    fun filters() {
        focus.clearFocus()
        editing = true
    }
    BackHandler(enabled = !selecting && !editing) { find.close() }
    if (editing) {
        SearchFiltersEditor(find.filters, {
            find.filter(it)
            editing = false
        }, { editing = false })
        return
    }
    remote?.let { hit ->
        ImportDraftDialog(requireNotNull(hit.draft), { remote = null }) {
            remote = null
            model.openResult(hit)
        }
    }
    LaunchedEffect(list) {
        snapshotFlow { list.isScrollInProgress }.collect { if (it) focus.clearFocus() }
    }
    Column(Modifier.fillMaxSize().statusBarsPadding().imePadding()) {
        if (selecting) {
            val available = find.rows.filter { it.account.id == model.account?.id && it.folder == model.folder }
            SelectionBar(model, available.mapNotNull { it.letter })
        } else {
            SearchBar(find.query, find::text, find::close, find.autofocus) {
                Row(Modifier.clip(CircleShape).clickable(role = Role.Button, onClick = ::filters)
                    .padding(horizontal = 12.dp).heightIn(min = 48.dp),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                    Icon(Glyph.Tune, Ink.link, 18)
                    Label(stringResource(R.string.find_filter), 14, color = Ink.link, weight = FontWeight.Medium)
                    if (find.filters.count > 0) Label(find.filters.count.toString(), 14, color = Ink.link)
                }
            }
            SideEffect { find.autofocus = false }
            SearchAreas(find.scope) {
                focus.clearFocus()
                find.area(it)
            }
            ActiveSearchFilters(find.filters, find::filter)
        }
        Row(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            val context = when {
                selecting -> displayFolder(model.folder)
                find.scope == SearchScope.FOLDER -> displayFolder(find.folder)
                find.scope == SearchScope.PROFILE -> model.account?.title.orEmpty()
                else -> stringResource(R.string.find_here)
            }
            Label(context, 14, Modifier.weight(1f), color = Ink.muted)
            if (!find.empty) {
                val count = if (find.loading) stringResource(R.string.find_wait)
                    else stringResource(R.string.find_count, find.total)
                Label(count, 14, Modifier.semantics { liveRegion = LiveRegionMode.Polite }, Ink.link, FontWeight.Medium)
            }
        }
        Divider()
        model.problem?.let {
            Label(stringResource(it), 14, Modifier.padding(12.dp), color = Ink.problem(it), lines = 4)
        }
        if (find.failures.isNotEmpty()) {
            Row(Modifier.fillMaxWidth().padding(start = 16.dp), verticalAlignment = Alignment.CenterVertically) {
                Label(stringResource(R.string.find_failed, find.failures.joinToString()), 14, Modifier.weight(1f),
                    color = Ink.error, lines = 4)
                Label(stringResource(R.string.retry), 15, Modifier.clickable(role = Role.Button, onClick = find::retry)
                    .padding(15.dp), color = Ink.link)
            }
        }
        when {
            find.empty -> QuickSearch { focus.clearFocus(); find.filter(it) }
            find.rows.isEmpty() -> if (!find.loading && find.failures.isEmpty()) {
                Notice(R.string.find_empty, R.string.find_edit, ::filters)
            }
            else -> {
                LaunchedEffect(list, find.rows.size, find.more, find.loading) {
                    if (find.more && !find.loading) {
                        snapshotFlow { list.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: -1 }
                            .first { it >= find.rows.size - 12 }
                        find.next()
                    }
                }
                LazyColumn(state = list, modifier = Modifier.fillMaxSize()) {
                    items(find.rows, key = { it.key }) { hit ->
                        val all = find.scope == SearchScope.ALL
                        val origin = displayFolder(hit.folder, hit.account.folderNames) + if (all) " · " + hit.account.address else ""
                        val clickable = Modifier.clickable(role = Role.Button, enabled = !selecting && !model.editing) {
                            focus.clearFocus()
                            val draft = hit.draft
                            if (draft != null && !draft.pending && !draft.local) remote = hit
                            else model.openResult(hit)
                        }
                        when {
                            hit.draft != null -> DraftHit(hit.draft, origin, clickable)
                            all -> MailRow(requireNotNull(hit.letter), clickable, false, false, origin)
                            else -> ActionRow(model, requireNotNull(hit.letter), hit)
                        }
                        Divider(78)
                    }
                }
            }
        }
    }
}

@Composable
private fun SearchAreas(scope: SearchScope, select: (SearchScope) -> Unit) {
    Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp).background(Ink.wash, CircleShape).padding(3.dp)) {
        for (area in SearchScope.entries) {
            val title = when (area) {
                SearchScope.FOLDER -> R.string.find_folder
                SearchScope.PROFILE -> R.string.find_profile
                SearchScope.ALL -> R.string.find_all
            }
            val active = area == scope
            Box(Modifier.weight(1f).clip(CircleShape).background(if (active) Ink.blue else Color.Transparent)
                .semantics { selected = active }.clickable(role = Role.Tab) { select(area) }
                .heightIn(min = 44.dp).padding(horizontal = 4.dp), contentAlignment = Alignment.Center) {
                Label(stringResource(title), 14, color = if (active) Color.White else Ink.primary,
                    weight = if (active) FontWeight.SemiBold else FontWeight.Medium, lines = 2)
            }
        }
    }
}

@Composable
private fun QuickSearch(apply: (SearchFilters) -> Unit) {
    Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState()).padding(20.dp)) {
        Label(stringResource(R.string.find_hint), 15, color = Ink.muted, lines = Int.MAX_VALUE)
        Label(stringResource(R.string.find_quick), 17, Modifier.padding(top = 22.dp, bottom = 6.dp),
            weight = FontWeight.SemiBold)
        @Composable fun choice(label: Int, icon: Glyph, filters: SearchFilters) {
            Row(Modifier.fillMaxWidth().clickable(role = Role.Button) { apply(filters) }.heightIn(min = 52.dp),
                verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                Icon(icon, Ink.link, 20)
                Label(stringResource(label), 16)
            }
            Divider(32)
        }
        choice(R.string.unread, Glyph.Envelope, SearchFilters(unread = true))
        choice(R.string.important, Glyph.Star, SearchFilters(important = true))
        choice(R.string.find_filters_files, Glyph.Attachment, SearchFilters(attachments = true))
    }
}

@Composable
internal fun SearchOrigin(origin: String, attachmentCount: Int = 0) {
    Row(Modifier.padding(top = 3.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        AttachmentCount(attachmentCount)
        Label(origin, 13, color = Ink.link, lines = 2)
    }
}

@Composable
private fun DraftHit(row: DraftRow, origin: String, modifier: Modifier) {
    Row(modifier.fillMaxWidth().padding(18.dp), horizontalArrangement = Arrangement.spacedBy(14.dp)) {
        Box(Modifier.size(46.dp).background(Ink.top, RoundedCornerShape(14.dp)), contentAlignment = Alignment.Center) {
            Icon(Glyph.Drafts, Ink.link)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Label(row.to.ifBlank { stringResource(R.string.out_no_to) }, 17, weight = FontWeight.Medium)
            Label(row.subject.ifBlank { stringResource(R.string.no_subject) }, 15)
            if (row.pending) Label(stringResource(R.string.out_uncertain), 14, color = Ink.error)
            else if (row.body.isNotBlank()) Label(row.body.trim(), 14, color = Ink.muted)
            SearchOrigin(origin, row.attachmentCount)
        }
        Label(sentAt(row.date), 12, color = Ink.muted)
    }
}
